package app

import (
	"context"
	"strings"
	"testing"

	"github.com/go-telegram/bot/models"

	"github.com/dllz/bww-admin-helper-bot/internal/plugin"
)

type testPlugin struct {
	h     plugin.Host
	calls []*plugin.Call
	cmds  []plugin.Command
}

func (p *testPlugin) Name() string                  { return "test" }
func (p *testPlugin) Init(h plugin.Host)            { p.h = h }
func (p *testPlugin) Run(ctx context.Context) error { return nil }
func (p *testPlugin) Commands() []plugin.Command {
	if p.cmds != nil {
		return p.cmds
	}
	return []plugin.Command{
		{Name: "hello", Help: "/hello: test", Handle: func(ctx context.Context, c *plugin.Call) {
			p.calls = append(p.calls, c)
			_ = p.h.Data().Set(ctx, "k", c.Args)
			p.h.Reply(ctx, c.Msg, "hi <b>there</b>")
		}},
		{Name: "secret", AdminOnly: true, Handle: func(ctx context.Context, c *plugin.Call) { p.calls = append(p.calls, c) }},
	}
}

func TestPluginCommandsAreRouted(t *testing.T) {
	e := newEnv(t, false)
	p := &testPlugin{}
	if err := e.app.EnablePlugins(p); err != nil {
		t.Fatal(err)
	}
	e.handle(dm(10, "q")) // Ann's ticket in topic 101
	e.handle(inTopic(101, 600, "/hello world"))
	if len(p.calls) != 1 || p.calls[0].Args != "world" || p.calls[0].Ticket == nil || p.calls[0].Ticket.UserID != ann.ID {
		t.Fatalf("call: %+v", p.calls)
	}
	if e.tg.lastSend() != "hi <b>there</b>" || len(e.tg.copies) != 1 {
		t.Fatal("plugin reply wrong, or the command leaked to the user")
	}
	if v, _, _ := e.st.PluginGet(context.Background(), "test", "k"); v != "world" {
		t.Fatalf("plugin data: %q", v)
	}
	e.handle(inGeneral(601, "/help"))
	if !strings.Contains(e.tg.lastSend(), "/hello: test") {
		t.Fatal("plugin help missing")
	}
	e.tg.outsiders = map[int64]bool{staffer.ID: true}
	e.handle(inGeneral(602, "/secret"))
	if len(p.calls) != 1 || !strings.Contains(e.tg.lastSend(), "Only members") {
		t.Fatal("admin-only plugin command ran for an outsider")
	}
	if len(e.app.StaffBotCommands()) != len(coreList)+2 {
		t.Fatal("plugin commands not listed")
	}
}

type privatePlugin struct{ testPlugin }

func (p *privatePlugin) HandlePrivate(ctx context.Context, m *models.Message) bool {
	if m.Text == "mine" {
		_, _ = p.h.SendPrivate(ctx, m.From.ID, "got it")
		return true
	}
	return false
}

func TestPluginSeesPrivateMessagesFirst(t *testing.T) {
	e := newEnv(t, false)
	p := &privatePlugin{}
	if err := e.app.EnablePlugins(p); err != nil {
		t.Fatal(err)
	}
	e.handle(dm(10, "mine"))
	if len(e.tg.copies) != 0 || e.tg.lastSend() != "got it" || e.tg.sends[len(e.tg.sends)-1].ChatID != ann.ID {
		t.Fatal("plugin should have handled the message instead of the relay")
	}
	e.handle(dm(11, "not mine"))
	if len(e.tg.copies) != 1 {
		t.Fatal("other messages must still be relayed")
	}
}

func TestPluginCannotTakeCoreCommand(t *testing.T) {
	e := newEnv(t, false)
	p := &testPlugin{cmds: []plugin.Command{{Name: "ban"}}}
	if err := e.app.EnablePlugins(p); err == nil {
		t.Fatal("expected an error")
	}
}

