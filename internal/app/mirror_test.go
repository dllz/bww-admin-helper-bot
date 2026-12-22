package app

import (
	"context"
	"strings"
	"testing"

	"github.com/go-telegram/bot"
	"github.com/go-telegram/bot/models"

	"github.com/dllz/bww-admin-helper-bot/internal/plugin"
	"github.com/dllz/bww-admin-helper-bot/internal/plugins/events"
)

// inTicket are the messages the bot wrote in the support group.
func (e *env) inTicket() (out []*bot.SendMessageParams) {
	for _, s := range e.tg.sends {
		if s.ChatID == support {
			out = append(out, s)
		}
	}
	return out
}

func TestTicketShowsTheChatWithTheBotQuietly(t *testing.T) {
	e, _ := processEnv(t, dm(10, "hi"))
	e.storeSpecial(t)
	if e.tg.copies[0].DisableNotification {
		t.Fatal("a message for the team must notify")
	}

	for i, step := range []struct{ text, answer string }{
		{"I book Robin", "Robin</b> is yours"},
		{"/names", "Taken:"},
		{"/special", "title"},
		{"Winter games", "date"}, // an answer in the form
		{"/booked", "Robin"},
		{"/cancel", "Cancelled"},
	} {
		copies, sends := len(e.tg.copies), len(e.inTicket())
		e.handle(dm(20+i, step.text))
		if len(e.tg.copies) != copies+1 || e.tg.copies[copies].MessageID != 20+i || !e.tg.copies[copies].DisableNotification {
			t.Fatalf("%s: the player's message should be in the ticket once, quietly", step.text)
		}
		all := ""
		for _, s := range e.inTicket()[sends:] {
			if s.MessageThreadID != 101 || !s.DisableNotification {
				t.Fatalf("%s: %+v", step.text, s)
			}
			all += s.Text
		}
		wantText(t, all, "The bot sent the user", step.answer)
	}

	e.handle(dm(40, "thanks, one more question"))
	if e.tg.copies[len(e.tg.copies)-1].DisableNotification {
		t.Fatal("a message for the team must notify")
	}
}

func TestBotCommandOpensNoTicket(t *testing.T) {
	e := newEnv(t, false)
	if err := e.app.EnablePlugins(events.New(nil)); err != nil {
		t.Fatal(err)
	}
	e.handle(dm(10, "/specials"))
	if len(e.tg.topics) != 0 || len(e.tg.copies) != 0 || !strings.Contains(e.tg.lastSend(), "No specials") {
		t.Fatalf("topics %d, copies %d, %s", len(e.tg.topics), len(e.tg.copies), e.tg.lastSend())
	}
}

func TestTicketCopyWithTimesOnOldServer(t *testing.T) {
	e, _ := processEnv(t, dm(10, "hi"))
	e.storeSpecial(t)
	e.tg.oldServer = true
	e.handle(dm(11, "/specials"))
	wantText(t, e.tg.lastSend(), "The bot sent the user", "Villains")
}

// chatPlugin answers every private message in all the ways a plugin can.
type chatPlugin struct{ testPlugin }

func (p *chatPlugin) HandlePrivate(ctx context.Context, m *models.Message) bool {
	if m.Text == "for the team" {
		p.h.RelayToTeam(ctx, m)
		return true
	}
	p.h.Relay(ctx, m)
	_, _ = p.h.Send(ctx, m.From.ID, 0, "one")
	_, _ = p.h.SendPrivate(ctx, m.From.ID, "two", plugin.Button{Text: "Yes", Data: "y"})
	_, _ = p.h.ReplyPrivate(ctx, m, "three")
	return true
}

func TestNoPluginChatNotifies(t *testing.T) {
	e := newEnv(t, false)
	if err := e.app.EnablePlugins(&chatPlugin{}); err != nil {
		t.Fatal(err)
	}
	e.handle(dm(10, "hello bot")) // also opens the ticket
	all := ""
	for _, s := range e.inTicket() {
		if !s.DisableNotification {
			t.Fatalf("notifies: %+v", s)
		}
		all += s.Text
	}
	wantText(t, all, "one", "two", "three")
	if len(e.tg.copies) != 1 || !e.tg.copies[0].DisableNotification {
		t.Fatalf("%+v", e.tg.copies)
	}
	e.handle(dm(11, "for the team"))
	if len(e.tg.copies) != 2 || e.tg.copies[1].DisableNotification {
		t.Fatal("a message for the team must notify")
	}
}
