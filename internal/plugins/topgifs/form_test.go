package topgifs

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/go-telegram/bot/models"

	"github.com/dllz/bww-admin-helper-bot/internal/extract"
	"github.com/dllz/bww-admin-helper-bot/internal/plugin"
)

const (
	longHash = "CgACAgUAAx0CUBqElQABAYp5ayi5iW7own4143OdKz4Sj7Sg1N0AAvkmAAJkckhVxB_hMbg5Cu09BA"
	shortID  = "AgAD-SYAAmRySFU"
)

type fakeReader struct {
	found map[string]string
	err   error
	calls []extract.Request
}

func (r *fakeReader) Read(_ context.Context, req extract.Request) (map[string]string, error) {
	r.calls = append(r.calls, req)
	return r.found, r.err
}

func invited(t *testing.T) (*Plugin, *fakeHost) {
	t.Helper()
	p, h := setup()
	p.cmdNow(context.Background(), &plugin.Call{Msg: &models.Message{}})
	return p, h
}

// The messages from a real ticket, in which the bot stayed silent until the last one.
func TestRealTicket(t *testing.T) {
	p, h := invited(t)
	ctx := context.Background()
	say := func(text, want string) {
		t.Helper()
		n := len(h.relayed)
		if !p.HandlePrivate(ctx, dm(3, text)) || len(h.relayed) != n+1 {
			t.Fatalf("%q: not handled, or not shown in the ticket", text)
		}
		if want != "" && !strings.Contains(last(h.replies2).text, want) {
			t.Fatalf("%q: %q", text, last(h.replies2).text)
		}
	}
	say("/addgif", "")
	if !strings.Contains(last(h.dms[3]), "purpose and the GIF hash") {
		t.Fatal("no explanation")
	}
	say("StartMighty", "Purpose: <b>StartMighty</b>")
	say("StartMighty\n("+longHash+"\nID: "+shortID+")", "Is this right?")
	if !strings.Contains(last(h.replies2).text, longHash) || strings.Contains(last(h.replies2).text, "AgAD") {
		t.Fatal(last(h.replies2).text)
	}
	posts := len(h.posts)
	press(p, 3, true, "gifok")
	if len(h.posts) != posts+1 || !strings.Contains(last(h.posts).text, "/addgif StartMighty "+longHash+" 3") {
		t.Fatalf("%+v", last(h.posts))
	}
	if press(p, 3, true, "gifok") == "" || len(h.posts) != posts+1 {
		t.Fatal("sent twice")
	}
}

func TestReadTyped(t *testing.T) {
	for _, c := range []struct {
		text, asked, purpose, hash string
		attempt                    bool
	}{
		{"/addgif StartMighty " + longHash, "", "StartMighty", longHash, true},
		{longHash + " StartMighty", "", "StartMighty", longHash, true},
		{"purpose: startmighty\nhash: " + longHash, "", "startmighty", longHash, true},
		{"(" + longHash + ")\nID: " + shortID, "", "", longHash, true},
		{"StartMighty", "", "StartMighty", "", true},
		{"/addgif StartMighty " + longHash + " 9244030768", "", "StartMighty", longHash, true},
		{"ID: " + shortID, "hash", "", "", true},
		{longHash + " " + strings.Replace(longHash, "CgAC", "CgAD", 1), "", "", "", true},
		{"wolveswin", "purpose", "wolveswin", "", true},
		{"hello", "", "", "", false},
		{"I like StartMighty a lot", "", "", "", false},
		{"how do I get it", "purpose", "", "", false},
		{"see https://t.me/abc/AbCdEf0123456789AbCdEf", "", "", "", false},
	} {
		got := readTyped(c.text, c.asked)
		if got.purpose != c.purpose || got.hash != c.hash || got.attempt() != c.attempt {
			t.Errorf("%q (asked %q): %+v", c.text, c.asked, got)
		}
	}
}

func TestOneByOneThenChange(t *testing.T) {
	p, h := invited(t)
	ctx := context.Background()
	p.HandlePrivate(ctx, dm(3, "hash: "+longHash))
	p.HandlePrivate(ctx, dm(3, "wolveswin"))
	if !strings.Contains(last(h.replies2).text, "wolveswin") {
		t.Fatal(last(h.replies2).text)
	}
	press(p, 3, true, "gifchange")
	p.HandlePrivate(ctx, dm(3, "StartGame "+longHash))
	if !strings.Contains(last(h.posts).text, "/addgif StartGame "+longHash) {
		t.Fatal(last(h.posts).text)
	}
}

func TestStuckPlayerCanAskTheTeam(t *testing.T) {
	p, h := invited(t)
	ctx := context.Background()
	p.HandlePrivate(ctx, dm(3, "StartGame"))
	for range 2 {
		if !p.HandlePrivate(ctx, dm(3, "where do I find that")) {
			t.Fatal("silent")
		}
	}
	if b := last(h.replies2).buttons; len(b) != 1 || b[0].Data != "gifhelp" {
		t.Fatalf("%+v", b)
	}
	press(p, 3, true, "gifhelp")
	if s := last(h.posts).text; !strings.Contains(s, "needs help") || !strings.Contains(s, "StartGame") {
		t.Fatal(s)
	}
	p.HandlePrivate(ctx, dm(3, "ok thanks"))
	if p.HandlePrivate(ctx, dm(3, "anyone there")) {
		t.Fatal("after that, chat is ordinary chat")
	}
	h.now = h.now.Add(2 * time.Hour)
	if !p.HandlePrivate(ctx, dm(3, longHash)) || !strings.Contains(last(h.replies2).text, "StartGame") {
		t.Fatal("the purpose should still be known")
	}
}

func TestReadsPerFormAreLimited(t *testing.T) {
	p, h := invited(t)
	r := &fakeReader{}
	p.reader = r
	p.HandlePrivate(context.Background(), dm(3, "StartMighty"))
	p.HandlePrivate(context.Background(), dm(3, longHash))
	for range 20 {
		p.HandlePrivate(context.Background(), dm(3, "just chatting with the team"))
	}
	if len(r.calls) != maxReads {
		t.Fatalf("%d reads, last answer %q", len(r.calls), last(h.replies2).text)
	}
}

func TestFreeText(t *testing.T) {
	p, h := invited(t)
	ctx := context.Background()
	r := &fakeReader{found: map[string]string{"purpose": "StartMighty", "hash": "CgAInvented0123456789abcdefgh"}}
	p.reader = r
	if p.HandlePrivate(ctx, dm(3, "hi, a question about my ban")) || len(r.calls) != 0 {
		t.Fatal("ordinary chat must not be sent anywhere")
	}
	p.HandlePrivate(ctx, dm(3, "put this one on start mighty pls "+longHash))
	if s := last(h.replies2).text; !strings.Contains(s, "StartMighty") || !strings.Contains(s, longHash) || strings.Contains(s, "Invented") {
		t.Fatal(s)
	}
	if strings.Contains(r.calls[0].Text, "AIZEN") {
		t.Fatal("name sent")
	}

	p, h = invited(t)
	p.reader = &fakeReader{err: errors.New("down")}
	p.HandlePrivate(ctx, dm(3, "here it is for start mighty "+longHash))
	if !strings.Contains(last(h.replies2).text, "send me the <b>purpose</b>") {
		t.Fatal("no fallback: " + last(h.replies2).text)
	}
}
