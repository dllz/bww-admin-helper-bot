package app

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/go-telegram/bot/models"
)

func TestSettingsCommands(t *testing.T) {
	e := newEnv(t, true)
	e.handle(inGeneral(1, "/setgroup -1009999"))
	if e.app.werewolfGroup() != -1009999 || !strings.Contains(e.tg.lastSend(), "Found: <b>Wolves</b>") {
		t.Fatalf("setgroup: %d %q", e.app.werewolfGroup(), e.tg.lastSend())
	}
	e.handle(inGeneral(2, "/setgreeting Welcome to\nThe Origin support"))
	e.handle(dm(10, "/start"))
	if e.tg.lastSend() != "Welcome to\nThe Origin support" {
		t.Fatalf("greeting: %q", e.tg.lastSend())
	}
	e.handle(inGeneral(3, "/setautoreply Thanks, we'll be with you soon"))
	e.handle(dm(11, "help"))
	if s := e.tg.sends[len(e.tg.sends)-2]; s.ChatID != ann.ID || s.Text != "Thanks, we'll be with you soon" {
		t.Fatalf("auto reply: %+v", s)
	}
	e.handle(inGeneral(4, "/settings"))
	if s := e.tg.lastSend(); !strings.Contains(s, "-1009999") || !strings.Contains(s, "Thanks") {
		t.Fatalf("settings: %q", s)
	}
	e.handle(inGeneral(5, "/setautoreply off"))
	e.handle(inGeneral(6, "/setgreeting off"))
	if e.app.autoReply() != "" || e.app.greeting() != DefaultGreeting {
		t.Fatal("off should reset")
	}
	e.handle(inGeneral(7, "/setgroup nope"))
	if !strings.Contains(e.tg.lastSend(), "can't find a group") {
		t.Fatalf("bad name: %q", e.tg.lastSend())
	}
}

func TestPing(t *testing.T) {
	e := newEnv(t, true)
	e.app.startedAt = e.app.now().Add(-(26*time.Hour + 5*time.Minute))
	e.handle(inGeneral(1, "/ping"))
	if s := e.tg.lastSend(); !strings.Contains(s, "Pong") || !strings.Contains(s, "1d 2h") || !strings.Contains(s, "stats on") {
		t.Fatalf("ping: %q", s)
	}
	if e.tg.sends[len(e.tg.sends)-1].MessageThreadID != 0 {
		t.Fatal("ping in General should answer in General")
	}
}

func TestEveryMemberCountsAsAdmin(t *testing.T) {
	e := newEnv(t, false)
	e.tg.nonAdmins = map[int64]bool{staffer.ID: true}
	e.handle(inGeneral(1, "/setgroup -100123"))
	if e.app.werewolfGroup() != -100123 || !e.app.isAdminID(context.Background(), staffer.ID) {
		t.Fatalf("a normal member was refused: %q", e.tg.lastSend())
	}
}

func TestSettingsMembersOnly(t *testing.T) {
	e := newEnv(t, false)
	e.tg.outsiders = map[int64]bool{staffer.ID: true}
	e.handle(inGeneral(1, "/setgroup -100123"))
	if e.app.werewolfGroup() != -1001 || !strings.Contains(e.tg.lastSend(), "Only members") {
		t.Fatalf("outsider changed settings: %d %q", e.app.werewolfGroup(), e.tg.lastSend())
	}
	// anonymous admins post as the group itself
	m := inGeneral(2, "/setgroup -100123")
	m.From = &models.User{ID: 1087968824, IsBot: true}
	m.SenderChat = &models.Chat{ID: support}
	e.handle(m)
	if e.app.werewolfGroup() != -100123 {
		t.Fatal("anonymous admin should be allowed")
	}
}
