// Package pinner keeps a message pinned for as long as staff want, in the game group and the admin chats.
// When something else is pinned over it, that gets its turn first: a game's list of players until joining
// ends, any other message for the game or an hour. Then the earlier message is back. If it can't tell whether
// a bot's message is a list of players, it asks how long.
package pinner

import (
	"context"
	"encoding/json"
	"errors"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/go-telegram/bot/models"

	"github.com/dllz/bww-admin-helper-bot/internal/bww"
	"github.com/dllz/bww-admin-helper-bot/internal/forms"
	"github.com/dllz/bww-admin-helper-bot/internal/plugin"
)

const (
	chatPrefix = "chat:" // chat:<id>

	runEvery  = 20 * time.Second
	sendLimit = 2 * time.Minute
	otherFor  = time.Hour        // how long a message someone else pinned stays when no game is running
	gameLimit = 3 * time.Hour    // and at most during a game, in case the stats never say it ended
	lateStats = 90 * time.Second // how far the stats can be behind on the game
	listFor   = time.Hour        // a bot's message older than this isn't the list of a game people can still join
	settling  = 10 * time.Second // how long Telegram may still show the old pin
	maxHidden = 10               // older pins looked for under a new one
	maxLabel  = 40
)

// What ends the turn of a message that someone else pinned.
const (
	turnJoin = "join" // a game's list of players: until joining ends
	turnGame = "game" // until the running game ends
	turnHour = "hour"
	turnKeep = "keep" // it was there before ours, so it comes back after ours
	turnSet  = "set"  // until End, which staff picked
)

// End is when staff want a pin to end. The zero End is never.
type End struct {
	At      time.Time `json:"at,omitzero"`
	Special int       `json:"special,omitempty"` // when this special starts
	Contest int       `json:"contest,omitempty"` // when this picture contest ends
}

// Pin is one message that is pinned, or waits under a newer one.
type Pin struct {
	Msg   int       `json:"msg"`
	Label string    `json:"label,omitempty"`
	Up    bool      `json:"up"` // pinned on Telegram right now
	Since time.Time `json:"since"`
	End   End       `json:"end,omitzero"`

	// For messages that someone else pinned.
	Turn     string `json:"turn,omitempty"`      // "" for ours
	FromBot  bool   `json:"from_bot,omitempty"`  // a new message of another bot, so maybe a list of players
	SawJoins bool   `json:"saw_joins,omitempty"` // the stats showed the game people are joining
	Unsure   bool   `json:"unsure,omitempty"`    // the stats don't tell if it's a list of players, so staff are asked
	Asked    int    `json:"asked,omitempty"`     // the message that asks them
}

func (p *Pin) ours() bool { return p.Turn == "" }

// Specials is what the events plugin offers.
type Specials interface {
	Start(ctx context.Context, n int) (title string, start time.Time, ok bool)
	// Coming returns the numbers of the approved specials that haven't started, soonest first.
	Coming(ctx context.Context) []int
}

// ContestFunc returns the running picture contest. ends is zero if staff close it by hand.
type ContestFunc func(ctx context.Context) (id int, title string, ends time.Time, open bool)

// Plugin implements plugin.Plugin.
type Plugin struct {
	h        plugin.Host
	mu       sync.Mutex // one change of the pins at a time, also on Telegram
	specials Specials   // nil without the events plugin
	contest  ContestFunc
}

// New returns the plugin.
func New() *Plugin { return &Plugin{} }

// FollowSpecials lets pins end when a special starts. Call it before Run.
func (p *Plugin) FollowSpecials(s Specials) { p.specials = s }

// FollowContest lets pins end with the picture contest. Call it before Run.
func (p *Plugin) FollowContest(f ContestFunc) { p.contest = f }

// Name implements plugin.Plugin.
func (p *Plugin) Name() string { return "pinner" }

// Init implements plugin.Plugin.
func (p *Plugin) Init(h plugin.Host) { p.h = h }

// Run implements plugin.Plugin. It also looks for new pins, because bots don't see what other bots do.
func (p *Plugin) Run(ctx context.Context) error {
	t := time.NewTicker(runEvery)
	defer t.Stop()
	for {
		p.Process(ctx)
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-t.C:
		}
	}
}

