package app

import (
	"context"
	"fmt"
	"html"
	"regexp"
	"strconv"
	"strings"
	"unicode"

	"github.com/go-telegram/bot"
	"github.com/go-telegram/bot/models"

	"github.com/dllz/bww-admin-helper-bot/internal/format"
	"github.com/dllz/bww-admin-helper-bot/internal/store"
)

// Taking over topics made by another bot (Livegram names them "Name | @username").
//
// The Bot API can't list a group's topics, so the bot learns them as it sees them:
//   - every message posted in a topic carries the topic's name, which is saved;
//   - when a user writes, a saved, unlinked topic whose name has their @username or ID is reused;
//   - when staff reply to a user's forwarded message in an unlinked topic, the topic is linked to that user;
//   - /link [id] links a topic by hand.

var (
	reUsername = regexp.MustCompile(`@([A-Za-z0-9_]{4,32})`)
	reUserID   = regexp.MustCompile(`(?:^|\D)(\d{5,15})(?:\D|$)`)
)

const variationSelector16 = rune(0xFE0F)

// parsedTopic is what a topic name says about its user.
type parsedTopic struct {
	Name     string
	Username string
	UserID   int64
}

func parseTopicName(name string) parsedTopic {
	var p parsedTopic
	if m := reUsername.FindAllStringSubmatch(name, -1); len(m) > 0 {
		p.Username = m[len(m)-1][1]
	}
	if m := reUserID.FindStringSubmatch(name); m != nil {
		p.UserID, _ = strconv.ParseInt(m[1], 10, 64)
	}
	head, _, _ := strings.Cut(name, " | ")
	head, _, _ = strings.Cut(head, " · ")
	p.Name = strings.TrimFunc(head, func(r rune) bool {
		return unicode.IsSpace(r) || unicode.Is(unicode.So, r) || unicode.Is(unicode.Sk, r) || r == variationSelector16
	})
	return p
}

func topicMatchesUser(name string, userID int64, username string) bool {
	p := parseTopicName(name)
	return (p.UserID != 0 && p.UserID == userID) || (username != "" && strings.EqualFold(p.Username, username))
}

// learnTopic saves topic names from service messages and from the topic-creation
// message Telegram attaches to every non-reply message in a topic.
func (a *App) learnTopic(ctx context.Context, m *models.Message) {
	var name string
	switch {
	case m.ForumTopicCreated != nil:
		name = m.ForumTopicCreated.Name
	case m.ForumTopicEdited != nil:
		name = m.ForumTopicEdited.Name
	case m.ReplyToMessage != nil && m.ReplyToMessage.ForumTopicCreated != nil:
		name = m.ReplyToMessage.ForumTopicCreated.Name
	}
	if name != "" && m.MessageThreadID != 0 {
		if err := a.st.SaveTopic(ctx, m.MessageThreadID, name); err != nil {
			a.log.Warn("save topic", "err", err)
		}
	}
}

// forwardedUser returns the original sender of the message m replies to, if Telegram reveals it.
func forwardedUser(m *models.Message) (u *models.User, hidden string) {
	r := m.ReplyToMessage
	if r == nil || r.ForwardOrigin == nil {
		return nil, ""
	}
	if o := r.ForwardOrigin.MessageOriginUser; o != nil {
		return &o.SenderUser, ""
	}
	if o := r.ForwardOrigin.MessageOriginHiddenUser; o != nil {
		return nil, o.SenderUserName
	}
	return nil, ""
}

// findOldTopic looks for an unlinked, previously seen topic for a user who has no ticket topic yet.
func (a *App) findOldTopic(ctx context.Context, t *store.Ticket) int {
	id, err := a.st.UnclaimedTopic(ctx, func(name string) bool { return topicMatchesUser(name, t.UserID, t.Username) })
	if err != nil {
		a.log.Warn("find old topic", "err", err)
	}
	return id
}

// adoptTopic links an existing topic to a user and posts and pins their card there.
func (a *App) adoptTopic(ctx context.Context, t *store.Ticket, threadID int) (*store.Ticket, error) {
	if err := a.st.ClaimThread(ctx, t.UserID, threadID); err != nil {
		return nil, err
	}
	t.ThreadID, t.CardMsgID, t.Closed = threadID, 0, false
	// The old bot may have closed it; reopening an open topic just fails harmlessly.
	if _, err := a.tg.ReopenForumTopic(ctx, &bot.ReopenForumTopicParams{
		ChatID: a.cfg.SupportChatID, MessageThreadID: threadID,
	}); err != nil && !notModified(err) {
		a.log.Debug("reopen adopted topic", "err", err)
	}
	a.postCard(ctx, t)
	return t, nil
}

