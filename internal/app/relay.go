package app

import (
	"context"
	"errors"
	"fmt"
	"html"
	"strconv"
	"strings"
	"time"

	"github.com/go-telegram/bot"
	"github.com/go-telegram/bot/models"

	"github.com/dllz/bww-admin-helper-bot/internal/format"
	"github.com/dllz/bww-admin-helper-bot/internal/store"
)

const topicNameMax = 128

func topicName(name string, userID int64) string {
	suffix := " · " + strconv.FormatInt(userID, 10)
	r := []rune(name)
	if max := topicNameMax - len([]rune(suffix)); len(r) > max {
		r = r[:max]
	}
	return string(r) + suffix
}

// userMessage relays a private message into the user's topic, creating or reopening it as needed.
// quiet is for messages the bot answers itself: they arrive without a sound.
func (a *App) userMessage(ctx context.Context, m *models.Message, quiet bool) {
	user := m.From
	unlock := a.lock(user.ID)
	defer unlock()

	t, err := a.st.UpsertUser(ctx, user.ID, fullName(user), user.Username, user.LanguageCode)
	if err != nil {
		a.log.Error("upsert user", "user", user.ID, "err", err)
		return
	}
	fresh := false
	switch {
	case t.ThreadID == 0:
		fresh = true
	case t.Closed:
		if err := a.reopen(ctx, t); err != nil {
			a.log.Info("reopen failed, creating a new topic", "user", user.ID, "err", err)
			fresh = true
		}
	}
	if fresh {
		if old := a.findOldTopic(ctx, t); old != 0 {
			a.log.Info("taking over existing topic", "user", user.ID, "thread", old)
			t, err = a.adoptTopic(ctx, t, old)
		} else {
			t, err = a.createTopic(ctx, t)
		}
		if err != nil {
			a.log.Error("open topic", "user", user.ID, "err", err)
			return
		}
	}

	if quiet && !fresh && a.addTurn(ctx, m, t.ThreadID) {
		return
	}
	topicMsg, err := a.copyToTopic(ctx, m, t.ThreadID, quiet)
	if topicGone(err) {
		a.log.Info("topic was deleted, creating a new one", "user", user.ID)
		if t, err = a.createTopic(ctx, t); err != nil {
			a.log.Error("recreate topic", "user", user.ID, "err", err)
			return
		}
		fresh = true
		topicMsg, err = a.copyToTopic(ctx, m, t.ThreadID, quiet)
	}
	if err != nil {
		a.log.Error("copy to topic", "user", user.ID, "err", err)
		return
	}
	if err := a.st.Link(ctx, user.ID, m.ID, topicMsg); err != nil {
		a.log.Error("link", "err", err)
	}
	a.openExchange(m, t.ThreadID, topicMsg, !quiet)
	if reply := a.autoReply(); fresh && reply != "" {
		a.sendPrivate(ctx, m.Chat.ID, 0, "🤖 Auto-reply sent to the user:", reply, false)
	}
}

// showInTicket quietly copies a private message into the user's ticket, if they have one. Unlike
// userMessage it never opens a ticket or reopens a closed one.
func (a *App) showInTicket(ctx context.Context, m *models.Message) {
	unlock := a.lock(m.From.ID)
	defer unlock()
	t, err := a.st.TicketByUser(ctx, m.From.ID)
	if err != nil || t == nil || t.ThreadID == 0 {
		return
	}
	if a.addTurn(ctx, m, t.ThreadID) {
		return
	}
	id, err := a.copyToTopic(ctx, m, t.ThreadID, true)
	if err != nil {
		a.log.Info("show message in ticket", "user", m.From.ID, "err", err)
		return
	}
	a.linkMessages(ctx, m.From.ID, m.ID, id)
	a.openExchange(m, t.ThreadID, id, false)
}

func (a *App) copyToTopic(ctx context.Context, m *models.Message, threadID int, quiet bool) (int, error) {
	p := &bot.CopyMessageParams{
		ChatID: a.cfg.SupportChatID, MessageThreadID: threadID, FromChatID: m.Chat.ID, MessageID: m.ID,
		DisableNotification: quiet,
	}
	if m.ReplyToMessage != nil {
		if target, _ := a.st.TopicMsgFor(ctx, m.Chat.ID, m.ReplyToMessage.ID); target != 0 {
			p.ReplyParameters = &models.ReplyParameters{MessageID: target, AllowSendingWithoutReply: true}
		}
	}
	id, err := withRetry(ctx, func() (*models.MessageID, error) { return a.tg.CopyMessage(ctx, p) })
	if err != nil {
		return 0, err
	}
	return id.ID, nil
}