// Process brings the pins of every chat up to date.
func (p *Plugin) Process(ctx context.Context) {
	if ctx.Err() != nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), sendLimit)
	defer cancel()
	m, err := p.h.Data().List(ctx, chatPrefix)
	if err != nil {
		p.h.Log().Error("list pins", "err", err)
		return
	}
	for key := range m {
		if chat, err := strconv.ParseInt(strings.TrimPrefix(key, chatPrefix), 10, 64); err == nil {
			p.check(ctx, chat)
		}
	}
}

// --- storage: the caller holds p.mu --------------------------------------------------

func chatKey(chat int64) string { return chatPrefix + strconv.FormatInt(chat, 10) }

// load returns a chat's pins, the one on top last.
func (p *Plugin) load(ctx context.Context, chat int64) ([]*Pin, error) {
	raw, ok, err := p.h.Data().Get(ctx, chatKey(chat))
	if err != nil || !ok {
		return nil, err
	}
	var pins []*Pin
	err = json.Unmarshal([]byte(raw), &pins)
	return pins, err
}

func (p *Plugin) save(ctx context.Context, chat int64, pins []*Pin) error {
	old, err := p.load(ctx, chat)
	if err != nil {
		p.h.Log().Warn("load pins", "chat", chat, "err", err)
	}
	if len(pins) == 0 {
		err = p.h.Data().Delete(ctx, chatKey(chat))
	} else {
		var b []byte
		if b, err = json.Marshal(pins); err == nil {
			err = p.h.Data().Set(ctx, chatKey(chat), string(b))
		}
	}
	if err != nil {
		p.h.Log().Error("save pins", "chat", chat, "err", err)
		return err
	}
	for _, q := range old {
		if q.Asked != 0 && find(pins, q.Msg) == nil { // this also takes the buttons away
			if err := p.h.Edit(ctx, chat, q.Asked, "👍 "+link(chat, q)+" isn't pinned any more, so no need to pick."); err != nil {
				p.h.Log().Warn("edit question", "chat", chat, "err", err)
			}
		}
	}
	return nil
}

func find(pins []*Pin, msg int) *Pin {
	if i := slices.IndexFunc(pins, func(q *Pin) bool { return q.Msg == msg }); i >= 0 {
		return pins[i]
	}
	return nil
}

func without(pins []*Pin, msg int) []*Pin {
	return slices.DeleteFunc(pins, func(q *Pin) bool { return q.Msg == msg })
}

// --- the game ------------------------------------------------------------------------

// reJoining matches the phases before a game has started.
var reJoining = regexp.MustCompile(`(?i)join|lobby|wait|regist|sign|pending|starting|not.?started|created`)

// game is what the stats say about the game in a chat.
type game struct {
	known   bool // false if there are no stats, or not right now
	playing bool
	joining bool // the stats don't always show a game that people are still joining
}

func (p *Plugin) game(ctx context.Context, chat int64) game {
	stats := p.h.Stats()
	if stats == nil || chat != p.h.WerewolfGroup() {
		return game{}
	}
	g, err := stats.LiveGame(ctx, chat)
	if err != nil {
		p.h.Log().Info("live game", "err", err)
		return game{}
	}
	return gameOf(g)
}

func gameOf(g *bww.LiveGame) game {
	joining := g != nil && reJoining.MatchString(g.GamePhase)
	return game{known: true, joining: joining, playing: g != nil && !joining}
}

// otherBot reports whether another bot wrote a message. Anonymous admins and channels also write through a bot
// account, but have a sender chat.
func (p *Plugin) otherBot(m *models.Message) bool {
	return m.From != nil && m.From.IsBot && m.SenderChat == nil && !strings.EqualFold(m.From.Username, p.h.BotUsername())
}

// theirs is a message that someone else pinned.
func (p *Plugin) theirs(m *models.Message, g game) *Pin {
	q := &Pin{Msg: m.ID, Label: label(m), Up: true, Since: p.h.Now()}
	q.FromBot = p.otherBot(m) && q.Since.Sub(time.Unix(int64(m.Date), 0)) < listFor
	switch {
	case g.playing:
		q.Turn = turnGame
	case g.known && q.FromBot:
		q.Turn, q.SawJoins = turnJoin, g.joining
	default:
		q.Turn = turnHour
	}
	return q
}

