package app

import (
	"context"
	"errors"
	"html"
	"strings"

	"github.com/go-telegram/bot"
	"github.com/go-telegram/bot/models"

	"github.com/dllz/bww-admin-helper-bot/internal/plugin"
	"github.com/dllz/bww-admin-helper-bot/internal/store"
)

// /process runs an older message through the plugins again, because it was sent before the bot
// understood such messages. Nothing else happens to it: no relay, auto-reply, greeting or captcha.

const processUsage = "Reply to an older message with <code>/process</code> and I check it again as if it was just sent: " +
	"a request for a special, a name to book, a GIF choice or a contest picture.\n" +
	"In a ticket, reply to a message of the player. Elsewhere, reply to a colleague's message to start the form for a special with it."

const maxQuoted = 3000 // characters of the bot's messages to the player shown to staff

// rerun notes what a player gets while an old message of theirs is processed.
type rerun struct {
	user    int64
	replyTo int      // the old message in their chat, which the first answer replies to
	total   int      // messages that arrived
	unseen  []string // those without a copy in the ticket
	failed  error
}

type rerunKey struct{}

func rerunOf(ctx context.Context) *rerun {
	r, _ := ctx.Value(rerunKey{}).(*rerun)
	return r
}

// noteSent remembers how a message to a chat went, if that is the player whose message is processed.
func noteSent(ctx context.Context, chatID int64, err error) {
	r := rerunOf(ctx)
	switch {
	case r == nil || r.user != chatID:
	case err != nil:
		r.failed = err
	default:
		r.total++
	}
}

// processCommand handles /process.
func (a *App) processCommand(ctx context.Context, m *models.Message, t *store.Ticket) {
	if !a.isAdmin(ctx, m) {
		a.reply(ctx, m, "Only members of this group can use /process.", false)
		return
	}
	r := m.ReplyToMessage
	// In a topic, a message that isn't a reply points to the topic's first message.
	if r == nil || r.ForumTopicCreated != nil || m.IsTopicMessage && r.ID == m.MessageThreadID {
		a.reply(ctx, m, processUsage, true)
		return
	}
	if t == nil {
		a.processStaff(ctx, m, r)
		return
	}
	a.processPlayer(ctx, m, r, t)
}

// openForm says what someone is filling in, or "".
func (a *App) openForm(ctx context.Context, userID int64, staff bool) string {
	for _, p := range a.plugins {
		if f, ok := p.(plugin.FormHolder); ok {
			if what := f.OpenForm(ctx, userID, staff); what != "" {
				return what
			}
		}
	}
	return ""
}

// sentByPlayer finds the player's own message behind the one in their ticket that m replies to. why says it isn't theirs.
// id is 0 for a message another bot forwarded here before this one took over.
func (a *App) sentByPlayer(ctx context.Context, m *models.Message, t *store.Ticket) (id int, why string) {
	r := m.ReplyToMessage
	if r.From == nil || r.From.ID != a.tg.ID() { // the player's messages are copies the bot made
		if a.isNote(r) {
			return 0, "That's an internal note, not a message from the player."
		}
		return 0, "That message is from the team, not from the player. To plan a special yourself, use /newspecial in General."
	}
	if r.ID == t.CardMsgID {
		return 0, "That's the player card, not a message from the player."
	}
	if isMirror(r.Text) {
		return 0, "That's a message I sent the player. Reply to one the player wrote."
	}
	uid, mid, err := a.st.UserMsgFor(ctx, r.ID)
	if err != nil {
		a.log.Error("user message", "err", err)
		return 0, "⚠️ Something went wrong, please try again."
	}
	if uid == t.UserID && mid != 0 {
		return mid, ""
	}
	if uid != 0 {
		return 0, "That message came from someone else than the player this ticket belongs to now."
	}
	if u, _ := forwardedUser(m); u != nil && u.ID == t.UserID {
		return 0, ""
	}
	return 0, "That's one of my own messages, or I no longer know who sent it. Reply to a message the player wrote."
}

