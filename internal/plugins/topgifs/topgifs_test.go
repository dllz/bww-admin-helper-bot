package topgifs

import (
	"context"
	"io"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/go-telegram/bot/models"

	"github.com/dllz/bww-admin-helper-bot/internal/bww"
	"github.com/dllz/bww-admin-helper-bot/internal/plugin"
)

type memKV struct {
	mu sync.Mutex
	m  map[string]string
}

func (k *memKV) Get(_ context.Context, key string) (string, bool, error) {
	k.mu.Lock()
	defer k.mu.Unlock()
	v, ok := k.m[key]
	return v, ok, nil
}
func (k *memKV) Set(_ context.Context, key, v string) error {
	k.mu.Lock()
	defer k.mu.Unlock()
	k.m[key] = v
	return nil
}
func (k *memKV) Delete(_ context.Context, key string) error {
	k.mu.Lock()
	defer k.mu.Unlock()
	delete(k.m, key)
	return nil
}
func (k *memKV) List(_ context.Context, prefix string) (map[string]string, error) {
	k.mu.Lock()
	defer k.mu.Unlock()
	out := map[string]string{}
	for key, v := range k.m {
		if strings.HasPrefix(key, prefix) {
			out[key] = v
		}
	}
	return out, nil
}

type fakeStats struct{ group *bww.Group }

func (s *fakeStats) PlayerStats(context.Context, int64) (*bww.PlayerStats, error) { return nil, nil }
func (s *fakeStats) Player(context.Context, int64) (*bww.Player, error)           { return nil, nil }
func (s *fakeStats) Group(context.Context, int64) (*bww.Group, error)             { return s.group, nil }

type post struct {
	thread int
	text   string
}

type fakeHost struct {
	kv      *memKV
	stats   *fakeStats
	now     time.Time
	replies []string
	posts   []post
	dms     map[int64][]string
	unreach map[int64]bool
}

func (h *fakeHost) Reply(_ context.Context, _ *models.Message, text string) {
	h.replies = append(h.replies, text)
}
func (h *fakeHost) Post(_ context.Context, thread int, text string) error {
	h.posts = append(h.posts, post{thread, text})
	return nil
}
func (h *fakeHost) SendPrivate(_ context.Context, id int64, text string) error {
	if h.unreach[id] {
		return plugin.ErrCannotMessage
	}
	h.dms[id] = append(h.dms[id], text)
	return nil
}
func (h *fakeHost) WerewolfGroup() int64                                        { return -1001 }
func (h *fakeHost) TicketByThread(context.Context, int) (*plugin.Ticket, error) { return nil, nil }
func (h *fakeHost) TicketByUser(context.Context, int64) (*plugin.Ticket, error) { return nil, nil }
func (h *fakeHost) Stats() plugin.Stats                                         { return h.stats }
func (h *fakeHost) Data() plugin.KV                                             { return h.kv }
func (h *fakeHost) Log() *slog.Logger                                           { return slog.New(slog.NewTextHandler(io.Discard, nil)) }
func (h *fakeHost) Now() time.Time                                              { return h.now }

func top(id int64, n string, games int) bww.TopPlayer {
	return bww.TopPlayer{Player: bww.PlayerRef{TelegramID: id, Name: n}, Games: games}
}

func setup() (*Plugin, *fakeHost) {
	h := &fakeHost{
		kv: &memKV{m: map[string]string{}},
		stats: &fakeStats{group: &bww.Group{Name: "The Origin", TopPlayers: []bww.TopPlayer{
			top(1, "Melat", 83), top(2, "maybe", 112), top(3, "AIZEN", 162), top(4, "Zephyr", 119)}}},
		now:     time.Date(2026, 11, 27, 16, 0, 0, 0, time.UTC), // a Friday
		dms:     map[int64][]string{},
		unreach: map[int64]bool{},
	}
	p := New().(*Plugin)
	p.Init(h)
	return p, h
}

func dm(id int64, text string) *models.Message {
	return &models.Message{From: &models.User{ID: id}, Chat: models.Chat{ID: id, Type: models.ChatTypePrivate}, Text: text}
}

func last(s []string) string { return s[len(s)-1] }

func TestRoundStart(t *testing.T) {
	fri := time.Date(2026, 11, 27, 16, 0, 0, 0, time.UTC)
	if got := roundStart(fri, time.Monday, 0); !got.Equal(time.Date(2026, 11, 23, 0, 0, 0, 0, time.UTC)) {
		t.Fatalf("got %v", got)
	}
	mon := time.Date(2026, 11, 30, 0, 0, 0, 0, time.UTC)
	if got := roundStart(mon, time.Monday, 0); !got.Equal(mon) {
		t.Fatalf("exact time: %v", got)
	}
	if got := roundStart(mon.Add(-time.Second), time.Monday, 0); !got.Equal(time.Date(2026, 11, 23, 0, 0, 0, 0, time.UTC)) {
		t.Fatalf("just before: %v", got)
	}
}

