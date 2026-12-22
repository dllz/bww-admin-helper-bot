package app

import (
	"context"
	"html"
	"strings"

	"github.com/go-telegram/bot"
	"github.com/go-telegram/bot/models"

	"github.com/dllz/bww-admin-helper-bot/internal/store"
)

const mirrorLabel = "🤖 <i>The bot sent the user:</i>"

// isMirror reports whether a text in a ticket is the copy of something the bot sent the user.
func isMirror(text string) bool {
	for _, start := range []string{"🤖 The bot sent the user:", "🤖 The user sent /", "🤖 Auto-reply sent to the user:"} {
		if strings.HasPrefix(text, start) {
			return true
		}
	}
	return false
}

// mirrorNote is how a message the bot sent a user privately shows in their ticket.
// label is HTML; text is HTML when isHTML is set.
func mirrorNote(label, text string, isHTML bool, buttons []string) string {
	if !isHTML {
		text = html.EscapeString(text)
	}
	note := label + "\n\n" + text
	if len(buttons) > 0 {
		names := make([]string, len(buttons))
		for i, b := range buttons {
			names[i] = "[" + html.EscapeString(b) + "]"
		}
		note += "\n" + strings.Join(names, " ")
	}
	return note
}

// mirrorPrivate shows a message the bot sent a user (sentID in their chat) in their ticket, if they have one.
// It gives no notification: the bot already answered, so nobody has to do anything.
// The copy is linked to the original, so staff can reply to it, /delete it, and plugin edits carry over.
// replyTo is a message in the user's chat the original answered (0 if none).
func (a *App) mirrorPrivate(ctx context.Context, userID int64, sentID, replyTo int, label, text string, isHTML bool, buttons []string) {
	t, err := a.st.TicketByUser(ctx, userID)
	if err != nil || t == nil || t.ThreadID == 0 {
		return
	}
	p := &bot.SendMessageParams{
		ChatID: a.cfg.SupportChatID, MessageThreadID: t.ThreadID, Text: mirrorNote(label, text, isHTML, buttons),
		ParseMode: models.ParseModeHTML, LinkPreviewOptions: &models.LinkPreviewOptions{IsDisabled: bot.True()},
		DisableNotification: true,
	}
	if replyTo != 0 {
		if target, _ := a.st.TopicMsgFor(ctx, userID, replyTo); target != 0 {
			p.ReplyParameters = &models.ReplyParameters{MessageID: target, AllowSendingWithoutReply: true}
		}
	}
	msg, err := a.sendFormatted(ctx, p)
	if errContains(err, "message is too long") { // it only fits without the label and the buttons
		p.Text = mirrorNote("", text, isHTML, nil)
		msg, err = a.sendFormatted(ctx, p)
	}
	if err != nil {
		a.log.Info("show private message in ticket", "user", userID, "err", err)
		return
	}
	if sentID != 0 {
		if err := a.st.Link(ctx, userID, sentID, msg.ID); err != nil {
			a.log.Error("link", "err", err)
		}
	}
}

// mirrorEdit updates the ticket's copy of a private message the bot edited.
func (a *App) mirrorEdit(ctx context.Context, userID int64, msgID int, text string, isHTML bool, buttons []string) {
	target, _ := a.st.TopicMsgFor(ctx, userID, msgID)
	if target == 0 {
		return
	}
	_, err := a.tg.EditMessageText(ctx, &bot.EditMessageTextParams{
		ChatID: a.cfg.SupportChatID, MessageID: target, Text: mirrorNote(mirrorLabel+" <i>(edited)</i>", text, isHTML, buttons),
		ParseMode: models.ParseModeHTML, LinkPreviewOptions: &models.LinkPreviewOptions{IsDisabled: bot.True()},
	})
	if err != nil && !notModified(err) {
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
	a.mirrorPrivate(ctx, userID, msg.ID, replyTo, label, text, isHTML, nil)
}

// answer replies to a message. In a private chat the answer is also shown in the user's ticket.
func (a *App) answer(ctx context.Context, m *models.Message, text string, isHTML bool) {
	if m.Chat.Type != models.ChatTypePrivate {
		a.reply(ctx, m, text, isHTML)
		return
	}
	label := mirrorLabel
	if cmd, _, _ := strings.Cut(m.Text, " "); strings.HasPrefix(cmd, "/") {
		label = "🤖 <i>The user sent</i> <code>" + html.EscapeString(cmd) + "</code><i>, the bot answered:</i>"
	}
	a.sendPrivate(ctx, m.Chat.ID, m.ID, label, text, isHTML)
}

// repliedTicketMessage is the message a staff command replied to, and its copy in the user's chat (0 if none).
// ok=false means the command was answered with why it can't be used.
func (a *App) repliedTicketMessage(ctx context.Context, m *models.Message, t *store.Ticket, cmd, what string) (topicMsg, userMsg int, ok bool) {
	r := m.ReplyToMessage
	if r == nil || r.ID == m.MessageThreadID {
		a.reply(ctx, m, "Reply to the message with /"+cmd+". "+what, false)
		return 0, 0, false
	}
	if r.ID == t.CardMsgID {
		a.reply(ctx, m, "That's the player card, it stays.", false)
		return 0, 0, false
	}
	if uid, mid, _ := a.st.UserMsgFor(ctx, r.ID); uid == t.UserID {
		userMsg = mid
	}
	return r.ID, userMsg, true
}

// deleteForUser deletes a message in the user's chat. It reports whether it's gone; if not, staff are told why.
func (a *App) deleteForUser(ctx context.Context, m *models.Message, userID int64, msgID int) bool {
	_, err := a.tg.DeleteMessage(ctx, &bot.DeleteMessageParams{ChatID: userID, MessageID: msgID})
	if err != nil && !errContains(err, "message to delete not found") {
		a.reply(ctx, m, "⚠️ Couldn't delete it in the user's chat: "+html.EscapeString(err.Error())+
			"\nTelegram only lets bots delete messages from the last 48 hours.", true)
		return false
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
	topicMsg, userMsg, ok := a.repliedTicketMessage(ctx, m, t, cmd, "It is deleted here and in the user's chat.")
	if !ok {
		return
	}
	if userMsg != 0 && !a.deleteForUser(ctx, m, t.UserID, userMsg) {
		return
	}
	a.deleteInSupport(ctx, topicMsg, m.ID)
}

// makePrivate removes a message from the user's chat but keeps it in the topic as an internal note.
func (a *App) makePrivate(ctx context.Context, m *models.Message, t *store.Ticket) {
	topicMsg, userMsg, ok := a.repliedTicketMessage(ctx, m, t, "makeprivate",
		"It is removed from the user's chat and kept here as an internal note.")
	if !ok {
		return
	}
	if userMsg == 0 {
		a.reply(ctx, m, "The user never got that message, so it's already private.", false)
		return
	}
	if !a.deleteForUser(ctx, m, t.UserID, userMsg) {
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
