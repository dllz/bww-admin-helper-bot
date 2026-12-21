package events

import (
	"strings"
	"testing"
	"time"
	"unicode/utf16"

	"github.com/go-telegram/bot/models"
)

// withPremium attaches a custom emoji to every emoji in marks, numbered from 1 in the order of the text.
func withPremium(text string, marks ...string) []models.MessageEntity {
	var out []models.MessageEntity
	at := 0
	for i, e := range marks {
		j := strings.Index(text[at:], e)
		if j < 0 {
			panic("no " + e)
		}
		at += j
		out = append(out, models.MessageEntity{Type: models.MessageEntityTypeCustomEmoji, CustomEmojiID: string(rune('1' + i)),
			Offset: len(utf16.Encode([]rune(text[:at]))), Length: len(utf16.Encode([]rune(e)))})
		at += len(e)
	}
	return out
}

func tag(id, e string) string { return `<tg-emoji emoji-id="` + id + `">` + e + "</tg-emoji>" }

func (x *test) dmWith(user int64, text string, marks ...string) {
	x.p.HandlePrivate(x.ctx, &models.Message{ID: 1, From: &models.User{ID: user, FirstName: "R"}, Chat: models.Chat{ID: user, Type: models.ChatTypePrivate},
		Text: text, Entities: withPremium(text, marks...)})
}

func premiumSpecial(t *testing.T, noPremium bool) *test {
	x := setup(t)
	x.h.noPremium = noPremium
	x.h.now = time.Date(2026, 12, 21, 10, 0, 0, 0, time.UTC)
	x.dmWith(5, decorated, "🎁", "🦌", "🔵", "⛄️", "❄️") // the 1st is in the title
	x.press(5, true, x.button(5, "Yes"))
	x.dm(5, "Nicholas\nNoel\nJasper")
	x.want(x.last(5).text, "This is what I have", tag("2", "🦌"))
	x.press(5, true, x.button(5, "Send"))
	x.p.Process(x.ctx)
	x.press(99, false, "ok:1")
	x.p.Process(x.ctx)
	return x
}

func TestPremiumEmojis(t *testing.T) {
	x := premiumSpecial(t, false)
	want := []string{"Christmas Special 🎄" + tag("1", "🎁") + "✨", "🎅 Date : 25th December 2026 " + tag("2", "🦌") + "🎅", tag("3", "🔵") + " Time", tag("4", "⛄️") + " Disabled",
		tag("5", "❄️") + " Side notes"}
	x.want(x.last(channel).text, want...)
	var note, copyThis string
	for i, s := range x.h.sends {
		if strings.Contains(s.text, "Open the post, choose") {
			note, copyThis = s.buttons[0].URL, x.h.sends[i+1].text
		}
	}
	if !strings.HasPrefix(note, "https://t.me/c/") || copyThis != x.last(channel).text {
		t.Fatalf("staff didn't get the post to paste: %q\n%s", note, copyThis)
	}
	sent := len(x.h.sends)
	x.p.Process(x.ctx)
	if len(x.h.sends) != sent {
		t.Fatal("offered again without a change")
	}
}

func TestPremiumEmojisWithoutPremium(t *testing.T) {
	x := premiumSpecial(t, true)
	if s := x.h.edits[len(x.h.edits)-1].text; !strings.Contains(s, "on the account that owns me") {
		t.Fatal(s)
	}
}

func TestPremiumEmojisLater(t *testing.T) {
	x := setup(t)
	n := x.approved(5, christmas, "Nicholas\nNoel\nJasper")
	x.h.now = time.Date(2026, 12, 21, 10, 0, 0, 0, time.UTC)
	x.p.Process(x.ctx)
	text := "/editspecial 1 emojis\n" + decorated
	m := groupMsg(99, 0, text)
	m.Entities = withPremium(text, "🎁", "🦌")
	if s, err := x.p.change(x.ctx, n, fEmojis, decorated, premiumEmojis(m, fEmojis)); err != nil || len(s.Premium[fTitle]) != 1 || len(s.Premium[fDate]) != 1 {
		t.Fatalf("%+v %v", s, err)
	}
	x.p.Process(x.ctx)
	found := false
	for _, e := range x.h.edits {
		found = found || e.chat == channel && strings.Contains(e.text, tag("2", "🦌"))
	}
	if !found {
		t.Fatal("the channel post wasn't updated")
	}
	x.p.h.(*fakeHost).sends = nil
	if s, _ := x.p.change(x.ctx, n, fTitle, "Plain <title>", nil); !strings.Contains(s.post("", true), "Title: Plain &lt;title&gt;\n") {
		t.Fatal(s.post("", true))
	}
}
