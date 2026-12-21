package events

import (
	"fmt"
	"html"
	"regexp"
	"sort"
	"strings"
	"time"
	"unicode/utf16"
)

const (
	maxMessage = 4096 // characters in a Telegram message
	separator  = "\n\n➖➖➖➖➖➖➖➖\n\n"
	maxListed  = 1200 // characters of a name list shown in a post
)

func esc(s string) string { return html.EscapeString(s) }

// readerTime shows a moment in the reader's own time zone. The text in it is for apps that can't.
func readerTime(t time.Time, format string) string {
	return fmt.Sprintf(`<tg-time unix="%d" format="%s">%s</tg-time>`, t.Unix(), format, t.UTC().Format("2 Jan 2006, 15:04")+" UTC")
}

// post is the special as players see it (HTML). booking is a line about booking names, or "".
func (d *Details) post(booking string, withList bool) string {
	var b strings.Builder
	line := func(field, label, value string) {
		if value == "" {
			return
		}
		if tail := d.Tails[field]; tail != "" {
			value += " " + tail
		}
		b.WriteString(d.rich(field, d.icon(field)+label+" : "+value) + "\n")
	}
	b.WriteString(d.rich(fTitle, d.icon(fTitle)+"Title: "+d.Title) + "\n")
	line(fDate, "Date", niceDate(d.Date))
	line(fTime, "Time", strings.TrimSpace(niceClock(d.Clock)+" "+d.Zone))
	if t, ok := d.start(); ok {
		b.WriteString("🌍 Your time : " + readerTime(t, "wDT") + "\n⏳ Starts : " + readerTime(t, "r") + "\n")
	}
	line(fMode, "Mode", d.Mode)
	line(fLanguage, "Language", d.Language)
	line(fDisabled, "Disabled roles", d.Disabled)
	line(fWhere, "Where", d.Where)
	if d.Notes != "" {
		b.WriteString("\n")
		line(fNotes, "Side notes", d.Notes)
	}
	if d.hasNames() {
		b.WriteString("\n")
	}
	line(fNames, "Names", d.Names)
	if withList {
		line(fNames, "Names", d.listed())
	}
	if d.hasNames() && booking != "" {
		b.WriteString(booking + "\n")
	}
	return strings.TrimSpace(b.String())
}

func (d *Details) listed() string {
	s := strings.Join(d.List, ", ")
	if r := []rune(s); len(r) > maxListed {
		cut := string(r[:maxListed])
		s = cut[:strings.LastIndex(cut, ",")] + " and more"
	}
	return s
}

// atBot is "@username" of this bot.
func (p *Plugin) atBot() string {
	if u := p.h.BotUsername(); u != "" {
		return "@" + esc(u)
	}
	return "the bot"
}

func (p *Plugin) link(payload string) string {
	return "https://t.me/" + p.h.BotUsername() + "?start=" + payload
}

// channelPost is the announcement in the channel.
func (p *Plugin) channelPost(s *Special) string {
	text := s.post("🎭 Book your name in "+p.atBot(), true)
	if s.Text != "" {
		text = s.rich(fText, s.Text) + "\n\n" + text
	}
	if s.State == stateCancelled {
		text = "❌ <b>CANCELLED</b>\n\n" + text
	}
	return text
}

// extraText is the /extra #special command with every special that is coming up, soonest first.
// left are the ones that didn't fit in one message.
func (p *Plugin) extraText(all []*Special) (text string, left []*Special) {
	if len(all) == 0 {
		return "", nil
	}
	booking := "🎭 Book your name in " + p.atBot() + " (opens 7 days before)"
	build := func(ss []*Special, lists bool) string {
		parts := make([]string, len(ss))
		for i, s := range ss {
			parts[i] = s.post(booking, lists)
		}
		return "/extra #special\n" + strings.Join(parts, separator)
	}
	for n := len(all); n > 0; n-- {
		for _, lists := range []bool{true, false} {
			if text = build(all[:n], lists); visible(text) <= maxMessage {
				return text, all[n:]
			}
		}
	}
	return "", all
}

var reTag = regexp.MustCompile(`<[^>]*>`)

// visible is the length Telegram counts: without tags, in UTF-16 units.
func visible(text string) int {
	return len(utf16.Encode([]rune(html.UnescapeString(reTag.ReplaceAllString(text, "")))))
}

func bySoonest(ss []*Special) {
	sort.Slice(ss, func(i, j int) bool {
		a, _ := ss[i].start()
		b, _ := ss[j].start()
		if a.Equal(b) {
			return ss[i].N < ss[j].N
		}
		return a.Before(b)
	})
}

func person(id int64, name string) string {
	if name == "" {
		name = fmt.Sprint(id)
	}
	return fmt.Sprintf(`<a href="tg://user?id=%d">%s</a>`, id, esc(name))
}

func short(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n-1]) + "…"
	}
	return s
}
