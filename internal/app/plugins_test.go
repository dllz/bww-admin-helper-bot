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
	e.tg.nonAdmins = map[int64]bool{staffer.ID: true}
	e.handle(inGeneral(602, "/secret"))
	if len(p.calls) != 1 || !strings.Contains(e.tg.lastSend(), "Only admins") {
		t.Fatal("admin-only plugin command ran for a non-admin")
	}
	if len(e.app.PluginBotCommands()) != 2 {
		t.Fatal("plugin commands not listed")
	}
}

type privatePlugin struct{ testPlugin }

func (p *privatePlugin) HandlePrivate(ctx context.Context, m *models.Message) bool {
	if m.Text == "mine" {
		_ = p.h.SendPrivate(ctx, m.From.ID, "got it")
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