// unlinkedTopicMessage handles a staff message in a topic that isn't linked to a user yet.
// It returns the ticket if the topic could be linked from a reply to a forwarded message.
func (a *App) unlinkedTopicMessage(ctx context.Context, m *models.Message) *store.Ticket {
	u, hidden := forwardedUser(m)
	if u == nil {
		name, _ := a.st.TopicName(ctx, m.MessageThreadID)
		p := parseTopicName(name)
		// The topic is named after someone who already writes to this bot but has no topic: link it.
		if known, _ := a.st.TicketByUsername(ctx, p.Username); known != nil && known.ThreadID == 0 {
			if t, err := a.adoptTopic(ctx, known, m.MessageThreadID); err == nil {
				return t
			}
		}
		looksLikeTicket := p.Username != "" || p.UserID != 0 || hidden != ""
		if _, done := a.hinted.LoadOrStore(m.MessageThreadID, true); looksLikeTicket && !done {
			text := "ℹ️ This topic isn't linked to a user yet, so messages here aren't delivered. " +
				"Reply to one of the user's forwarded messages, or use /link &lt;user id&gt;."
			if hidden != "" {
				text = "ℹ️ " + html.EscapeString(hidden) + " hides their account on forwards, so I can't tell who this topic is for. " +
					"It links automatically when they write to the bot again, or use /link &lt;user id&gt;."
			}
			a.reply(ctx, m, text, true)
		}
		return nil
	}
	t, err := a.ensureUser(ctx, u.ID, fullName(u), u.Username)
	if err != nil {
		a.log.Error("ensure user", "err", err)
		return nil
	}
	if t.ThreadID != 0 && t.ThreadID != m.MessageThreadID {
		a.reply(ctx, m, fmt.Sprintf("ℹ️ %s already has a ticket in %s. Use /link %d here to move it to this topic.",
			format.Mention(t.UserID, t.FullName), a.topicLink(t.ThreadID), t.UserID), true)
		return nil
	}
	if t, err = a.adoptTopic(ctx, t, m.MessageThreadID); err != nil {
		a.log.Error("adopt topic", "err", err)
		return nil
	}
	return t
}

// ensureUser returns the user's ticket row, creating it (without touching an existing profile) if needed.
func (a *App) ensureUser(ctx context.Context, userID int64, name, username string) (*store.Ticket, error) {
	t, err := a.st.TicketByUser(ctx, userID)
	if err != nil || t != nil {
		return t, err
	}
	return a.st.UpsertUser(ctx, userID, name, username, "")
}

// link handles /link [user id] inside a topic.
func (a *App) link(ctx context.Context, m *models.Message, current *store.Ticket, args string) {
	thread := m.MessageThreadID
	if !m.IsTopicMessage || thread == 0 {
		a.reply(ctx, m, "Use /link inside the topic you want to link.", false)
		return
	}
	topicName, _ := a.st.TopicName(ctx, thread)
	parsed := parseTopicName(topicName)

	var userID int64
	name, username := parsed.Name, parsed.Username
	switch {
	case args != "":
		id, err := strconv.ParseInt(strings.Fields(args)[0], 10, 64)
		if err != nil || id <= 0 {
			a.reply(ctx, m, "Usage: /link <user id>", false)
			return
		}
		userID = id
		if parsed.UserID != id {
			username = "" // the name's @username may belong to someone else
		}
	default:
		if u, _ := forwardedUser(m); u != nil {
			userID, name, username = u.ID, fullName(u), u.Username
		} else if t, _ := a.st.TicketByUsername(ctx, parsed.Username); t != nil {
			userID = t.UserID
		} else if parsed.UserID != 0 {
			userID = parsed.UserID
		}
	}
	if userID == 0 {
		a.reply(ctx, m, "I can't tell who this topic is for. Use /link <user id>, or reply to one of their forwarded messages with /link.", false)
		return
	}
	if current != nil && current.UserID == userID {
		a.reply(ctx, m, "This topic is already linked to that user.", false)
		return
	}
	t, err := a.ensureUser(ctx, userID, name, username)
	if err != nil {
		a.log.Error("ensure user", "err", err)
		return
	}
	previous := t.ThreadID
	if t, err = a.adoptTopic(ctx, t, thread); err != nil {
		a.log.Error("link", "err", err)
		a.reply(ctx, m, "⚠️ Could not link this topic.", false)
		return
	}
	text := fmt.Sprintf("🔗 Linked to %s (<code>%d</code>). Their messages now arrive here.", format.Mention(t.UserID, t.FullName), t.UserID)
	if previous != 0 && previous != thread {
		text += "\nTheir previous topic (" + a.topicLink(previous) + ") no longer gets messages."
	}
	if current != nil {
		text += "\n" + format.Mention(current.UserID, current.FullName) + " is no longer linked here."
	}
	a.reply(ctx, m, text, true)
}

// topicLink is a t.me link to a topic in the support group.
func (a *App) topicLink(threadID int) string {
	internal := strings.TrimPrefix(strconv.FormatInt(a.cfg.SupportChatID, 10), "-100")
	return fmt.Sprintf(`<a href="https://t.me/c/%s/%d">open</a>`, internal, threadID)
}