// ended reports whether a pin's time is up.
func (p *Plugin) ended(ctx context.Context, q *Pin, g game) bool {
	now := p.h.Now()
	age := now.Sub(q.Since)
	switch q.Turn {
	case turnKeep:
		return false
	case turnSet:
		return !now.Before(q.End.At)
	case turnHour:
		return age >= otherFor
	case turnGame:
		if g.known && !g.playing && q.FromBot && age < lateStats {
			// The stats still had the previous game when the list of players for a new one was pinned.
			q.Turn, q.SawJoins, q.Unsure = turnJoin, g.joining, !g.joining
			return false
		}
		return g.known && !g.playing || age >= gameLimit
	case turnJoin:
		cancelled := q.SawJoins && g.known && !g.joining
		q.SawJoins = q.SawJoins || g.joining
		return g.playing || cancelled || age >= otherFor
	}
	switch e := q.End; {
	case e.Special != 0:
		if p.specials == nil {
			return true
		}
		_, start, ok := p.specials.Start(ctx, e.Special)
		return !ok || !now.Before(start)
	case e.Contest != 0:
		if p.contest == nil {
			return true
		}
		id, _, _, open := p.contest(ctx)
		return !open || id != e.Contest
	default:
		return !e.At.IsZero() && !now.Before(e.At)
	}
}

// --- pinning -------------------------------------------------------------------------

// add pins a message for staff, on top of what is there.
func (p *Plugin) add(ctx context.Context, chat int64, q *Pin, quiet bool) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	pins, err := p.load(ctx, chat)
	if err != nil {
		return err
	}
	if err := p.h.Pin(ctx, chat, q.Msg, quiet); err != nil {
		return err
	}
	q.Up, q.Since = true, p.h.Now()
	pins = append(without(pins, q.Msg), q)
	pins = p.arrange(ctx, chat, pins)
	// Telegram shows the newest message that is pinned, so newer ones have to make way. It tells only one at a time.
	g := p.game(ctx, chat)
	for range maxHidden {
		top, err := p.h.PinnedMessage(ctx, chat)
		if err != nil || top == nil || top.ID <= q.Msg || find(pins, top.ID) != nil {
			break
		}
		old := p.theirs(top, g)
		if old.Turn != turnJoin {
			old.Turn = turnKeep
		}
		if err := p.h.Unpin(ctx, chat, top.ID); err != nil {
			p.h.Log().Warn("unpin older pin", "chat", chat, "err", err)
			break
		}
		old.Up = false
		pins = slices.Insert(pins, 0, old)
	}
	return p.save(ctx, chat, pins)
}

// remove ends a pin. It reports whether there was one.
func (p *Plugin) remove(ctx context.Context, chat int64, msg int) (bool, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	pins, err := p.load(ctx, chat)
	if err != nil {
		return false, err
	}
	q := find(pins, msg)
	if q == nil {
		return false, nil
	}
	if q.Up {
		if err := p.h.Unpin(ctx, chat, msg); err != nil && !errors.Is(err, plugin.ErrMessageGone) {
			return true, err
		}
	}
	return true, p.save(ctx, chat, p.finish(ctx, chat, p.arrange(ctx, chat, without(pins, msg))))
}

// arrange makes Telegram show the last of the pins. It returns the ones that still exist.
func (p *Plugin) arrange(ctx context.Context, chat int64, pins []*Pin) []*Pin {
	for len(pins) > 0 {
		top := pins[len(pins)-1]
		if top.Up {
			break
		}
		err := p.h.Pin(ctx, chat, top.Msg, true)
		if errors.Is(err, plugin.ErrMessageGone) {
			pins = pins[:len(pins)-1]
			continue
		}
		if err != nil { // tried again next time
			p.h.Log().Warn("pin again", "chat", chat, "err", err)
			return pins
		}
		top.Up = true
	}
	if len(pins) == 0 {
		return pins
	}
	// Older messages can stay pinned under it, which saves a "pinned a message" notice when they're back.
	top := pins[len(pins)-1]
	for _, q := range pins {
		if q.Up && q.Msg > top.Msg {
			if err := p.h.Unpin(ctx, chat, q.Msg); err != nil && !errors.Is(err, plugin.ErrMessageGone) {
				p.h.Log().Warn("unpin", "chat", chat, "err", err)
				continue
			}
			q.Up = false
		}
	}
	return pins
}

// finish stops looking after a chat once only pins are left that were there before ours, and puts those back.
func (p *Plugin) finish(ctx context.Context, chat int64, pins []*Pin) []*Pin {
	if slices.ContainsFunc(pins, func(q *Pin) bool { return q.Turn != turnKeep }) {
		return pins
	}
	for _, q := range pins {
		if !q.Up {
			if err := p.h.Pin(ctx, chat, q.Msg, true); err != nil && !errors.Is(err, plugin.ErrMessageGone) {
				p.h.Log().Warn("put pin back", "chat", chat, "err", err)
				return pins
			}
			q.Up = true
		}
	}
	return nil
}