func TestFirstRunDoesNotInviteThenWeeklyRound(t *testing.T) {
	p, h := setup()
	ctx := context.Background()
	p.RunDue(ctx)
	if len(h.dms) != 0 || len(h.posts) != 0 {
		t.Fatal("installing mid-week must not invite anyone")
	}
	h.unreach[4] = true // Zephyr (#2) never started the bot
	h.now = time.Date(2026, 11, 30, 0, 1, 0, 0, time.UTC)
	p.RunDue(ctx)
	if len(h.dms[3]) != 1 || !strings.Contains(h.dms[3][0], "<b>#1</b>") || !strings.Contains(h.dms[3][0], "@blackwerewolfgifs") ||
		!strings.Contains(h.dms[3][0], "/addgif help") {
		t.Fatalf("AIZEN invite: %v", h.dms[3])
	}
	if len(h.dms[2]) != 1 || len(h.dms[1]) != 0 {
		t.Fatalf("only the top 3 are invited: %v", h.dms)
	}
	if len(h.posts) != 1 || !strings.Contains(h.posts[0].text, "hasn't started the bot") || !strings.Contains(h.posts[0].text, "#2") {
		t.Fatalf("summary: %+v", h.posts)
	}
	p.RunDue(ctx)
	if len(h.posts) != 1 {
		t.Fatal("round ran twice")
	}
}

func TestPlayerSubmitsGif(t *testing.T) {
	p, h := setup()
	ctx := context.Background()
	p.cmdNow(ctx, &plugin.Call{Msg: &models.Message{}})
	hash := "CgADBAADXgADUTNMUuHiHcI7QL00Ag"

	if p.HandlePrivate(ctx, dm(1, "StartGame "+hash)) {
		t.Fatal("Melat (#4) isn't invited; her message should go to her ticket")
	}
	if p.HandlePrivate(ctx, dm(3, "I have a question about my ban")) {
		t.Fatal("ordinary messages must reach the ticket")
	}
	if !p.HandlePrivate(ctx, dm(3, hash)) || !strings.Contains(last(h.dms[3]), "purpose in front") {
		t.Fatalf("hash only: %q", last(h.dms[3]))
	}
	if p.HandlePrivate(ctx, dm(3, "WolvesWin")) {
		t.Fatal("a single word isn't a GIF choice; it should reach the ticket")
	}
	if !p.HandlePrivate(ctx, dm(3, "WolvesWin "+hash)) {
		t.Fatal("valid choice not handled")
	}
	got := h.posts[len(h.posts)-1].text
	if !strings.Contains(got, "<code>/addgif WolvesWin "+hash+" 3</code>") || !strings.Contains(got, "Top #1") {
		t.Fatalf("admin command: %q", got)
	}
	if !p.HandlePrivate(ctx, dm(3, "StartGame "+hash)) || !strings.Contains(h.posts[len(h.posts)-1].text, "changed their choice") {
		t.Fatal("changing the choice")
	}
	gif := dm(2, "")
	gif.Animation = &models.Animation{FileID: "x"}
	if !p.HandlePrivate(ctx, gif) || !strings.Contains(last(h.dms[2]), "<code>StartGame CgAD") || !strings.Contains(last(h.dms[2]), "/addgif help") {
		t.Fatalf("GIF instead of hash: %q", last(h.dms[2]))
	}
	if p.HandlePrivate(ctx, dm(1, "")) {
		t.Fatal("not invited")
	}
	p.cmdStatus(ctx, &plugin.Call{Msg: &models.Message{}})
	if s := last(h.replies); !strings.Contains(s, "chose <b>StartGame</b>") || !strings.Contains(s, "waiting for their choice") {
		t.Fatalf("status: %q", s)
	}
}

func TestScheduleAndThread(t *testing.T) {
	p, h := setup()
	ctx := context.Background()
	p.cmdSchedule(ctx, &plugin.Call{Msg: &models.Message{}, Args: "Friday 12"})
	if d, hr := p.schedule(ctx); d != time.Friday || hr != 12 {
		t.Fatalf("schedule: %v %d", d, hr)
	}
	p.RunDue(ctx) // the round for the new schedule is already marked: nothing happens
	if len(h.posts) != 0 {
		t.Fatal("changing the schedule must not start a round")
	}
	p.cmdHere(ctx, &plugin.Call{Msg: &models.Message{IsTopicMessage: true, MessageThreadID: 77}})
	p.cmdNow(ctx, &plugin.Call{Msg: &models.Message{}})
	if h.posts[0].thread != 77 {
		t.Fatalf("posted in %d", h.posts[0].thread)
	}
	p.cmdSchedule(ctx, &plugin.Call{Msg: &models.Message{}, Args: "someday"})
	if !strings.Contains(last(h.replies), "Usage") {
		t.Fatal("bad schedule accepted")
	}
}
