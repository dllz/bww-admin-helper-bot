package app

import (
	"strings"
	"testing"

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
	if e.tg.lastSend() != "Thanks, we'll be with you soon" {
		t.Fatalf("auto reply: %q", e.tg.lastSend())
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
	if !strings.Contains(e.tg.lastSend(), "Usage") {
		t.Fatalf("bad id: %q", e.tg.lastSend())
	}
}

func TestSettingsAdminOnly(t *testing.T) {
	e := newEnv(t, false)
	e.tg.nonAdmins = map[int64]bool{staffer.ID: true}
	e.handle(inGeneral(1, "/setgroup -100123"))
	if e.app.werewolfGroup() != -1001 || !strings.Contains(e.tg.lastSend(), "Only admins") {
		t.Fatalf("non-admin changed settings: %d %q", e.app.werewolfGroup(), e.tg.lastSend())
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
