package app

import (
	"context"
	"strings"
	"testing"

	"github.com/go-telegram/bot/models"
)

// oldTopicMsg is a staff message in a topic created by another bot. Telegram attaches
// the topic-creation message as reply_to_message for non-reply messages in a topic.
func oldTopicMsg(thread, id int, topicName, text string) *models.Message {
	m := inTopic(thread, id, text)
	m.ReplyToMessage = &models.Message{ID: thread, ForumTopicCreated: &models.ForumTopicCreated{Name: topicName}}
	return m
}

func forwardedFrom(u *models.User) *models.Message {
	return &models.Message{ID: 77, ForwardOrigin: &models.MessageOrigin{
		Type: models.MessageOriginTypeUser, MessageOriginUser: &models.MessageOriginUser{SenderUser: *u}}}
}

func TestParseTopicName(t *testing.T) {
	cases := []struct {
		in, name, user string
		id             int64
	}{
		{"Beck | @craewm", "Beck", "craewm", 0},
		{"🟢 『 Yuno 🐾 | @Unlucky_shit", "『 Yuno", "Unlucky_shit", 0},
		{"Daniel The Doc | @falconza", "Daniel The Doc", "falconza", 0},
		{"Ann · 123456789", "Ann", "", 123456789},
		{"Rules", "Rules", "", 0},
	}
	for _, c := range cases {
		p := parseTopicName(c.in)
		if p.Name != c.name || p.Username != c.user || p.UserID != c.id {
			t.Errorf("%q: got %+v", c.in, p)
		}
	}
}

func TestDMTakesOverLearnedLivegramTopic(t *testing.T) {
	e := newEnv(t, false)
	e.handle(oldTopicMsg(50, 900, "🟢 Ann | @ann_w", "anyone looked at this?"))
	if !strings.Contains(e.tg.lastSend(), "isn't linked") {
		t.Fatalf("expected one-time hint, got %q", e.tg.lastSend())
	}
	e.handle(oldTopicMsg(50, 901, "🟢 Ann | @ann_w", "still nothing"))
	if n := len(e.tg.sends); n != 1 {
		t.Fatalf("hint must be posted once, got %d sends", n)
	}

	e.handle(dm(10, "hi again"))
	if len(e.tg.topics) != 0 {
		t.Fatal("must reuse the Livegram topic instead of creating one")
	}
	tk := ticket(t, e)
	if tk.ThreadID != 50 || tk.CardMsgID == 0 {
		t.Fatalf("not adopted: %+v", tk)
	}
	if len(e.tg.reopened) != 1 || e.tg.copies[0].MessageThreadID != 50 || e.tg.sends[1].MessageThreadID != 50 {
		t.Fatal("card/message not posted in the old topic")
	}

	e.handle(oldTopicMsg(50, 902, "🟢 Ann | @ann_w", "welcome back"))
	if c := e.tg.copies[len(e.tg.copies)-1]; c.ChatID != ann.ID {
		t.Fatalf("staff reply not relayed after takeover: %+v", c)
	}
}

func TestStaffReplyToForwardAdoptsTopic(t *testing.T) {
	e := newEnv(t, false)
	r := inTopic(60, 900, "we're on it")
	r.ReplyToMessage = forwardedFrom(ann)
	e.handle(r)
	tk := ticket(t, e)
	if tk.ThreadID != 60 {
		t.Fatalf("topic not adopted: %+v", tk)
	}
	if c := e.tg.copies[0]; c.ChatID != ann.ID || c.MessageID != 900 {
		t.Fatalf("reply not delivered: %+v", c)
	}
	e.handle(dm(10, "thanks"))
	if len(e.tg.topics) != 0 || e.tg.copies[1].MessageThreadID != 60 {
		t.Fatal("user's next message should land in the adopted topic")
	}
}

func TestPlainStaffMessageLinksKnownUsername(t *testing.T) {
	e := newEnv(t, false)
	ctx := context.Background()
	// Ann is known (e.g. linked once, then her topic was unlinked) but has no topic now.
	if _, err := e.st.UpsertUser(ctx, ann.ID, "Ann", "ann_w", ""); err != nil {
		t.Fatal(err)
	}
	e.handle(oldTopicMsg(90, 900, "🟢 Ann | @ann_w", "it's safe until you share it"))
	if tk := ticket(t, e); tk.ThreadID != 90 {
		t.Fatalf("not linked by username: %+v", tk)
	}
	if c := e.tg.copies[len(e.tg.copies)-1]; c.ChatID != ann.ID || c.MessageID != 900 {
		t.Fatalf("plain staff message not delivered: %+v", c)
	}
}

func TestHiddenForwardExplains(t *testing.T) {
	e := newEnv(t, false)
	r := inTopic(61, 900, "hello?")
	r.ReplyToMessage = &models.Message{ID: 70, ForwardOrigin: &models.MessageOrigin{
		Type: models.MessageOriginTypeHiddenUser, MessageOriginHiddenUser: &models.MessageOriginHiddenUser{SenderUserName: "Shy <3"}}}
	e.handle(r)
	if !strings.Contains(e.tg.lastSend(), "Shy &lt;3 hides their account") || len(e.tg.copies) != 0 {
		t.Fatalf("hidden forward: %q copies=%d", e.tg.lastSend(), len(e.tg.copies))
	}
}

func TestNonTicketTopicsStayQuiet(t *testing.T) {
	e := newEnv(t, false)
	e.handle(oldTopicMsg(70, 900, "Rules", "team chat"))
	if len(e.tg.sends) != 0 || len(e.tg.copies) != 0 {
		t.Fatal("ordinary topics must be left alone")
	}
}

func TestLinkCommand(t *testing.T) {
	e := newEnv(t, false)
	e.handle(dm(10, "hi")) // Ann gets a new topic (101) before staff find her old one
	e.handle(oldTopicMsg(80, 900, "Someone | @someone", "/link 42"))
	if tk := ticket(t, e); tk.ThreadID != 80 || tk.FullName != "Ann" {
		t.Fatalf("/link id: %+v", tk)
	}
	if !strings.Contains(e.tg.lastSend(), "Linked to") || !strings.Contains(e.tg.lastSend(), "previous topic") {
		t.Fatalf("reply: %q", e.tg.lastSend())
	}

	// /link with no id resolves the @username in the topic name to a known user.
	e.handle(oldTopicMsg(81, 901, "Ann | @ann_w", "/link"))
	if tk := ticket(t, e); tk.ThreadID != 81 {
		t.Fatalf("/link by topic username: %+v", tk)
	}
	e.handle(oldTopicMsg(81, 902, "Ann | @ann_w", "/link"))
	if !strings.Contains(e.tg.lastSend(), "already linked") {
		t.Fatalf("relink same user: %q", e.tg.lastSend())
	}

	e.handle(oldTopicMsg(82, 903, "Mystery", "/link"))
	if !strings.Contains(e.tg.lastSend(), "can't tell") {
		t.Fatalf("unknown topic: %q", e.tg.lastSend())
	}

	// A user who never wrote to the bot can be linked by ID; their row is created.
	e.handle(oldTopicMsg(83, 904, "Zephyr | @Z3ph_yr", "/link 555"))
	if tk, _ := e.st.TicketByUser(context.Background(), 555); tk == nil || tk.ThreadID != 83 || tk.FullName != "Zephyr" {
		t.Fatalf("link unknown user: %+v", tk)
	}
}
