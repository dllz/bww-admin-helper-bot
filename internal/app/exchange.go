package app

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"
	"unicode/utf16"

	"github.com/go-telegram/bot"
	"github.com/go-telegram/bot/models"
)

// A bot can't send a message without a notification, only without its sound. Editing one gives none. So a
// chat between a user and the bot is one message in the ticket, and every turn is added to it. A message for
// the team is always a message of its own; only what the bot answers is added to it.

const userLabel = "👤 The user wrote:"

const (
	maxMessage   = 4096      // UTF-16 units Telegram allows in a message
	exchangeTime = time.Hour // after this without a turn, the next one gets a message of its own
)

// part is one message of the chat between a user and the bot.
type part struct {
	MsgID    int                    `json:"id"`              // in the user's chat
	User     bool                   `json:"user,omitempty"`  // written by the user, not by the bot
	Label    string                 `json:"label,omitempty"` // empty for a user's message that is on top
	Text     string                 `json:"text"`
	Entities []models.MessageEntity `json:"entities,omitempty"`
	Buttons  []string               `json:"buttons,omitempty"`
}

// exchange is what one message in a ticket shows.
type exchange struct {
	topicMsg int
	thread   int
	team     bool      // the user's message is for the team
	at       time.Time // of the last turn
	Parts    []part    `json:"parts"`
}

func units(s string) int { return len(utf16.Encode([]rune(s))) }

// compose returns the text and formatting of the ticket's message.
func (x *exchange) compose() (string, []models.MessageEntity) {
	var b strings.Builder
	var entities []models.MessageEntity
	at := 0
	add := func(s string) { b.WriteString(s); at += units(s) }
	for i, p := range x.Parts {
		if i > 0 {
			add("\n\n")
		}
		if p.Label != "" {
			entities = append(entities, models.MessageEntity{Type: models.MessageEntityTypeItalic, Offset: at, Length: units(p.Label)})
			add(p.Label + "\n\n")
		}
		for _, e := range p.Entities {
			e.Offset += at
			entities = append(entities, e)
		}
		add(p.Text)
		if len(p.Buttons) > 0 {
			add("\n[" + strings.Join(p.Buttons, "] [") + "]")
		}
	}
	return b.String(), entities
}

// fit shortens part i until the whole fits in a message. It reports whether that worked.
func (x *exchange) fit(i int) bool {
	text, _ := x.compose()
	over := units(text) - maxMessage
	if over <= 0 {
		return true
	}
	p := &x.Parts[i]
	u := utf16.Encode([]rune(p.Text))
	keep := len(u) - over - 1 // room for the …
	if keep <= 0 {
		return false
	}
	if utf16.IsSurrogate(rune(u[keep-1])) && u[keep-1] < 0xDC00 {
		keep-- // don't cut an emoji in half
	}
	p.Text = string(utf16.Decode(u[:keep])) + "…"
	p.Entities = slices.DeleteFunc(slices.Clone(p.Entities), func(e models.MessageEntity) bool { return e.Offset+e.Length > keep })
	return true
}

// player is the user's newest message in the exchange, or nil.
func (x *exchange) player() *part {
	if x == nil {
		return nil
	}
	for i := len(x.Parts) - 1; i >= 0; i-- {
		if x.Parts[i].User {
			return &x.Parts[i]
		}
	}
	return nil
}

// onlyText reports whether a message can be part of an exchange. A caption is too short to add to.
func onlyText(m *models.Message) bool { return m.Text != "" && m.RichMessage == nil }

// openExchange remembers the user's newest message in their ticket, so the next turns can be added to it.
func (a *App) openExchange(m *models.Message, thread, topicMsg int, team bool) {
	defer lockIn(&a.showing, m.From.ID)()
	if !onlyText(m) {
		a.exchanges.Delete(m.From.ID)
		return
	}
	a.exchanges.Store(m.From.ID, &exchange{topicMsg: topicMsg, thread: thread, team: team, at: a.now(),
		Parts: []part{{MsgID: m.ID, User: true, Text: m.Text, Entities: m.Entities}}})
}

// addTurn adds a user's message to the bot to the chat in their ticket. It reports false if there is none
// to add it to, and then the message needs one of its own.
func (a *App) addTurn(ctx context.Context, m *models.Message, thread int) bool {
	defer lockIn(&a.showing, m.From.ID)()
	last := a.lastExchange(m.From.ID, thread)
	if last == nil || last.team || !onlyText(m) {
		return false
	}
	return a.extend(ctx, m.From.ID, last, part{MsgID: m.ID, User: true, Label: userLabel, Text: m.Text, Entities: m.Entities})
}

