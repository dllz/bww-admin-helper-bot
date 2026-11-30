package format

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/dllz/bww-admin-helper-bot/internal/bww"
)

var at = time.Date(2026, 11, 27, 15, 4, 0, 0, time.UTC)

func TestCardEscapesAndShowsID(t *testing.T) {
	c := Card(CardUser{ID: 42, Name: "<b>x</b>", Username: "ann"}, CardStats{}, "//", at)
	for _, want := range []string{"&lt;b&gt;x", "<code>42</code>", "@ann", "<code>//</code>"} {
		if !strings.Contains(c, want) {
			t.Errorf("card missing %q:\n%s", want, c)
		}
	}
	if strings.Contains(c, "Black Werewolf") {
		t.Error("stats section shown while stats are disabled")
	}
}

func TestCardStatsStates(t *testing.T) {
	u := CardUser{ID: 1, Name: "Ann"}
	down := Card(u, CardStats{Enabled: true, Err: errors.New("x")}, "//", at)
	if !strings.Contains(down, "unavailable") || !strings.Contains(down, "<code>1</code>") {
		t.Errorf("API-down card wrong:\n%s", down)
	}
	none := Card(u, CardStats{Enabled: true, Summary: &bww.Summary{}}, "//", at)
	if !strings.Contains(none, "No games") {
		t.Errorf("no-stats card wrong:\n%s", none)
	}
	full := Card(u, CardStats{Enabled: true, Summary: &bww.Summary{
		Stats:    &bww.PlayerStats{GamesPlayed: 1200, GamesWon: 600, PreviousActivity: &bww.Activity{Games: 14, Minutes: 135}},
		TopKnown: true, TopRank: 2, TopGames: 14,
	}}, "//", at)
	for _, want := range []string{"14 games</b> (2h 15m)", "#2", "1,200 games", "won 50%"} {
		if !strings.Contains(full, want) {
			t.Errorf("full card missing %q:\n%s", want, full)
		}
	}
	notTop := Card(u, CardStats{Enabled: true, Summary: &bww.Summary{Stats: &bww.PlayerStats{}, TopKnown: true}}, "//", at)
	if !strings.Contains(notTop, "Not in last week") || !strings.Contains(notTop, "won –") {
		t.Errorf("not-top card wrong:\n%s", notTop)
	}
}

func TestLists(t *testing.T) {
	g := &bww.Group{Name: "W<", TopPlayers: []bww.TopPlayer{{Player: bww.PlayerRef{Name: "a"}, Games: 1}, {Player: bww.PlayerRef{Name: "b"}, Games: 5}}}
	s := GroupStats(g, 1234567)
	if !strings.Contains(s, "W&lt;") || !strings.Contains(s, "1,234,567") || strings.Index(s, "b —") > strings.Index(s, "a —") {
		t.Errorf("group stats wrong:\n%s", s)
	}
	if !strings.Contains(LiveGame(&bww.LiveGame{Players: []bww.LivePlayer{{Name: "x", IsAlive: true}, {Name: "y"}}}), "1/2 alive") {
		t.Error("live game count wrong")
	}
	if LiveGame(nil) != "No game is running right now." {
		t.Error("nil live game")
	}
}

func TestLanguageName(t *testing.T) {
	for in, want := range map[string]string{
		"en":      "English (en)",
		"ru":      "Russian (ru)",
		"pt-br":   "Brazilian Portuguese (pt-br)",
		"":        "",
		"English": "English",
		"??":      "??",
	} {
		if got := LanguageName(in); got != want {
			t.Errorf("LanguageName(%q) = %q, want %q", in, got, want)
		}
	}
	c := Card(CardUser{ID: 42, Name: "Ann", Language: "en"}, CardStats{}, "//", at)
	if !strings.Contains(c, "🌐 English (en)\n") {
		t.Errorf("card has no language name:\n%s", c)
	}
}
