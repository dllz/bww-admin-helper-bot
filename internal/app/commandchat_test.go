package app

import (
	"context"
	"strings"
	"testing"

	"github.com/go-telegram/bot/models"

	"github.com/dllz/bww-admin-helper-bot/internal/plugin"
)

const other = int64(-1005)

func inOther(id int, text string) *models.Message {
	m := inGeneral(id, text)
	m.Chat.ID = other
	return m
}

func trust(t *testing.T, e *env, id int64) {
	t.Helper()
	if err := e.app.changeAdminChats(context.Background(), func(l []adminChat) []adminChat { return append(l, adminChat{id, "Admins"}) }); err != nil {
		t.Fatal(err)
	}
}

type otherPlugin struct {
	publicPlugin
	pressed []*plugin.Callback
}

func (p *otherPlugin) HandleCallback(_ context.Context, c *plugin.Callback) string {
	p.pressed = append(p.pressed, c)
	return ""
}

func TestCommandChat(t *testing.T) {
	e := newEnv(t, true)
	p := &otherPlugin{}
	if err := e.app.EnablePlugins(p); err != nil {
		t.Fatal(err)
	}
	e.handle(inOther(1, "/tickets"))
	if len(e.tg.sends) != 0 {
		t.Fatal("answered a staff command in a group that isn't set")
	}
	trust(t, e, other)

	e.handle(inOther(2, "/tickets"))
	last := e.tg.sends[len(e.tg.sends)-1]
	if last.ChatID != other || !strings.Contains(last.Text, "Tickets:") {
		t.Fatalf("%+v", last)
	}
	e.handle(inOther(3, "/ban 42 spam"))
	if b, _ := e.st.GetBan(context.Background(), 42); b == nil {
		t.Fatal("not banned")
	}
	e.handle(inOther(4, "/unban 42"))
	for _, c := range []string{"/link 42", "/scan", "/cleanupnotes", "/setadminchat"} {
		e.handle(inOther(5, c))
		if !strings.Contains(e.tg.lastSend(), "group with the tickets") {
			t.Fatalf("%s: %s", c, e.tg.lastSend())
		}
	}
	// Even in a topic with the same number as a ticket's, nothing reaches the player.
	e.handle(dm(10, "hello"))
	copies, sends := len(e.tg.copies), len(e.tg.sends)
	m := inOther(6, "just chatting")
	m.IsTopicMessage, m.MessageThreadID = true, 101
	e.handle(m)
	if len(e.tg.copies) != copies || len(e.tg.sends) != sends || len(p.group) != 1 {
		t.Fatal("ordinary messages must only be offered to forms")
	}
	m = inOther(7, "/close")
	m.IsTopicMessage, m.MessageThreadID = true, 101
	e.handle(m)
	if len(e.tg.closed) != 0 {
		t.Fatal("closed a ticket from another group's topic")
	}
	// Tickets are only shown in the support group.
	e.handle(dm(11, "hello again"))
	for _, s := range e.tg.sends[sends+1:] {
		if s.ChatID == other {
			t.Fatalf("notification in the other group: %s", s.Text)
		}
	}
	for _, c := range e.tg.copies[copies:] {
		if c.ChatID == other {
			t.Fatal("ticket message in the other group")
		}
	}

	press := func(chat int64) {
		e.app.Handle(context.Background(), nil, &models.Update{CallbackQuery: &models.CallbackQuery{ID: "q", From: *staffer, Data: p.Name() + ":x",
			Message: models.MaybeInaccessibleMessage{Message: &models.Message{ID: 9, Chat: models.Chat{ID: chat}}}}})
	}
	press(other)
	press(support)
	press(-1006)
	if len(p.pressed) != 2 || !p.pressed[0].Elsewhere || !p.pressed[0].InSupportGroup || p.pressed[1].Elsewhere {
		t.Fatalf("%+v", p.pressed)
	}
}
