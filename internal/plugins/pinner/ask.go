package pinner

import (
	"context"
	"fmt"
	"strings"

	"github.com/dllz/bww-admin-helper-bot/internal/plugin"
)

// ask asks in the chat how long the message on top should stay, if the stats don't tell whether it's a list of
// players. They can be behind, so it waits a bit. Without an answer the message has its usual turn. Only the team
// can use the buttons: HandleCallback checks that.
func (p *Plugin) ask(ctx context.Context, chat int64, pins []*Pin) {
	if len(pins) == 0 {
		return
	}
	q := pins[len(pins)-1]
	if !q.Unsure || !q.Up || p.h.Now().Sub(q.Since) < lateStats {
		return
	}
	q.Unsure = false // asked once
	if q.Asked != 0 {
		return
	}
	text := "📌 " + link(chat, q) + " was pinned, and I can't see if people are joining a game. " +
		"Admins, how long should it stay before the earlier pin is back?\nIf nobody picks, an hour at most."
	data := func(s string) string { return fmt.Sprintf("turn:%d:%d:%s", chat, q.Msg, s) }
	buttons := []plugin.Button{
		{Text: "🎮 Until joining ends", Data: data("join")},
		{Text: "10 min", Data: data("10m"), NewRow: true}, {Text: "30 min", Data: data("30m")}, {Text: "1 hour", Data: data("1h")},
		{Text: "3 hours", Data: data("3h"), NewRow: true}, {Text: "6 hours", Data: data("6h")}, {Text: "1 day", Data: data("1d")},
		{Text: "↩️ Put the earlier one back now", Data: data("now"), NewRow: true},
	}
	id, err := p.h.Send(ctx, chat, 0, text, buttons...)
	if err != nil {
		p.h.Log().Warn("ask how long", "chat", chat, "err", err)
		return
	}
	q.Asked = id
}

// answer is what the team picked for a message that someone else pinned. It returns what to say (HTML).
func (p *Plugin) answer(ctx context.Context, chat int64, msg int, choice string) string {
	const failed = "⚠️ That didn't work. Unpin it by hand, then the earlier pin is back."
	p.mu.Lock()
	defer p.mu.Unlock()
	pins, err := p.load(ctx, chat)
	if err != nil {
		p.h.Log().Error("load pins", "chat", chat, "err", err)
		return failed
	}
	q := find(pins, msg)
	if q == nil || q.ours() {
		return "That message isn't pinned any more."
	}
	text := ""
	switch choice {
	case "join":
		q.Turn, q.End = turnJoin, End{}
		text = "stays until joining ends, an hour at most."
	case "now":
		q.Turn, q.End = turnSet, End{At: p.h.Now()}
		text = "makes way for the earlier pin."
	default:
		d, ok := readLength(choice)
		if !ok {
			return failed
		}
		q.Turn, q.End = turnSet, End{At: p.h.Now().Add(d)}
		text = "stays " + p.endText(ctx, q.End) + ". Then the earlier pin is back."
	}
	text = "✅ " + link(chat, q) + " " + text
	q.Asked, q.Unsure = 0, false
	if p.save(ctx, chat, pins) != nil {
		return failed
	}
	return text
}

// link is a pin's label, as a link to the message where Telegram has those (HTML).
func link(chat int64, q *Pin) string {
	name := q.Label
	if name == "" {
		name = "a message"
	}
	if id, ok := strings.CutPrefix(fmt.Sprint(chat), "-100"); ok {
		return fmt.Sprintf(`<a href="https://t.me/c/%s/%d">%s</a>`, id, q.Msg, esc(name))
	}
	return esc(name)
}