// processPlayer runs a player's message from a ticket again, as that player.
func (a *App) processPlayer(ctx context.Context, m, r *models.Message, t *store.Ticket) {
	id, why := a.sentByPlayer(ctx, m, t)
	if why != "" {
		a.reply(ctx, m, why, false)
		return
	}
	name := html.EscapeString(t.FullName)
	if ban, err := a.st.GetBan(ctx, t.UserID); err != nil {
		a.log.Error("ban lookup", "err", err)
		a.reply(ctx, m, "⚠️ Something went wrong, please try again.", false)
		return
	} else if ban != nil {
		a.reply(ctx, m, "🚫 "+name+" is banned, so I ignore their messages. /unban them first.", true)
		return
	}
	if what := a.openForm(ctx, t.UserID, false); what != "" {
		a.reply(ctx, m, "✋ "+name+" is still busy with "+what+", and this message would end up in it as an answer. "+
			"Try again when they've finished or cancelled that. I stop waiting for an answer after an hour at most.", true)
		return
	}
	// "typing…" tells whether they can be reached, before a name is booked that they never hear about.
	if _, err := a.tg.SendChatAction(ctx, &bot.SendChatActionParams{ChatID: t.UserID, Action: models.ChatActionTyping}); errors.Is(err, bot.ErrorForbidden) || errContains(err, "chat not found") {
		a.reply(ctx, m, "⚠️ "+name+" blocked me or deleted their account, so I can't answer them. I did nothing with the message.", true)
		return
	}

	old := *r // with its text, formatting, caption and media
	old.ID, old.MessageThreadID, old.IsTopicMessage = id, 0, false
	old.Chat = models.Chat{ID: t.UserID, Type: models.ChatTypePrivate}
	old.From = &models.User{ID: t.UserID, FirstName: t.FullName, Username: t.Username, LanguageCode: t.Language}
	old.SenderChat, old.ReplyToMessage, old.ForwardOrigin = nil, nil, nil

	run := &rerun{user: t.UserID, replyTo: id}
	by := a.pluginPrivate(plugin.WithReprocessing(context.WithValue(ctx, rerunKey{}, run)), &old)
	a.processed(ctx, m, by, run)
}

// processed tells staff what came of a player's message.
func (a *App) processed(ctx context.Context, m *models.Message, by string, run *rerun) {
	text := "✅ <b>" + html.EscapeString(by) + "</b> picked it up."
	if by == "" {
		text = "🔍 I found nothing to do in that message: no request for a special, name to book, GIF choice or contest picture that I can use now."
	}
	quoted := strings.Join(run.unseen, "\n\n")
	switch {
	case run.total == 0 && run.failed == nil:
		text += " The player got no message about it."
	case len(run.unseen) == 0 && run.total > 0:
		text += " What I sent the player is shown above."
	case len(run.unseen) > 0 && len([]rune(quoted)) <= maxQuoted:
		text += "\n\n<i>I sent the player:</i>\n\n" + quoted
	case len(run.unseen) > 0:
		text += " I answered the player."
	}
	if run.failed != nil {
		text += "\n\n⚠️ A message to the player wasn't delivered: " + html.EscapeString(run.failed.Error())
	}
	// Sent like a plugin's message: the quoted text can have times and emojis Telegram may refuse.
	h := &pluginHost{app: a, name: "process"}
	thread := 0
	if m.IsTopicMessage {
		thread = m.MessageThreadID
	}
	if _, err := h.sendReply(ctx, m.Chat.ID, thread, m.ID, text, nil); err != nil {
		a.log.Warn("report on processed message", "err", err)
	}
}

// processStaff offers a colleague's message outside tickets to plugins, for whoever sent /process.
func (a *App) processStaff(ctx context.Context, m, r *models.Message) {
	switch {
	case a.isNote(r):
		a.reply(ctx, m, "That's an internal note, so I leave it alone.", false)
		return
	case r.From == nil || r.From.IsBot && r.SenderChat == nil:
		a.reply(ctx, m, "That's a bot's message. To check a player's message, reply to it with /process in their ticket.", false)
		return
	case m.From == nil || m.SenderChat != nil:
		a.reply(ctx, m, "I can't tell who you are while you're anonymous. Turn that off for a moment, or ask someone else to do it.", false)
		return
	}
	if what := a.openForm(ctx, m.From.ID, true); what != "" {
		a.reply(ctx, m, "✋ You're still busy with "+what+". Finish or cancel that first.", true)
		return
	}
	old := *r
	old.ID, old.From, old.Chat = m.ID, m.From, m.Chat
	old.MessageThreadID, old.IsTopicMessage = m.MessageThreadID, m.IsTopicMessage
	old.SenderChat, old.ReplyToMessage, old.ForwardOrigin = nil, nil, nil
	for _, p := range a.plugins {
		if sp, ok := p.(plugin.StaffProcessor); ok && sp.ProcessStaff(ctx, &old) {
			a.reply(ctx, m, "✅ <b>"+html.EscapeString(p.Name())+"</b> picked it up. Continue with its questions here.", true)
			return
		}
	}
	a.reply(ctx, m, "🔍 I found no special in that message. Outside tickets that's all I look for. To check a player's message, reply to it with /process in their ticket.", false)
}
