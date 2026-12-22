package app

import (
	"context"
	"testing"

	"github.com/go-telegram/bot/models"

	"github.com/dllz/bww-admin-helper-bot/internal/plugin"
)

const wolves = int64(-1001) // newEnv's Werewolf group

type pinPlugin struct {
	buttonPlugin
	pinned []int
}

func (p *pinPlugin) HandlePinned(_ context.Context, _ int64, m *models.Message) {
	p.pinned = append(p.pinned, m.ID)
}

func (p *pinPlugin) Commands() []plugin.Command {
	handle := func(_ context.Context, c *plugin.Call) { p.calls = append(p.calls, c) }
	return []plugin.Command{{Name: "keep", AdminOnly: true, GameGroup: true, Handle: handle}, {Name: "other", Handle: handle}}
}

func inWolves(from *models.User, text string) *models.Message {
	return &models.Message{ID: 5, From: from, Chat: models.Chat{ID: wolves, Type: models.ChatTypeSupergroup}, Text: text}
}

func TestStaffCommandInGameGroup(t *testing.T) {
	e := newEnv(t, false)
	p := &pinPlugin{}
	if err := e.app.EnablePlugins(p); err != nil {
		t.Fatal(err)
	}
	e.tg.outsiders = map[int64]bool{ann.ID: true}
	e.handle(inWolves(ann, "/keep"))
	e.handle(inWolves(staffer, "/other"))
	if len(p.calls) != 0 || len(e.tg.sends) != 0 {
		t.Fatalf("a player, or a command that isn't for that group: %d calls, %d messages", len(p.calls), len(e.tg.sends))
	}
	e.handle(inWolves(staffer, "/keep 2h"))
	if len(p.calls) != 1 || p.calls[0].Args != "2h" {
		t.Fatalf("%+v", p.calls)
	}

	press := func(chat int64) {
		e.app.Handle(context.Background(), nil, &models.Update{CallbackQuery: &models.CallbackQuery{ID: "q", From: *ann, Data: "test:y",
			Message: models.MaybeInaccessibleMessage{Message: &models.Message{ID: 7, Chat: models.Chat{ID: chat}}}}})
	}
	press(wolves)
	press(-1077)
	if len(p.pressed) != 1 || p.pressed[0].InSupportGroup || p.pressed[0].Private {
		t.Fatalf("%+v", p.pressed)
	}
}

func TestPinsAreSeen(t *testing.T) {
	e := newEnv(t, false)
	p := &pinPlugin{}
	if err := e.app.EnablePlugins(p); err != nil {
		t.Fatal(err)
	}
	pin := func(chat int64, by *models.User) {
		m := inWolves(by, "")
		m.Chat.ID = chat
		m.PinnedMessage = &models.MaybeInaccessibleMessage{Message: &models.Message{ID: 33}}
		e.handle(m)
	}
	pin(support, staffer)
	pin(wolves, &models.User{ID: 1, IsBot: true}) // the bot itself
	if len(p.pinned) != 0 {
		t.Fatal(p.pinned)
	}
	pin(wolves, staffer)
	if len(p.pinned) != 1 || p.pinned[0] != 33 {
		t.Fatal(p.pinned)
	}
}

func TestAdminsToTag(t *testing.T) {
	e := newEnv(t, false)
	p := &testPlugin{}
	if err := e.app.EnablePlugins(p); err != nil {
		t.Fatal(err)
	}
	e.tg.admins = map[int64][]int64{other: {1, 7, 8}, wolves: {8, 9, 10}}
	e.tg.outsiders = map[int64]bool{10: true} // not in the admin chat
	var ids []int64
	for _, u := range p.h.Admins(context.Background(), other) {
		ids = append(ids, u.ID)
	}
	if len(ids) != 3 || ids[0] != 7 || ids[1] != 8 || ids[2] != 9 {
		t.Fatal(ids)
	}
}
