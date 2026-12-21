package app

import (
	"cmp"
	"context"
	"html"
	"slices"
	"strings"

	"github.com/go-telegram/bot/models"

	"github.com/dllz/bww-admin-helper-bot/internal/forms"
)

const maxSuggestions = 3

// suggest answers a mistyped command with the ones it looks like. It stays silent if there are none:
// the command may be for another bot.
func (a *App) suggest(ctx context.Context, m *models.Message, name, args string, known []string) {
	similar := similarCommands(known, name)
	if len(similar) == 0 {
		return
	}
	// As code, a tap copies it. A command that can be tapped would run at once, even /close.
	if len([]rune(args)) > 200 {
		args = ""
	}
	for i, s := range similar {
		similar[i] = "<code>/" + html.EscapeString(strings.TrimSpace(s+" "+args)) + "</code>"
	}
	last := len(similar) - 1
	text := similar[last]
	if last > 0 {
		text = strings.Join(similar[:last], ", ") + " or " + text
	}
	a.answer(ctx, m, "🤔 I don't know /"+html.EscapeString(name)+". Did you mean "+text+"?", true)
}

// similarCommands returns the commands that differ from name by a typo, the closest first.
func similarCommands(known []string, name string) []string {
	type hit struct {
		name string
		off  int
	}
	var hits []hit
	n := len([]rune(name))
	for _, k := range known {
		off := forms.Distance(name, k)
		if off > 1 && oneTypo(name, k) {
			off = 1 // two swapped letters
		}
		switch {
		case off == 0:
			return nil // it exists
		case n < 4 && !(n == len([]rune(k)) && sameLetters(name, k)): // /pin and /ping are both real
		case off == 1, off == 2 && n >= 7:
			hits = append(hits, hit{k, off})
		}
	}
	slices.SortStableFunc(hits, func(a, b hit) int { return cmp.Compare(a.off, b.off) })
	var out []string
	for _, h := range hits[:min(len(hits), maxSuggestions)] {
		out = append(out, h.name)
	}
	return out
}

func sameLetters(a, b string) bool {
	x, y := []rune(a), []rune(b)
	slices.Sort(x)
	slices.Sort(y)
	return slices.Equal(x, y)
}

func (a *App) staffCommandNames() []string {
	var out []string
	for _, c := range a.commandList() {
		out = append(out, c.Name)
	}
	return out
}

func (a *App) playerCommandNames() []string {
	out := []string{"start"}
	for _, c := range a.PublicBotCommands(true) {
		out = append(out, c.Command)
	}
	return out
}
