package events

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf16"

	"github.com/go-telegram/bot/models"

	"github.com/dllz/bww-admin-helper-bot/internal/plugin"
)

// Telegram's Premium (custom, often animated) emojis are ordinary ones in the text of a message, with
// the custom one attached to it. The text is kept as it is, and what was attached separately.

// premium is one custom emoji.
type premium struct {
	Emoji string `json:"e"` // the ordinary one in its place
	ID    string `json:"id"`
}

// premiumEmojis finds the custom emojis in a message, by the field whose line they are on. Lines without
// a label belong to the field that was asked for, or else to the title.
func premiumEmojis(m *models.Message, asked string) map[string][]premium {
	var out map[string][]premium
	text := utf16.Encode([]rune(m.Text))
	field, start := asked, 0
	if asked == "" || asked == review || asked == fEmojis {
		field = fTitle
	}
	for start < len(text) {
		end := start
		for end < len(text) && text[end] != '\n' {
			end++
		}
		line := string(utf16.Decode(text[start:end]))
		if start == 0 && strings.HasPrefix(line, "/") { // the command itself
			line = strings.TrimLeftFunc(line, func(r rune) bool { return !unicode.IsSpace(r) })
		}
		if asked != fText {
			if f, _, ok := label(line, startsWithSymbol(line)); ok {
				field = f
			}
		}
		if field == fWhen {
			field = fDate
		}
		for _, e := range m.Entities {
			if e.Type != models.MessageEntityTypeCustomEmoji || e.CustomEmojiID == "" || e.Offset < start || e.Length <= 0 || e.Offset+e.Length > end {
				continue
			}
			if out == nil {
				out = map[string][]premium{}
			}
			out[field] = append(out[field], premium{string(utf16.Decode(text[e.Offset : e.Offset+e.Length])), e.CustomEmojiID})
		}
		start = end + 1
	}
	return out
}

func (d *Details) addPremium(found map[string][]premium) {
	for f, list := range found {
		if d.Premium == nil {
			d.Premium = map[string][]premium{}
		}
		d.Premium[f] = list
	}
}

// rich is text of a field as HTML, with its custom emojis. One whose place is gone is left out.
func (d *Details) rich(field, text string) string {
	var b strings.Builder
	for _, e := range d.Premium[field] {
		before, after, ok := strings.Cut(text, e.Emoji)
		if !ok || e.Emoji == "" {
			continue
		}
		b.WriteString(esc(before) + `<tg-emoji emoji-id="` + esc(e.ID) + `">` + esc(e.Emoji) + "</tg-emoji>")
		text = after
	}
	return b.String() + esc(text)
}

// postLink is the link to a post in a channel.
func postLink(channel int64, msg int) string {
	return fmt.Sprintf("https://t.me/c/%s/%d", strings.TrimPrefix(strconv.FormatInt(channel, 10), "-100"), msg)
}

// offerPremium gives staff the announcement to paste over the channel post, which lost its custom emojis:
// Telegram lets few bots use those in a channel, but anyone with Premium can.
func (p *Plugin) offerPremium(ctx context.Context, s *Special) {
	link := plugin.Button{Text: "📢 Open the post", Style: plugin.Blue, URL: postLink(s.Channel, s.ChannelMsg)}
	head := "✨ The channel post of " + title(s) + " has ordinary emojis, because Telegram doesn't let me use Premium ones in a channel.\n\n"
	note, err := p.sendTopic(ctx, head+"Someone with <b>Telegram Premium</b> who can edit posts there can put them back:\n"+
		"1. Copy the whole next message.\n2. Open the post, choose <b>Edit</b>, and replace all of it with what you copied.\n\n"+
		"Do this last: when the special is changed, I update the post and they're gone again.", link)
	if err != nil {
		p.h.Log().Warn("offer premium emojis", "special", s.N, "err", err)
		return
	}
	_, lost, err := p.sendTopicRich(ctx, p.channelPost(s))
	if err != nil {
		p.h.Log().Warn("offer premium emojis", "special", s.N, "err", err)
	}
	if err != nil || lost {
		_ = p.h.Edit(ctx, 0, note, head+"I can't show them here either: that needs Telegram Premium on the account that owns me. "+
			"Someone with <b>Premium</b> who can edit posts there can still put them in by hand.", link)
	}
}