// createTopic opens a new topic for the ticket and posts and pins the player card.
// The card goes up straight away with the user's ID; stats are filled in afterwards.
func (a *App) createTopic(ctx context.Context, t *store.Ticket) (*store.Ticket, error) {
	topic, err := withRetry(ctx, func() (*models.ForumTopic, error) {
		return a.tg.CreateForumTopic(ctx, &bot.CreateForumTopicParams{
			ChatID: a.cfg.SupportChatID, Name: topicName(t.FullName, t.UserID),
		})
	})
	if err != nil {
		return nil, err
	}
	if err := a.st.SetThread(ctx, t.UserID, topic.MessageThreadID); err != nil {
		return nil, err
	}
	t.ThreadID, t.CardMsgID, t.Closed = topic.MessageThreadID, 0, false
	a.postCard(ctx, t)
	return t, nil
}

// postCard posts and pins the player card in the ticket's topic, then fills in stats in the background.
func (a *App) postCard(ctx context.Context, t *store.Ticket) {
	stats := format.CardStats{Enabled: a.stats != nil, Loading: a.stats != nil}
	card := a.sendAs(ctx, a.cfg.SupportChatID, t.ThreadID, a.cardText(t, stats), true, true)
	if card != nil {
		t.CardMsgID = card.ID
		if err := a.st.SetCardMsg(ctx, t.UserID, card.ID); err != nil {
			a.log.Error("save card id", "err", err)
		}
		if _, err := a.tg.PinChatMessage(ctx, &bot.PinChatMessageParams{
			ChatID: a.cfg.SupportChatID, MessageID: card.ID, DisableNotification: true,
		}); err != nil {
			a.log.Info("could not pin card (missing Pin messages right?)", "err", err)
		}
	}
	a.refreshCardLater(t.UserID)
}

func (a *App) reopen(ctx context.Context, t *store.Ticket) error {
	_, err := a.tg.ReopenForumTopic(ctx, &bot.ReopenForumTopicParams{ChatID: a.cfg.SupportChatID, MessageThreadID: t.ThreadID})
	if err != nil && !notModified(err) {
		return err
	}
	if msg := a.sendAs(ctx, a.cfg.SupportChatID, t.ThreadID, "🔓 Ticket reopened: the user wrote again.", false, true); msg == nil {
		return fmt.Errorf("topic %d unusable", t.ThreadID)
	}
	if err := a.st.SetClosed(ctx, t.UserID, false); err != nil {
		return err
	}
	t.Closed = false
	a.refreshCardLater(t.UserID)
	return nil
}

func (a *App) cardText(t *store.Ticket, s format.CardStats) string {
	return format.Card(format.CardUser{ID: t.UserID, Name: t.FullName, Username: t.Username, Language: t.Language},
		s, a.cfg.NotePrefix, a.now())
}

// refreshCardLater updates the card in the background so a slow or dead API never delays the relay.
func (a *App) refreshCardLater(userID int64) {
	if a.stats == nil {
		return
	}
	a.background(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*a.cfg.APITimeout+5*time.Second)
		defer cancel()
		a.refreshCard(ctx, userID)
	})
}

// refreshCard re-renders the card with fresh stats. It reports whether the API answered.
func (a *App) refreshCard(ctx context.Context, userID int64) bool {
	t, err := a.st.TicketByUser(ctx, userID)
	if err != nil || t == nil || t.CardMsgID == 0 {
		return false
	}
	stats := format.CardStats{Enabled: a.stats != nil}
	if a.stats != nil {
		stats.Summary, stats.Err = a.stats.PlayerSummary(ctx, userID, a.werewolfGroup())
		if stats.Err != nil {
			a.log.Warn("stats for card", "user", userID, "err", stats.Err)
		}
	}
	_, err = a.tg.EditMessageText(ctx, &bot.EditMessageTextParams{
		ChatID: a.cfg.SupportChatID, MessageID: t.CardMsgID, Text: a.cardText(t, stats),
		ParseMode: models.ParseModeHTML, LinkPreviewOptions: &models.LinkPreviewOptions{IsDisabled: bot.True()},
	})
	if err != nil && !notModified(err) {
		a.log.Info("update card", "user", userID, "err", err)
	}
	return stats.Err == nil
}

// staffMessage relays a staff message from a ticket topic to the user.
func (a *App) isNote(m *models.Message) bool {
	return a.cfg.NotePrefix != "" && strings.HasPrefix(m.Text, a.cfg.NotePrefix)
}

