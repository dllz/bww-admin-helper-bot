package app

import (
	"context"
	"html"
	"slices"
	"strings"

	"github.com/go-telegram/bot"
	"github.com/go-telegram/bot/models"

	"github.com/dllz/bww-admin-helper-bot/internal/store"
)

const mirrorLabel = "🤖 The bot sent the user:"

// isMirror reports whether a text in a ticket is the copy of something the bot sent the user.
func isMirror(text string) bool {
	for _, start := range []string{mirrorLabel, "🤖 The user sent /", "🤖 Auto-reply sent to the user:"} {
		if strings.HasPrefix(text, start) {
			return true
		}
	}
	return false
}

// mirrorPrivate shows a message the bot sent a user in their ticket, if they have one. It is added to the
// chat that is there, because an edit gives no notification. If it can't be, it's sent without a sound.
// It is linked to the original, so staff can reply to it, /delete it, and plugin edits carry over.
// replyTo is a message in the user's chat the original answered (0 if none).
func (a *App) mirrorPrivate(ctx context.Context, userID int64, sent *models.Message, replyTo int, label string, buttons []string) {
	defer lockIn(&a.showing, userID)()
	t, err := a.st.TicketByUser(ctx, userID)
	if err != nil || t == nil || t.ThreadID == 0 {
		return
	}
	target := 0
	if replyTo != 0 {
		target, _ = a.st.TopicMsgFor(ctx, userID, replyTo)
	}
	answer := part{MsgID: sent.ID, Label: label, Text: sent.Text, Entities: sent.Entities, Buttons: buttons}
	if last := a.lastExchange(userID, t.ThreadID); last != nil {
		// A command like /stats isn't in the ticket itself (target 0): the label of its answer names it.
		if replyTo == 0 || target == last.topicMsg || target == 0 && !last.team {
			if a.extend(ctx, userID, last, answer) {
				return
			}
		}
	}

	x := &exchange{thread: t.ThreadID, at: a.now(), Parts: []part{answer}}
	x.fit(0)
	text, entities := x.compose()
	p := &bot.SendMessageParams{
		ChatID: a.cfg.SupportChatID, MessageThreadID: t.ThreadID, Text: text, Entities: entities,
		LinkPreviewOptions: &models.LinkPreviewOptions{IsDisabled: bot.True()}, DisableNotification: true,
	}
	if target != 0 {
		p.ReplyParameters = &models.ReplyParameters{MessageID: target, AllowSendingWithoutReply: true}
	}
	send := func() (*models.Message, error) { return a.tg.SendMessage(ctx, p) }
	msg, err := withRetry(ctx, send)
	if plain := basicEntities(entities); refusedEntities(err, entities, plain) {
		p.Entities = plain
		msg, err = withRetry(ctx, send)
	}
	if err != nil {
		a.log.Info("show private message in ticket", "user", userID, "err", err)
		return
	}
	x.topicMsg = msg.ID
	a.exchanges.Store(userID, x)
	a.keepExchange(ctx, userID, x)
	a.linkMessages(ctx, userID, sent.ID, msg.ID)
}

func (a *App) linkMessages(ctx context.Context, userID int64, userMsg, topicMsg int) {
	if err := a.st.Link(ctx, userID, userMsg, topicMsg); err != nil {
		a.log.Error("link", "err", err)
	}
}

// mirrorEdit updates the ticket's copy of a private message the bot edited.
func (a *App) mirrorEdit(ctx context.Context, userID int64, edited *models.Message, msgID int, buttons []string) {
	defer lockIn(&a.showing, userID)()
	target, _ := a.st.TopicMsgFor(ctx, userID, msgID)
	if target == 0 {
		return
	}
	now := part{MsgID: msgID, Label: mirrorLabel + " (edited)", Text: edited.Text, Entities: edited.Entities, Buttons: buttons}
	x, i := &exchange{topicMsg: target, Parts: []part{now}}, 0 // a copy from before exchanges were kept
	if old := a.exchangeAt(ctx, userID, target); old != nil {
		if i = slices.IndexFunc(old.Parts, func(p part) bool { return p.MsgID == msgID }); i < 0 {
			return
		}
		x = old.with(slices.Clone(old.Parts)...)
		x.Parts[i] = now
	}
	x.fit(i)
	if err := a.editExchange(ctx, userID, x); err != nil {
		a.log.Info("update private message in ticket", "user", userID, "err", err)
	}
}