type buttonPlugin struct {
	testPlugin
	pressed []*plugin.Callback
}

func (p *buttonPlugin) HandleCallback(_ context.Context, c *plugin.Callback) string {
	p.pressed = append(p.pressed, c)
	return "ok"
}

func TestPluginButtonsAndMirroredDMs(t *testing.T) {
	e := newEnv(t, false)
	p := &buttonPlugin{}
	if err := e.app.EnablePlugins(p); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	e.handle(dm(10, "hi")) // Ann's ticket in topic 101
	if id, err := p.h.SendPrivate(ctx, ann.ID, "pick one", plugin.Button{Text: "Yes", Data: "y"}); err != nil || id == 0 {
		t.Fatal(err)
	}
	dmSend, note := e.tg.sends[len(e.tg.sends)-1], e.tg.edits[len(e.tg.edits)-1]
	sentDM := 1000 + e.tg.nextID
	kb, ok := dmSend.ReplyMarkup.(*models.InlineKeyboardMarkup)
	if dmSend.ChatID != ann.ID || !ok || kb.InlineKeyboard[0][0].CallbackData != "test:y" {
		t.Fatalf("DM: %+v", dmSend)
	}
	if note.ChatID != support || !strings.HasPrefix(note.Text, "hi\n\n") || !strings.Contains(note.Text, "pick one") || !strings.Contains(note.Text, "[Yes]") {
		t.Fatalf("mirror in ticket: %+v", note)
	}

	e.handle(inTopic(101, 600, "// a note")) // from here the bot's answers get a message of their own
	first := dm(10, "hi")
	if _, err := p.h.ReplyPrivate(ctx, first, "about that"); err != nil {
		t.Fatal(err)
	}
	n := len(e.tg.sends)
	dmReply, noteReply := e.tg.sends[n-2], e.tg.sends[n-1]
	if dmReply.ReplyParameters == nil || dmReply.ReplyParameters.MessageID != 10 {
		t.Fatalf("DM reply: %+v", dmReply)
	}
	if noteReply.MessageThreadID != 101 || noteReply.ReplyParameters == nil || noteReply.ReplyParameters.MessageID == 0 {
		t.Fatalf("ticket copy should reply to the relayed message: %+v", noteReply)
	}

	if err := p.h.Edit(ctx, ann.ID, sentDM, "picked"); err != nil {
		t.Fatal(err)
	}
	if ed := e.tg.edits[len(e.tg.edits)-1]; ed.ChatID != support || !strings.Contains(ed.Text, "picked") ||
		!strings.HasPrefix(ed.Text, "hi\n\n") || strings.Contains(ed.Text, "[Yes]") {
		t.Fatalf("plugin edit not shown in ticket: %+v", ed)
	}

	e.app.Handle(ctx, nil, &models.Update{CallbackQuery: &models.CallbackQuery{ID: "q1", From: *ann, Data: "test:y",
		Message: models.MaybeInaccessibleMessage{Message: &models.Message{ID: 7, Chat: models.Chat{ID: ann.ID, Type: models.ChatTypePrivate}}}}})
	if len(p.pressed) != 1 || p.pressed[0].Data != "y" || !p.pressed[0].Private || p.pressed[0].MessageID != 7 {
		t.Fatalf("callback: %+v", p.pressed)
	}
	if len(e.tg.answers) != 1 || e.tg.answers[0].Text != "ok" {
		t.Fatalf("answer: %+v", e.tg.answers)
	}
	e.app.Handle(ctx, nil, &models.Update{CallbackQuery: &models.CallbackQuery{ID: "q2", From: *ann, Data: "other:y",
		Message: models.MaybeInaccessibleMessage{Message: &models.Message{ID: 7, Chat: models.Chat{ID: ann.ID}}}}})
	if len(p.pressed) != 1 || len(e.tg.answers) != 2 {
		t.Fatal("another plugin's button must not reach this one, but must still be answered")
	}
}
