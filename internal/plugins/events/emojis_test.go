package events

import (
	"strings"
	"testing"
	"time"
)

const decorated = `🎄Christmas Special 🎄🎁✨

🎅 Date : 25th December 🦌🎅
🔵 Time : 10 PM IST 🎄
🎁 Mode : Mighty ✨
🌲 Language : Regular ☃️
⛄️ Disabled roles : Tanner 🎅
🏠 Where : @bworigin 🔔

❄️Side notes : Change your name to the Christmas themed characters from below list.`

func TestKeepsEmojis(t *testing.T) {
	x := setup(t)
	x.staff("setspecials", "channel @origin")
	n := x.approved(5, decorated, "Nicholas\nNoel\nJasper")
	start, _ := x.p.special(x.ctx, n).start()
	x.h.now = start.Add(-4 * 24 * time.Hour)
	x.p.Process(x.ctx)
	x.want(x.last(channel).text, "Christmas Special 🎄🎁✨", "🎅 Date : 25th December 2026 🦌🎅\n", "🔵 Time : 10pm IST 🎄\n", "🎁 Mode : Mighty ✨",
		"🌲 Language : Regular ☃️", "⛄️ Disabled roles : Tanner 🎅", "🏠 Where : @bworigin 🔔", "❄️ Side notes : Change", "🎭 Names : Nicholas")
}

func TestTakesOverEmojis(t *testing.T) {
	x := setup(t)
	x.staff("setspecials", "channel @origin")
	n := x.approved(5, christmas, "Nicholas\nNoel\nJasper")
	start, _ := x.p.special(x.ctx, n).start()
	x.h.now = start.Add(-4 * 24 * time.Hour)
	x.p.Process(x.ctx)
	x.want(x.last(channel).text, "📅 Date : 25th December 2026\n", "🎮 Mode : Mighty\n")

	before := *x.p.special(x.ctx, n)
	x.staff("editspecial", "1 emojis\n"+decorated)
	x.p.Process(x.ctx)
	post := ""
	for _, e := range x.h.edits {
		if e.chat == channel {
			post = e.text
		}
	}
	x.want(post, "🎅 Date : 25th December 2026 🦌🎅\n", "🎁 Mode : Mighty\n", "❄️ Side notes")
	if after := x.p.special(x.ctx, n); after.Notes != before.Notes || after.Title != before.Title || len(after.List) != 3 {
		t.Fatalf("changed more than the emojis: %+v", after.Details)
	}
	x.staff("editspecial", "1 emojis hello")
	x.want(x.h.replies[len(x.h.replies)-1], "found no emojis")
	x.staff("editspecial", "1 emojis none")
	if s := x.p.special(x.ctx, n); s.Icons != nil || !strings.Contains(s.post("", true), "📅 Date") {
		t.Fatal("not back to the standard ones")
	}
}

func TestOnlyEmojis(t *testing.T) {
	for in, want := range map[string]string{"- ": "", " 🎄 ": "🎄", "• 🎁: ": "🎁", "): ": "", "❄️": "❄️", "<b>": "", string(rune(variation)): ""} {
		if got := onlyEmojis(in); got != want {
			t.Errorf("%q: %q", in, got)
		}
	}
}
