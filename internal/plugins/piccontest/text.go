package piccontest

import (
	"cmp"
	"context"
	"fmt"
	"html"
	"slices"
	"strconv"
	"strings"

	"github.com/go-telegram/bot/models"

	"github.com/dllz/bww-admin-helper-bot/internal/aicheck"
	"github.com/dllz/bww-admin-helper-bot/internal/plugin"
)

const maxResults = 20

func truncate(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n-1]) + "…"
	}
	return s
}

func displayName(u *models.User) string {
	name := strings.TrimSpace(u.FirstName + " " + u.LastName)
	if name == "" {
		name = strconv.FormatInt(u.ID, 10)
	}
	return html.EscapeString(truncate(name, 64))
}

// caption is the text under an entry in the review topic. Telegram allows 1024 characters.
func caption(c *Contest, e *Entry) string {
	var b strings.Builder
	fmt.Fprintf(&b, "📸 <b>#%d</b> · %s\n<a href=\"tg://user?id=%d\">%s</a> · <code>%d</code>",
		e.No, html.EscapeString(c.Title), e.From.ID, displayName(&e.From), e.From.ID)
	if e.Caption != "" {
		b.WriteString("\n💬 " + html.EscapeString(e.Caption))
	}
	if e.State == stateWithdrawn {
		b.WriteString("\n\n↩️ <b>Withdrawn by the player</b>")
		return b.String()
	}
	if e.State == stateOut {
		b.WriteString("\n\n🚫 <b>Eliminated</b> by " + html.EscapeString(e.OutBy))
		return b.String()
	}
	b.WriteString("\n\n" + verdict(e.Checks))
	for _, r := range e.Checks {
		detail := r.Detail
		if r.Err != "" {
			detail = "⚠️ not checked: " + r.Err
		}
		b.WriteString("\n• " + r.Checker + ": " + html.EscapeString(truncate(detail, 100)))
	}
	if !e.Pic.AsFile {
		b.WriteString("\n<i>Sent as a photo: Telegram removes AI labels from those.</i>")
	}
	b.WriteString("\n\n" + score(e))
	return b.String()
}

// verdict sums up the AI checks. It never says a picture is not AI, because no check can tell.
func verdict(checks []aicheck.Result) string {
	switch {
	case aicheck.Highest(checks) == aicheck.Likely:
		return "🚩 <b>Likely AI</b>"
	case aicheck.Highest(checks) == aicheck.Possible:
		return "🟡 <b>Possibly AI</b>"
	case aicheck.Failed(checks):
		return "⚠️ <b>Not fully checked for AI</b>"
	}
	return "🤖 <b>No signs of AI found</b>"
}

func average(e *Entry) float64 {
	if len(e.Votes) == 0 {
		return 0
	}
	sum := 0
	for _, v := range e.Votes {
		sum += v
	}
	return float64(sum) / float64(len(e.Votes))
}

func score(e *Entry) string {
	switch n := len(e.Votes); n {
	case 0:
		return "Not rated yet"
	case 1:
		return fmt.Sprintf("⭐ <b>%.1f</b> (1 rating)", average(e))
	default:
		return fmt.Sprintf("⭐ <b>%.1f</b> (%d ratings)", average(e), n)
	}
}

// buttons are the rating buttons, and one to repeat the AI check if part of it failed.
func buttons(e *Entry) []plugin.Button {
	switch e.State {
	case stateWithdrawn:
		return nil
	case stateOut:
		return []plugin.Button{{Text: "↩️ Put back", Style: plugin.Green, Data: e.data("return")}}
	}
	var bs []plugin.Button
	for i := 1; i <= 5; i++ {
		bs = append(bs, plugin.Button{Text: fmt.Sprintf("%d ⭐", i), Data: e.data("rate") + ":" + strconv.Itoa(i)})
	}
	if aicheck.Failed(e.Checks) {
		bs = append(bs, plugin.Button{Text: "🔄 Check for AI again", Style: plugin.Blue, Data: e.data("recheck"), NewRow: true})
	}
	return append(bs, plugin.Button{Text: "🚫 Eliminate", Style: plugin.Red, Data: e.data("out"), NewRow: true})
}

func byNumber(es []*Entry) []*Entry {
	slices.SortFunc(es, func(a, b *Entry) int { return a.N - b.N })
	return es
}

// results is the ranking: best average first, then most ratings, then first entered.
func (p *Plugin) results(ctx context.Context, c *Contest) string {
	var in []*Entry
	waiting := 0
	for _, e := range p.entries(ctx, c.ID) {
		switch e.State {
		case stateIn:
			in = append(in, e)
		case stateChecking:
			waiting++
		}
	}
	slices.SortFunc(in, func(a, b *Entry) int {
		return cmp.Or(cmp.Compare(average(b), average(a)), len(b.Votes)-len(a.Votes), a.No-b.No)
	})
	var b strings.Builder
	noun := "pictures"
	if len(in) == 1 {
		noun = "picture"
	}
	fmt.Fprintf(&b, "🏆 <b>%s</b>: %d %s", html.EscapeString(c.Title), len(in), noun)
	if waiting > 0 {
		fmt.Fprintf(&b, ", %d more being checked", waiting)
	}
	for i, e := range in {
		if i == maxResults {
			fmt.Fprintf(&b, "\n… and %d more", len(in)-maxResults)
			break
		}
		fmt.Fprintf(&b, "\n%d. %s %s: %s", i+1, postLink(c, e), displayName(&e.From), score(e))
		switch aicheck.Highest(e.Checks) {
		case aicheck.Likely:
			b.WriteString(" 🚩 likely AI")
		case aicheck.Possible:
			b.WriteString(" 🟡 possibly AI")
		}
	}
	return b.String() + p.outNote(ctx, c)
}

func postLink(c *Contest, e *Entry) string {
	group := strings.TrimPrefix(strconv.FormatInt(c.ChatID, 10), "-100")
	return fmt.Sprintf("<a href=\"https://t.me/c/%s/%d\">#%d</a>", group, e.PostID, e.No)
}
