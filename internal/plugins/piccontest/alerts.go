package piccontest

import (
	"context"
	"html"
	"strings"

	"github.com/dllz/bww-admin-helper-bot/internal/aicheck"
	"github.com/dllz/bww-admin-helper-bot/internal/plugin"
)

const keyAlerts = "alerts"

// alerts is who hears in private that the free AI checks are used up.
type alerts struct {
	User int64
	Name string
	Told map[string]string // period -> the day or month they were last told about
}

func (p *Plugin) alerts(ctx context.Context) alerts {
	p.mu.Lock()
	defer p.mu.Unlock()
	var a alerts
	p.load(ctx, keyAlerts, &a)
	return a
}

func (p *Plugin) saveAlerts(ctx context.Context, a alerts) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.save(ctx, keyAlerts, a)
}

// cmdAlerts handles /checkalerts [off].
func (p *Plugin) cmdAlerts(ctx context.Context, c *plugin.Call) {
	now := p.alerts(ctx)
	switch arg := strings.ToLower(strings.TrimSpace(c.Args)); {
	case arg == "off":
		if p.saveAlerts(ctx, alerts{}) != nil {
			p.h.Reply(ctx, c.Msg, "⚠️ Could not save the setting.")
			return
		}
		p.h.Reply(ctx, c.Msg, "🔕 Nobody gets a message any more when the free AI checks run out.")
	case arg != "":
		p.h.Reply(ctx, c.Msg, "Usage: /checkalerts to get a private message when the free AI checks run out, or /checkalerts off.")
	case c.Msg.From == nil || c.Msg.SenderChat != nil:
		p.h.Reply(ctx, c.Msg, "I can't tell who you are while you're anonymous. Turn that off for a moment and try again.")
	default:
		if _, err := p.h.Send(ctx, c.Msg.From.ID, 0, "🔔 I'll message you here when the free AI checks of the picture contest run out."); err != nil {
			p.h.Log().Info("test alert", "err", err)
			p.h.Reply(ctx, c.Msg, "⚠️ I can't message you. Open a private chat with me, press <b>Start</b>, and try again.")
			return
		}
		if p.saveAlerts(ctx, alerts{User: c.Msg.From.ID, Name: truncate(strings.TrimSpace(c.Msg.From.FirstName+" "+c.Msg.From.LastName), 64)}) != nil {
			p.h.Reply(ctx, c.Msg, "⚠️ Could not save the setting.")
			return
		}
		text := "🔔 I'll message you in private when the free AI checks run out."
		if now.User != 0 && now.User != c.Msg.From.ID {
			text += " Until now that was " + html.EscapeString(now.Name) + "."
		}
		p.h.Reply(ctx, c.Msg, text)
	}
}

// alertSpent tells whoever asked for it that free checks are used up, once per day or month.
func (p *Plugin) alertSpent(ctx context.Context, checks []aicheck.Result) {
	for _, r := range checks {
		if r.Spent == "" {
			continue
		}
		a := p.alerts(ctx)
		period := p.h.Now().UTC().Format("2006-01-02")
		if r.Spent == aicheck.SpentMonth {
			period = period[:len("2006-01")]
		}
		key, when := r.Checker+" "+r.Spent, "today"
		if r.Spent == aicheck.SpentMonth {
			when = "this month"
		}
		if a.User == 0 || a.Told[key] == period {
			continue
		}
		text := "🪫 <b>" + html.EscapeString(r.Checker) + "'s free checks for " + when + " are used up.</b>\n\n" +
			"The contest goes on. New pictures get the other AI checks, but not this one.\n\n<b>You can:</b>\n"
		if r.Spent == aicheck.SpentDay {
			text += "• <b>Wait.</b> It works again tomorrow. Then press <b>🔄 Check for AI again</b> under the pictures that missed it."
		} else {
			text += "• <b>Wait</b> until the free checks are renewed, and look at doubtful pictures yourselves until then."
		}
		text += "\n• <b>Pay</b> for a bigger plan on their website. Look at what they charge when you go over that plan too.\n\nI never pay for or change anything myself."
		var buttons []plugin.Button
		if r.Checker == "Sightengine" {
			buttons = append(buttons, plugin.Button{Text: "💳 See the plans", Style: plugin.Blue, URL: "https://sightengine.com/pricing"})
		}
		if _, err := p.h.Send(ctx, a.User, 0, text, buttons...); err != nil {
			p.h.Log().Warn("alert about used up checks", "err", err)
			continue // tried again with the next picture
		}
		if a.Told == nil {
			a.Told = map[string]string{}
		}
		a.Told[key] = period
		_ = p.saveAlerts(ctx, a)
	}
}