// sendPrivate sends a message to a user's private chat (as a reply to replyTo, if set) and shows it in their ticket.
func (a *App) sendPrivate(ctx context.Context, userID int64, replyTo int, label, text string, isHTML bool) {
	p := &bot.SendMessageParams{ChatID: userID, Text: text, LinkPreviewOptions: &models.LinkPreviewOptions{IsDisabled: bot.True()}}
	if isHTML {
		p.ParseMode = models.ParseModeHTML
	}
	if replyTo != 0 {
		p.ReplyParameters = &models.ReplyParameters{MessageID: replyTo, AllowSendingWithoutReply: true}
	}
	msg, err := withRetry(ctx, func() (*models.Message, error) { return a.tg.SendMessage(ctx, p) })
	if err != nil {
		a.log.Warn("send failed", "chat", userID, "err", err)
		return
	}
	a.mirrorPrivate(ctx, userID, msg, replyTo, label, nil)
}

// answer replies to a message. In a private chat the answer is also shown in the user's ticket.
func (a *App) answer(ctx context.Context, m *models.Message, text string, isHTML bool) {
	if m.Chat.Type != models.ChatTypePrivate {
		a.reply(ctx, m, text, isHTML)
		return
	}
	label := mirrorLabel
	if cmd, _, _ := strings.Cut(m.Text, " "); strings.HasPrefix(cmd, "/") {
		label = "🤖 The user sent " + cmd + ", the bot answered:"
	}
	a.sendPrivate(ctx, m.Chat.ID, m.ID, label, text, isHTML)
}

// repliedTicketMessage is the message a staff command replied to, and what it shows of the user's chat (none if it was never there).
// ok=false means the command was answered with why it can't be used.
func (a *App) repliedTicketMessage(ctx context.Context, m *models.Message, t *store.Ticket, cmd, what string) (topicMsg int, userMsgs []int, ok bool) {
	r := m.ReplyToMessage
	if r == nil || r.ID == m.MessageThreadID {
		a.reply(ctx, m, "Reply to the message with /"+cmd+". "+what, false)
		return 0, nil, false
	}
	if r.ID == t.CardMsgID {
		a.reply(ctx, m, "That's the player card, it stays.", false)
		return 0, nil, false
	}
	userMsgs, err := a.st.UserMsgsFor(ctx, t.UserID, r.ID)
	if err != nil {
		a.log.Error("user messages", "err", err)
		a.reply(ctx, m, "⚠️ Something went wrong, please try again.", false)
		return 0, nil, false
	}
	return r.ID, userMsgs, true
}

// deleteForUser deletes messages in the user's chat. It reports whether they're gone; if not, staff are told why.
func (a *App) deleteForUser(ctx context.Context, m *models.Message, userID int64, msgIDs []int) bool {
	for _, id := range msgIDs {
		_, err := a.tg.DeleteMessage(ctx, &bot.DeleteMessageParams{ChatID: userID, MessageID: id})
		if err != nil && !errContains(err, "message to delete not found") {
			a.reply(ctx, m, "⚠️ Couldn't delete it in the user's chat: "+html.EscapeString(err.Error())+
				"\nTelegram only lets bots delete messages from the last 48 hours.", true)
			return false
		}
	}
	return true
}

func (a *App) deleteInSupport(ctx context.Context, ids ...int) {
	for _, id := range ids {
		if _, err := a.tg.DeleteMessage(ctx, &bot.DeleteMessageParams{ChatID: a.cfg.SupportChatID, MessageID: id}); err != nil {
			a.log.Info("delete in topic", "msg", id, "err", err)
		}
	}
}

// deleteMessage deletes the message a staff member replied to with /delete, in the topic and in the user's chat.
func (a *App) deleteMessage(ctx context.Context, m *models.Message, t *store.Ticket, cmd string) {
	topicMsg, userMsgs, ok := a.repliedTicketMessage(ctx, m, t, cmd, "It is deleted here and in the user's chat.")
	if !ok {
		return
	}
	if !a.deleteForUser(ctx, m, t.UserID, userMsgs) {
		return
	}
	a.deleteInSupport(ctx, topicMsg, m.ID)
}

// makePrivate removes a message from the user's chat but keeps it in the topic as an internal note.
func (a *App) makePrivate(ctx context.Context, m *models.Message, t *store.Ticket) {
	topicMsg, userMsgs, ok := a.repliedTicketMessage(ctx, m, t, "makeprivate",
		"It is removed from the user's chat and kept here as an internal note.")
	if !ok {
		return
	}
	if len(userMsgs) == 0 {
		a.reply(ctx, m, "The user never got that message, so it's already private.", false)
		return
	}
	if !a.deleteForUser(ctx, m, t.UserID, userMsgs) {
		return
	}
	// Unlinked, so later edits stay here and replies to it don't point at the deleted message.
	if err := a.st.Unlink(ctx, topicMsg); err != nil {
		a.log.Error("unlink", "err", err)
	}
	a.deleteInSupport(ctx, m.ID)
	target := &models.Message{ID: topicMsg, Chat: m.Chat, IsTopicMessage: m.IsTopicMessage, MessageThreadID: m.MessageThreadID}
	a.reply(ctx, target, "🔒 Made private: removed from the user's chat, kept here as an internal note.", false)
}
