package app

import (
	"context"
	"strings"
	"testing"
	"unicode/utf16"

	"github.com/go-telegram/bot/models"

	"github.com/dllz/bww-admin-helper-bot/internal/plugins/checkgames"
	"github.com/dllz/bww-admin-helper-bot/internal/plugins/topgifs"
)

func searchEnv(t *testing.T) *env {
	t.Helper()
	e := newEnv(t, true)
	if err := e.app.EnablePlugins(checkgames.New(), topgifs.New(nil)); err != nil {
		t.Fatal(err)
	}
	e.app.SetInline(true)
	return e
}

func TestSearchFindsCommands(t *testing.T) {
	e := searchEnv(t)
	for query, want := range map[string]string{
		"stop check":            "stopcheckgames",
		"cancel":                "stopcheckgames",
		"cancle check":          "stopcheckgames", // swapped letters
		"how do i stop a check": "stopcheckgames",
		"last 7 days":           "lastgames",
		"transfer gif":          "transfergif",
		"gif for anyone":        "givegif",
		"unsend":                "delete",
		"block":                 "ban",
		"welcome":               "setgreeting",
		"/ping":                 "ping",
	} {
		got := searchCommands(e.app.commandList(), query)
		var names []string
		for _, c := range got {
			names = append(names, c.Name)
		}
		if len(names) == 0 || names[0] != want {
			t.Errorf("%q: got %v, want %s first", query, names, want)
		}
	}
	if got := searchCommands(e.app.commandList(), "xyzzy"); len(got) != 0 {
		t.Errorf("nonsense: %+v", got)
	}
}

func TestFindAndHelp(t *testing.T) {
	e := searchEnv(t)
	e.handle(inGeneral(600, "/find cancel"))
	last := e.tg.sends[len(e.tg.sends)-1]
	if !strings.Contains(last.Text, "/stopcheckgames [user id]") || last.ReplyMarkup == nil {
		t.Fatalf("find: %+v", last)
	}
	e.handle(inGeneral(601, "/help cancel"))
	if e.tg.lastSend() != last.Text {
		t.Fatalf("/help with words should search: %q", e.tg.lastSend())
	}
	e.handle(inGeneral(602, "/find <b>"))
	if !strings.Contains(e.tg.lastSend(), "&lt;b&gt;") {
		t.Fatalf("query not escaped: %q", e.tg.lastSend())
	}

	e.handle(inGeneral(603, "/help"))
	help := e.tg.lastSend()
	for _, c := range e.app.commandList() {
		if c.Section != "" && !strings.Contains(help, "/"+c.Name) {
			t.Errorf("/help lacks /%s", c.Name)
		}
	}
	if n := len(utf16.Encode([]rune(help))); n > 4096 {
		t.Errorf("/help is %d characters, over Telegram's limit", n)
	}
	for _, c := range e.app.StaffBotCommands() {
		if c.Description == "" || len(c.Description) > 256 {
			t.Errorf("menu description of /%s", c.Command)
		}
	}

	e.app.SetInline(false) // Telegram refuses the button when inline mode is off
	e.handle(inGeneral(604, "/find stop"))
	if m := e.tg.sends[len(e.tg.sends)-1].ReplyMarkup; m != nil {
		t.Fatalf("button without inline mode: %+v", m)
	}
}

func TestInlineSearch(t *testing.T) {
	e := searchEnv(t)
	ask := func(user int64, q string) []models.InlineQueryResult {
		e.app.Handle(context.Background(), nil, &models.Update{InlineQuery: &models.InlineQuery{ID: "1", From: &models.User{ID: user}, Query: q}})
		return e.tg.inline[len(e.tg.inline)-1].Results
	}
	text := func(r models.InlineQueryResult) string {
		return r.(*models.InlineQueryResultArticle).InputMessageContent.(*models.InputTextMessageContent).MessageText
	}
	e.tg.outsiders = map[int64]bool{66: true}
	if got := ask(66, "stop"); got == nil || len(got) != 0 {
		t.Fatalf("outsiders must not see staff commands: %+v", got)
	}
	e.tg.lookups = 0
	if got := ask(7, "cancel check"); len(got) == 0 || text(got[0]) != "/stopcheckgames@helperbot" {
		t.Fatalf("results: %+v", got)
	}
	if got := ask(7, ""); len(got) < 25 || len(got) > 50 {
		t.Fatalf("empty query should list everything: %d", len(got))
	}
	if e.tg.lookups != 1 {
		t.Fatalf("membership looked up %d times", e.tg.lookups)
	}

	// /ban only explains itself when picked, and that never reaches the ticket's user.
	card := text(ask(7, "ban")[0])
	if !strings.HasPrefix(card, "ℹ️ /ban") {
		t.Fatalf("card: %q", card)
	}
	e.handle(dm(10, "hi"))
	n := len(e.tg.copies)
	m := inTopic(101, 700, card)
	m.ViaBot = &models.User{Username: "HelperBot", IsBot: true}
	e.handle(m)
	if len(e.tg.copies) != n {
		t.Fatal("a search result was relayed to the user")
	}
	// A picked command runs like a typed one.
	m = inTopic(101, 701, "/stopcheckgames@helperbot")
	m.ViaBot = &models.User{Username: "helperbot", IsBot: true}
	e.handle(m)
	if !strings.Contains(e.tg.lastSend(), "No games check is running") || len(e.tg.copies) != n {
		t.Fatalf("picked command: %q", e.tg.lastSend())
	}
}

func TestAdminChatMenu(t *testing.T) {
	e := newEnv(t, true)
	have := map[string]bool{}
	for _, c := range e.app.AdminChatBotCommands() {
		have[c.Command] = true
	}
	for name, want := range map[string]bool{"help": true, "ban": true, "process": true, "setgroup": true, "live": true,
		"close": false, "info": false, "link": false, "delete": false, "scan": false, "cleanupnotes": false, "setadminchat": false} {
		if have[name] != want {
			t.Errorf("/%s listed: %v", name, have[name])
		}
	}
	if len(e.app.StaffBotCommands()) != len(coreList)+len(statsList) {
		t.Error("the support group lists everything")
	}
}