// raise puts a message that someone else pinned on top.
func (p *Plugin) raise(chat int64, pins []*Pin, m *models.Message, g game) []*Pin {
	q := p.theirs(m, g)
	// Also an old message of a bot can be a list of players that someone pinned by hand.
	q.Unsure = p.otherBot(m) && chat == p.h.WerewolfGroup() && !g.playing && !g.joining
	if old := find(pins, m.ID); old != nil {
		q.Asked = old.Asked
	}
	p.h.Log().Info("something else was pinned", "message", m.ID, "from_bot", q.FromBot, "turn", q.Turn)
	return append(without(pins, m.ID), q)
}

// check looks at what is pinned in a chat now, and ends the pins whose time is up.
func (p *Plugin) check(ctx context.Context, chat int64) {
	p.mu.Lock()
	defer p.mu.Unlock()
	pins, err := p.load(ctx, chat)
	if err != nil {
		p.h.Log().Error("load pins", "chat", chat, "err", err)
		return
	}
	if len(pins) == 0 {
		return
	}
	now, err := p.h.PinnedMessage(ctx, chat)
	if err != nil {
		p.h.Log().Warn("read pinned message", "chat", chat, "err", err)
		return
	}
	var g game
	if now != nil && now.ID != pins[len(pins)-1].Msg || slices.ContainsFunc(pins, func(q *Pin) bool { return !q.ours() }) {
		g = p.game(ctx, chat)
	}
	pins = p.compare(chat, pins, now, g)
	left := pins[:0:0]
	for _, q := range pins {
		if !p.ended(ctx, q, g) {
			q.Unsure = q.Unsure && !g.joining && !g.playing
			left = append(left, q)
			continue
		}
		if q.Up {
			if err := p.h.Unpin(ctx, chat, q.Msg); err != nil && !errors.Is(err, plugin.ErrMessageGone) {
				p.h.Log().Warn("unpin", "chat", chat, "err", err)
				left = append(left, q) // tried again next time
			}
		}
	}
	left = p.finish(ctx, chat, p.arrange(ctx, chat, left))
	p.ask(ctx, chat, left)
	_ = p.save(ctx, chat, left)
}

// compare works out what others changed, from the message Telegram shows as pinned.
func (p *Plugin) compare(chat int64, pins []*Pin, now *models.Message, g game) []*Pin {
	top := pins[len(pins)-1]
	if !top.Up || now != nil && now.ID == top.Msg || p.h.Now().Sub(top.Since) < settling {
		return pins
	}
	if now != nil && now.ID > top.Msg {
		if q := find(pins, now.ID); q != nil && (q.Up || q.ours()) {
			q.Up = true // arrange takes it down again
			return pins
		}
		return p.raise(chat, pins, now, g)
	}
	// The one on top isn't pinned any more.
	if top.ours() {
		top.Up = false // arrange puts it back
		return pins
	}
	return pins[:len(pins)-1]
}

// HandlePinned implements plugin.PinHandler: someone pinned a message. Without a pin of ours that's not our business.
func (p *Plugin) HandlePinned(ctx context.Context, chat int64, m *models.Message) {
	p.mu.Lock()
	defer p.mu.Unlock()
	pins, err := p.load(ctx, chat)
	if err != nil || len(pins) == 0 {
		return
	}
	if q := find(pins, m.ID); q != nil && (q.ours() || q == pins[len(pins)-1]) {
		return
	}
	_ = p.save(ctx, chat, p.arrange(ctx, chat, p.raise(chat, pins, m, p.game(ctx, chat))))
}

// --- for other plugins ---------------------------------------------------------------

// PinUntil pins a message of the bot and tells the members about it.
func (p *Plugin) PinUntil(ctx context.Context, chat int64, msg int, name string, until time.Time) error {
	return p.add(ctx, chat, &Pin{Msg: msg, Label: short(name), End: End{At: until}}, false)
}

// Release ends a pin from PinUntil, if it's still there.
func (p *Plugin) Release(ctx context.Context, chat int64, msg int) error {
	_, err := p.remove(ctx, chat, msg)
	return err
}

func label(m *models.Message) string { return short(forms.Text(m)) }

func short(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	if r := []rune(s); len(r) > maxLabel {
		s = string(r[:maxLabel-1]) + "…"
	}
	return s
}
