package app

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/go-telegram/bot/models"

	"github.com/dllz/bww-admin-helper-bot/internal/plugin"
	"github.com/dllz/bww-admin-helper-bot/internal/plugins/events"
)

type publicPlugin struct {
	testPlugin
	private, group []string
}

func (p *publicPlugin) HandlePrivate(_ context.Context, m *models.Message) bool {
	p.private = append(p.private, m.Text)
	return strings.HasSuffix(m.Text, "mine")
}

func (p *publicPlugin) HandleGroup(_ context.Context, m *models.Message) bool {
	p.group = append(p.group, m.Text)
	return true
}

func (p *publicPlugin) PublicCommands() []plugin.PublicCommand {
	return []plugin.PublicCommand{
		{Name: "list", Description: "A list", InGroups: func(ctx context.Context, c *plugin.Call) { p.h.Reply(ctx, c.Msg, "the list "+c.Args) }},
		{Name: "ask", Description: "Ask"},
	}
}

func names(cs []models.BotCommand) string {
	var out []string
	for _, c := range cs {
		out = append(out, c.Command)
	}
	return strings.Join(out, " ")
}

func TestPublicPluginCommands(t *testing.T) {
	e := newEnv(t, false)
	p := &publicPlugin{}
	if err := e.app.EnablePlugins(p); err != nil {
		t.Fatal(err)
	}
	if got := names(e.app.PublicBotCommands(false)); got != "list" {
		t.Fatalf("group menu: %q", got)
	}
	if got := names(e.app.PublicBotCommands(true)); got != "list ask" {
		t.Fatalf("private menu: %q", got)
	}
	m := dm(1, "/list@helperbot all")
	m.Chat = models.Chat{ID: -100555, Type: models.ChatTypeSupergroup}
	e.handle(m)
	if e.tg.lastSend() != "the list all" {
		t.Fatalf("in a group: %q", e.tg.lastSend())
	}
}

func TestSpecialsIsInEveryPlayersMenu(t *testing.T) {
	e := newEnv(t, true)
	if err := e.app.EnablePlugins(events.New(nil)); err != nil {
		t.Fatal(err)
	}
	for _, private := range []bool{true, false} {
		if got := names(e.app.PublicBotCommands(private)); !strings.HasPrefix(got, "specials") || !strings.Contains(got, "stats") {
			t.Errorf("private %v: %q", private, got)
		}
	}
	if got := names(e.app.StaffBotCommands()); !strings.Contains(got, "newspecial specials") {
		t.Errorf("staff: %q", got)
	}
}

func TestStartLinks(t *testing.T) {
	e := newEnv(t, true)
	p := &publicPlugin{}
	if err := e.app.EnablePlugins(p); err != nil {
		t.Fatal(err)
	}
	e.handle(dm(1, "/start"))
	if len(p.private) != 0 || e.tg.lastSend() != DefaultGreeting {
		t.Fatal("a plain /start is the greeting")
	}
	e.handle(dm(2, "/start mine"))
	if len(p.private) != 1 || len(e.tg.sends) != 1 {
		t.Fatal("a link is for the plugin")
	}
	e.handle(dm(3, "/start unknown"))
	if len(e.tg.sends) != 2 || e.tg.lastSend() != DefaultGreeting || len(e.tg.topics) != 0 {
		t.Fatal("an unknown link gets the greeting, not a ticket")
	}

	e, p = newEnv(t, true), &publicPlugin{}
	if err := e.app.EnablePlugins(p); err != nil {
		t.Fatal(err)
	}
	e.stats.noGames = true
	e.handle(dm(4, "/start mine"))
	if len(p.private) != 0 {
		t.Fatal("not held for the captcha")
	}
	c := question(t, e)
	pressCaptcha(e, c.MsgID, c.Answer)
	if len(p.private) != 1 || p.private[0] != "/start mine" {
		t.Fatalf("link lost in the captcha: %v", p.private)
	}
}

func TestPluginSeesStaffMessagesOutsideTickets(t *testing.T) {
	e := newEnv(t, false)
	p := &publicPlugin{}
	if err := e.app.EnablePlugins(p); err != nil {
		t.Fatal(err)
	}
	e.handle(dm(10, "q")) // Ann's ticket in topic 101
	e.handle(inTopic(101, 600, "for ann"))
	e.handle(inGeneral(601, "// a note"))
	e.handle(inGeneral(602, "/unknown"))
	if len(p.group) != 0 {
		t.Fatalf("not for plugins: %v", p.group)
	}
	e.handle(inGeneral(603, "an answer"))
	if len(p.group) != 1 {
		t.Fatal("plugin didn't see it")
	}
}

func TestSendAndOldServer(t *testing.T) {
	e := newEnv(t, false)
	p := &testPlugin{}
	if err := e.app.EnablePlugins(p); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	const text = `at <tg-time unix="1" format="r">noon</tg-time> <b>x</b>`
	if _, err := p.h.Send(ctx, 0, 0, text, plugin.Button{Text: "Open", URL: "https://t.me/x"}); err != nil {
		t.Fatal(err)
	}
	s := e.tg.sends[0]
	b := s.ReplyMarkup.(*models.InlineKeyboardMarkup).InlineKeyboard[0][0]
	if s.ChatID != support || s.Text != text || b.URL != "https://t.me/x" || b.CallbackData != "" {
		t.Fatalf("%+v %+v", s, b)
	}
	e.tg.oldServer = true
	if _, err := p.h.Send(ctx, -100555, 0, text); err != nil || e.tg.lastSend() != "at noon <b>x</b>" {
		t.Fatalf("%v %q", err, e.tg.lastSend())
	}
	e.tg.oldServer, e.tg.forum = false, map[int]string{}
	if _, err := p.h.Send(ctx, 0, 9, text); !errors.Is(err, plugin.ErrTopicGone) {
		t.Fatal(err)
	}
}

func TestChannel(t *testing.T) {
	e := newEnv(t, false)
	p := &testPlugin{}
	if err := e.app.EnablePlugins(p); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if _, _, err := p.h.Channel(ctx, "@nope"); err == nil {
		t.Fatal("unknown channel")
	}
	e.tg.chat = &models.ChatFullInfo{ID: -5, Type: models.ChatTypeSupergroup}
	if _, _, err := p.h.Channel(ctx, "@group"); err == nil {
		t.Fatal("a group isn't a channel")
	}
	e.tg.chat = &models.ChatFullInfo{ID: -6, Type: models.ChatTypeChannel, Title: "News"}
	if _, _, err := p.h.Channel(ctx, "@news"); err == nil {
		t.Fatal("no right to post")
	}
	e.tg.canPost = true
	if id, title, err := p.h.Channel(ctx, "@news"); err != nil || id != -6 || title != "News" {
		t.Fatal(id, title, err)
	}
}

func TestButtonColours(t *testing.T) {
	h := &pluginHost{name: "p"}
	m := h.markup([]plugin.Button{{Text: "a", Data: "x", Style: plugin.Green}, {Text: "b", URL: "https://t.me/x", Style: plugin.Blue}, {Text: "c", Data: "y"}}).(*models.InlineKeyboardMarkup)
	row := m.InlineKeyboard[0]
	if row[0].Style != "success" || row[1].Style != "primary" || row[2].Style != "" {
		t.Fatalf("%+v", row)
	}
}
