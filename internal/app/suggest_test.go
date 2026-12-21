package app

import (
	"slices"
	"strings"
	"testing"

	"github.com/dllz/bww-admin-helper-bot/internal/plugins/events"
)

func TestSimilarCommands(t *testing.T) {
	known := []string{"ban", "unban", "ping", "close", "stats", "specials", "newspecial", "startcontest", "stopcontest"}
	for typed, want := range map[string][]string{
		"clsoe":        {"close"},
		"bna":          {"ban"},
		"special":      {"specials"},
		"startcontets": {"startcontest"},
		"startcontst":  {"startcontest"},
		"newspecal":    {"newspecial"},
		"pin":          nil, // another bot's
		"kick":         nil,
		"extra":        nil,
		"addgif":       nil,
		"close":        nil,
	} {
		if got := similarCommands(known, typed); !slices.Equal(got, want) {
			t.Errorf("/%s: %v, want %v", typed, got, want)
		}
	}
}

func TestDidYouMean(t *testing.T) {
	e := newEnv(t, true)
	if err := e.app.EnablePlugins(events.New(nil)); err != nil {
		t.Fatal(err)
	}
	e.handle(inGeneral(1, "/editspecail 3 title A<b"))
	if s := e.tg.lastSend(); !strings.Contains(s, "Did you mean <code>/editspecial 3 title A&lt;b</code>?") {
		t.Fatal(s)
	}
	n := len(e.tg.sends)
	e.handle(inGeneral(2, "/kick @someone"))
	e.handle(inGeneral(3, "/clsoe@otherbot"))
	if len(e.tg.sends) != n {
		t.Fatalf("answered another bot's command: %s", e.tg.lastSend())
	}
	// A player's typo still reaches the team, and only player commands are suggested.
	e.handle(dm(10, "/specail"))
	if len(e.tg.copies) != 1 {
		t.Fatal("not in the ticket")
	}
	found := false
	for _, s := range e.tg.sends {
		found = found || s.ChatID == ann.ID && strings.Contains(s.Text, "<code>/special</code>")
	}
	if !found {
		t.Fatal("no suggestion for the player")
	}
	n = len(e.tg.sends)
	e.handle(dm(11, "/clsoe"))
	for _, s := range e.tg.sends[n:] {
		if strings.Contains(s.Text, "Did you mean") {
			t.Fatal("staff command suggested to a player")
		}
	}
}
