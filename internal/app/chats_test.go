package app

import (
	"context"
	"strings"
	"testing"

	"github.com/go-telegram/bot/models"
)

func (e *env) press(user *models.User, chat int64, data string) string {
	e.app.Handle(context.Background(), nil, &models.Update{CallbackQuery: &models.CallbackQuery{ID: "q", From: *user, Data: data,
		Message: models.MaybeInaccessibleMessage{Message: &models.Message{ID: 9, Chat: models.Chat{ID: chat}}}}})
	return e.tg.answers[len(e.tg.answers)-1].Text
}

func (e *env) membership(c models.Chat, typ models.ChatMemberType) {
	e.app.Handle(context.Background(), nil, &models.Update{MyChatMember: &models.ChatMemberUpdated{Chat: c, NewChatMember: models.ChatMember{Type: typ}}})
}

func labels(m models.ReplyMarkup) string {
	k, ok := m.(*models.InlineKeyboardMarkup)
	if !ok || k == nil {
		return ""
	}
	var out []string
	for _, r := range k.InlineKeyboard {
		for _, b := range r {
			out = append(out, b.Text)
		}
	}
	return strings.Join(out, "|")
}

func TestPickAdminChat(t *testing.T) {
	e := newEnv(t, false)
	admins := models.Chat{ID: other, Title: "Origin admins", Type: models.ChatTypeSupergroup}
	e.membership(admins, models.ChatMemberTypeMember)
	e.membership(models.Chat{ID: -1006, Title: "Public", Username: "bworigin", Type: models.ChatTypeSupergroup}, models.ChatMemberTypeMember)
	e.handle(&models.Message{ID: 1, From: ann, Chat: models.Chat{ID: -1001, Title: "Wolves", Type: models.ChatTypeSupergroup}, Text: "hi"}) // the Werewolf group
	e.handle(&models.Message{ID: 1, From: ann, Chat: models.Chat{ID: -1007, Title: "Quiet", Type: models.ChatTypeGroup}, Text: "hi"})
	e.membership(models.Chat{ID: -1008, Title: "Left", Type: models.ChatTypeGroup}, models.ChatMemberTypeMember)
	e.membership(models.Chat{ID: -1008, Title: "Left", Type: models.ChatTypeGroup}, models.ChatMemberTypeLeft)
	e.app.Handle(context.Background(), nil, &models.Update{ChannelPost: &models.Message{Chat: models.Chat{ID: -1010, Title: "News", Type: models.ChatTypeChannel}}})

	e.handle(inGeneral(2, "/setadminchat"))
	last := e.tg.sends[len(e.tg.sends)-1]
	if got := labels(last.ReplyMarkup); got != "➕ Origin admins|➕ Quiet" {
		t.Fatalf("offered: %s", got)
	}
	host := &pluginHost{app: e.app, name: "x"}
	if ch := host.Channels(context.Background()); len(ch) != 1 || ch[0].ID != -1010 || ch[0].Title != "News" {
		t.Fatalf("channels: %+v", ch)
	}

	e.tg.chat = &models.ChatFullInfo{ID: other, Title: "Origin admins", Type: models.ChatTypeSupergroup}
	e.press(staffer, support, "chats:add:-1005")
	if s := e.tg.edits[len(e.tg.edits)-1]; !strings.Contains(s.Text, "Make <b>Origin admins</b> an admin chat?") || e.app.isCommandChat(other) {
		t.Fatalf("must ask first: %s", s.Text)
	}
	// Only from the support group, and only its members.
	e.press(staffer, -1007, "chats:yes:-1005")
	e.tg.outsiders = map[int64]bool{ann.ID: true}
	e.press(ann, support, "chats:yes:-1005")
	if e.app.isCommandChat(other) {
		t.Fatal("an outsider added an admin chat")
	}
	if got := e.press(staffer, support, "chats:yes:-1005"); got != "Added" || !e.app.isCommandChat(other) || e.tg.menus[0] != other {
		t.Fatal(got, e.tg.menus)
	}
	// It's in the database.
	again := New(e.tg, e.st, nil, e.app.cfg, "helperbot", e.app.log)
	if err := again.LoadSettings(context.Background()); err != nil || !again.isCommandChat(other) {
		t.Fatal("not stored", err)
	}
	e.handle(inGeneral(3, "/settings"))
	if s := e.tg.lastSend(); !strings.Contains(s, "Admin chats: <b>Origin admins</b>") {
		t.Fatal(s)
	}
	// Basic groups get a new ID when they become supergroups.
	e.handle(&models.Message{ID: 5, Chat: models.Chat{ID: other, Type: models.ChatTypeGroup}, MigrateToChatID: -100555})
	if e.app.isCommandChat(other) || !e.app.isCommandChat(-100555) {
		t.Fatal("didn't follow the group")
	}
	if got := e.press(staffer, support, "chats:del:-100555"); got != "Removed" || len(e.app.AdminChats()) != 0 || e.tg.menus[len(e.tg.menus)-1] != "deleted" {
		t.Fatal(got)
	}
}

func TestAdminChatByLink(t *testing.T) {
	e := newEnv(t, false)
	for _, c := range []struct {
		chat models.ChatFullInfo
		want string
	}{
		{models.ChatFullInfo{ID: other, Title: "A", Type: models.ChatTypeSupergroup}, "Make <b>A</b> an admin chat"},
		{models.ChatFullInfo{ID: other, Title: "A", Type: models.ChatTypeSupergroup, Username: "open"}, "public"},
		{models.ChatFullInfo{ID: -1001, Title: "W", Type: models.ChatTypeSupergroup}, "Werewolf group"},
		{models.ChatFullInfo{ID: support, Title: "S", Type: models.ChatTypeSupergroup}, "already work"},
		{models.ChatFullInfo{ID: -1010, Title: "N", Type: models.ChatTypeChannel}, "not a group"},
	} {
		e.tg.chat = &c.chat
		e.handle(inGeneral(1, "/setadminchat https://t.me/c/1005/77777"))
		if s := e.tg.lastSend(); !strings.Contains(s, "can't tell") { // the ID in the link is too short to be real
			t.Fatal(s)
		}
		e.handle(inGeneral(1, "/setadminchat https://t.me/c/1277936116/7"))
		if s := e.tg.lastSend(); !strings.Contains(s, c.want) {
			t.Fatalf("%+v: %s", c.chat, s)
		}
	}
	e.handle(inGeneral(2, "/setadminchat https://t.me/+AbCd"))
	if s := e.tg.lastSend(); !strings.Contains(s, "invite links") {
		t.Fatal(s)
	}
}

func TestPickWerewolfGroup(t *testing.T) {
	e := newEnv(t, true)
	e.membership(models.Chat{ID: -1006, Title: "Origin", Username: "bworigin", Type: models.ChatTypeSupergroup}, models.ChatMemberTypeAdministrator)
	e.handle(inGeneral(1, "/setgroup"))
	if got := labels(e.tg.sends[len(e.tg.sends)-1].ReplyMarkup); got != "Origin" {
		t.Fatal(got)
	}
	e.press(staffer, support, "chats:wolf:-1006")
	if e.app.werewolfGroup() != -1006 {
		t.Fatal("not set")
	}
}