// extend adds a turn to an exchange. It reports false if it doesn't fit or the message can't be edited.
func (a *App) extend(ctx context.Context, userID int64, last *exchange, turn part) bool {
	x := last.with(append(slices.Clone(last.Parts), turn)...)
	x.at = a.now()
	if text, _ := x.compose(); units(text) > maxMessage {
		return false
	}
	if err := a.editExchange(ctx, userID, x); err != nil {
		a.log.Info("add to message in ticket", "user", userID, "err", err)
		return false
	}
	a.linkMessages(ctx, userID, turn.MsgID, x.topicMsg)
	return true
}

// closeExchange makes the next turn a message of its own, because something else came in between.
func (a *App) closeExchange(userID int64) {
	defer lockIn(&a.showing, userID)()
	a.exchanges.Delete(userID)
}

// lastExchange is the exchange in this topic that a turn can still be added to, or nil.
func (a *App) lastExchange(userID int64, thread int) *exchange {
	v, ok := a.exchanges.Load(userID)
	if !ok {
		return nil
	}
	x := v.(*exchange)
	if x.thread != thread || a.now().Sub(x.at) > exchangeTime {
		return nil
	}
	return x
}

// exchangeAt returns what a message in a user's ticket shows, or nil if that isn't known.
func (a *App) exchangeAt(ctx context.Context, userID int64, topicMsg int) *exchange {
	if v, ok := a.exchanges.Load(userID); ok && v.(*exchange).topicMsg == topicMsg {
		return v.(*exchange)
	}
	data, err := a.st.Exchange(ctx, topicMsg)
	if err != nil {
		a.log.Error("read exchange", "err", err)
	}
	x := &exchange{topicMsg: topicMsg}
	if data == "" || json.Unmarshal([]byte(data), x) != nil {
		return nil
	}
	return x
}

// with returns a copy of the exchange with other parts; the original stays valid if showing it fails.
func (x *exchange) with(parts ...part) *exchange {
	return &exchange{topicMsg: x.topicMsg, thread: x.thread, team: x.team, at: x.at, Parts: parts}
}

// keepExchange stores an exchange that is now shown in the ticket.
func (a *App) keepExchange(ctx context.Context, userID int64, x *exchange) {
	if v, ok := a.exchanges.Load(userID); ok && v.(*exchange).topicMsg == x.topicMsg {
		a.exchanges.Store(userID, x)
	}
	data, err := json.Marshal(x)
	if err == nil {
		err = a.st.SaveExchange(ctx, x.topicMsg, string(data))
	}
	if err != nil {
		a.log.Error("save exchange", "err", err)
	}
}

// editExchange shows a changed exchange in its message in the ticket.
func (a *App) editExchange(ctx context.Context, userID int64, x *exchange) error {
	text, entities := x.compose()
	p := &bot.EditMessageTextParams{ChatID: a.cfg.SupportChatID, MessageID: x.topicMsg, Text: text, Entities: entities,
		LinkPreviewOptions: &models.LinkPreviewOptions{IsDisabled: bot.True()}}
	edit := func() (*models.Message, error) { return a.tg.EditMessageText(ctx, p) }
	_, err := withRetry(ctx, edit)
	if plain := basicEntities(entities); refusedEntities(err, entities, plain) {
		p.Entities = plain
		_, err = withRetry(ctx, edit)
	}
	if err != nil && !notModified(err) {
		return err
	}
	a.keepExchange(ctx, userID, x)
	return nil
}

// basicEntities leaves out the formatting only some bots and servers may send.
func basicEntities(in []models.MessageEntity) []models.MessageEntity {
	return slices.DeleteFunc(slices.Clone(in), func(e models.MessageEntity) bool {
		return e.Type == models.MessageEntityTypeCustomEmoji || e.Type == models.MessageEntityTypeDateTime
	})
}

func refusedEntities(err error, all, basic []models.MessageEntity) bool {
	return errors.Is(err, bot.ErrorBadRequest) && !topicGone(err) && !notModified(err) && len(basic) < len(all)
}

// exchangeEdited shows a message the user edited in the exchange it's in, next to the bot's answers.
// It reports false if the ticket's message shows nothing else.
func (a *App) exchangeEdited(ctx context.Context, m *models.Message, topicMsg int) bool {
	defer lockIn(&a.showing, m.From.ID)()
	old := a.exchangeAt(ctx, m.From.ID, topicMsg)
	if old == nil || m.Text == "" {
		return false
	}
	i := slices.IndexFunc(old.Parts, func(p part) bool { return p.User && p.MsgID == m.ID })
	if i < 0 {
		return false
	}
	x := old.with(slices.Clone(old.Parts)...)
	x.Parts[i].Text, x.Parts[i].Entities = m.Text, m.Entities
	x.fit(i)
	if err := a.editExchange(ctx, m.From.ID, x); err != nil {
		a.log.Info("edit sync failed", "user", m.From.ID, "msg", topicMsg, "err", err)
	}
	return true
}