func (a *App) staffMessage(ctx context.Context, m *models.Message, t *store.Ticket) {
	if a.isNote(m) {
		return
	}
	p := &bot.CopyMessageParams{ChatID: t.UserID, FromChatID: m.Chat.ID, MessageID: m.ID}
	if m.ReplyToMessage != nil && m.ReplyToMessage.ID != m.MessageThreadID {
		if uid, mid, _ := a.st.UserMsgFor(ctx, m.ReplyToMessage.ID); uid == t.UserID && mid != 0 {
			if own := a.exchangeAt(ctx, uid, m.ReplyToMessage.ID).player(); own != nil {
				mid = own.MsgID
			}
			p.ReplyParameters = &models.ReplyParameters{MessageID: mid, AllowSendingWithoutReply: true}
		}
	}
	id, err := withRetry(ctx, func() (*models.MessageID, error) { return a.tg.CopyMessage(ctx, p) })
	switch {
	case errors.Is(err, bot.ErrorForbidden):
		a.reply(ctx, m, "⚠️ Not delivered: the user blocked the bot or deleted their account.", false)
		return
	case err != nil:
		a.reply(ctx, m, "⚠️ Not delivered: "+html.EscapeString(err.Error()), true)
		return
	}
	if err := a.st.Link(ctx, t.UserID, id.ID, m.ID); err != nil {
		a.log.Error("link", "err", err)
	}
}

func (a *App) syncEdit(ctx context.Context, edited *models.Message, chatID int64, msgID int) {
	var err error
	switch {
	case edited.Text != "":
		_, err = a.tg.EditMessageText(ctx, &bot.EditMessageTextParams{
			ChatID: chatID, MessageID: msgID, Text: edited.Text, Entities: edited.Entities,
		})
	case editMedia(edited) != nil:
		// Covers both a replaced photo/video/file and a changed caption: the update doesn't say which.
		_, err = a.tg.EditMessageMedia(ctx, &bot.EditMessageMediaParams{ChatID: chatID, MessageID: msgID, Media: editMedia(edited)})
	case edited.Caption != "" || edited.CaptionEntities != nil:
		_, err = a.tg.EditMessageCaption(ctx, &bot.EditMessageCaptionParams{
			ChatID: chatID, MessageID: msgID, Caption: edited.Caption, CaptionEntities: edited.CaptionEntities,
		})
	default:
		return
	}
	if err != nil && !notModified(err) {
		a.log.Info("edit sync failed", "chat", chatID, "msg", msgID, "err", err)
	}
}

// editMedia is the media of an edited message in the form editMessageMedia takes, or nil for
// kinds it can't replace (voice, stickers, ...). File IDs work across chats for the same bot.
func editMedia(m *models.Message) models.InputMedia {
	switch {
	case len(m.Photo) > 0:
		return &models.InputMediaPhoto{Media: m.Photo[len(m.Photo)-1].FileID, Caption: m.Caption,
			CaptionEntities: m.CaptionEntities, ShowCaptionAboveMedia: m.ShowCaptionAboveMedia, HasSpoiler: m.HasMediaSpoiler}
	case m.Video != nil:
		return &models.InputMediaVideo{Media: m.Video.FileID, Caption: m.Caption,
			CaptionEntities: m.CaptionEntities, ShowCaptionAboveMedia: m.ShowCaptionAboveMedia, HasSpoiler: m.HasMediaSpoiler}
	case m.Animation != nil:
		return &models.InputMediaAnimation{Media: m.Animation.FileID, Caption: m.Caption,
			CaptionEntities: m.CaptionEntities, ShowCaptionAboveMedia: m.ShowCaptionAboveMedia, HasSpoiler: m.HasMediaSpoiler}
	case m.Audio != nil:
		return &models.InputMediaAudio{Media: m.Audio.FileID, Caption: m.Caption, CaptionEntities: m.CaptionEntities}
	case m.Document != nil:
		return &models.InputMediaDocument{Media: m.Document.FileID, Caption: m.Caption, CaptionEntities: m.CaptionEntities}
	}
	return nil
}

func (a *App) userEdit(ctx context.Context, m *models.Message) {
	if m.From == nil {
		return
	}
	if ban, _ := a.st.GetBan(ctx, m.From.ID); ban != nil {
		return
	}
	if target, _ := a.st.TopicMsgFor(ctx, m.Chat.ID, m.ID); target != 0 {
		if !a.exchangeEdited(ctx, m, target) {
			a.syncEdit(ctx, m, a.cfg.SupportChatID, target)
		}
	}
}

func (a *App) staffEdit(ctx context.Context, m *models.Message) {
	if uid, mid, _ := a.st.UserMsgFor(ctx, m.ID); uid != 0 {
		a.syncEdit(ctx, m, uid, mid)
	}
}
