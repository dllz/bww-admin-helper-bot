package checkgames

import (
	"context"
	"errors"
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

type fakeStats struct {
	plugin.Stats
	total int
	games *bww.GroupGames
	since time.Time
	err   error
}

func (s *fakeStats) PlayerStats(context.Context, int64) (*bww.PlayerStats, error) {
	if s.err != nil {
		return nil, s.err
	}
	return &bww.PlayerStats{GamesPlayed: s.total}, nil
}
func (s *fakeStats) Player(context.Context, int64) (*bww.Player, error) {
	return &bww.Player{Name: "Nuel"}, nil
}
func (s *fakeStats) Group(context.Context, int64) (*bww.Group, error) {
	return &bww.Group{Name: "The Origin"}, nil
}
func (s *fakeStats) GamesSince(_ context.Context, _ int64, since time.Time) (*bww.GroupGames, error) {
	s.since = since
	return s.games, s.err
}

type post struct {
	thread int
	text   string
}

type fakeHost struct {
	plugin.Host // for the methods this plugin doesn't use
	kv          *memKV
	stats       *fakeStats
	now         time.Time
	replies     []string
	posts       []post
	tickets     map[int64]*plugin.Ticket
	group       int64
}

func (h *fakeHost) Reply(_ context.Context, _ *models.Message, text string) {
	h.replies = append(h.replies, text)
}
func (h *fakeHost) Post(_ context.Context, thread int, text string, _ ...plugin.Button) error {
	h.posts = append(h.posts, post{thread, text})
	return nil
}
func (h *fakeHost) Send(context.Context, int64, int, string, ...plugin.Button) (int, error) {
	return 0, nil
}
func (h *fakeHost) Channel(context.Context, string) (int64, string, error) { return 0, "", nil }
func (h *fakeHost) Channels(context.Context) []plugin.Chat                 { return nil }
func (h *fakeHost) SendRich(context.Context, int64, int, int, string, ...plugin.Button) (int, bool, error) {
	return 0, false, nil
}
func (h *fakeHost) CreateTopic(context.Context, string) (int, error) { return 0, nil }
func (h *fakeHost) PostPicture(context.Context, int, plugin.Picture, string, ...plugin.Button) (int, error) {
	return 0, nil
}
func (h *fakeHost) EditCaption(context.Context, int, string, ...plugin.Button) error { return nil }
func (h *fakeHost) DeletePost(context.Context, int) error                            { return nil }
func (h *fakeHost) ReplacePicture(context.Context, int, plugin.Picture, string, ...plugin.Button) error {
	return nil
}
func (h *fakeHost) Download(context.Context, string) ([]byte, error)               { return nil, nil }
func (h *fakeHost) BotUsername() string                                            { return "testbot" }
func (h *fakeHost) UserByUsername(context.Context, string) (*plugin.Ticket, error) { return nil, nil }
func (h *fakeHost) TicketByThread(context.Context, int) (*plugin.Ticket, error)    { return nil, nil }
func (h *fakeHost) SendPrivate(context.Context, int64, string, ...plugin.Button) (int, error) {
	return 0, nil
}
func (h *fakeHost) Edit(context.Context, int64, int, string, ...plugin.Button) error { return nil }
func (h *fakeHost) ReplyPrivate(context.Context, *models.Message, string, ...plugin.Button) (int, error) {
	return 0, nil
}
func (h *fakeHost) Relay(context.Context, *models.Message)       {}
func (h *fakeHost) RelayToTeam(context.Context, *models.Message) {}
func (h *fakeHost) Show(context.Context, *models.Message)        {}
func (h *fakeHost) IsAdmin(context.Context, int64) bool          { return true }
func (h *fakeHost) WerewolfGroup() int64                         { return h.group }
func (h *fakeHost) TicketByUser(_ context.Context, id int64) (*plugin.Ticket, error) {
	return h.tickets[id], nil
}
func (h *fakeHost) Stats() plugin.Stats {
	if h.stats == nil {
		return nil
	}
	return h.stats
}
func (h *fakeHost) Data() plugin.KV   { return h.kv }
func (h *fakeHost) Log() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) }
func (h *fakeHost) Now() time.Time    { return h.now }

func setup() (*Plugin, *fakeHost) {
	h := &fakeHost{kv: &memKV{m: map[string]string{}}, stats: &fakeStats{total: 1000},
		now:     time.Date(2026, 11, 27, 12, 0, 0, 0, time.UTC),
		tickets: map[int64]*plugin.Ticket{42: {UserID: 42, ThreadID: 101, Name: "Ann"}}}
	p := New().(*Plugin)
	p.Init(h)
	return p, h
}

func cmd(p *Plugin, name string) func(context.Context, *plugin.Call) {
	for _, c := range p.Commands() {
		if c.Name == name {
			return c.Handle
		}
	}
	panic(name)
}

func msg(thread int) *models.Message {
	return &models.Message{MessageThreadID: thread, From: &models.User{ID: 7}}
}

func last(s []string) string { return s[len(s)-1] }

func TestParseArgs(t *testing.T) {
	cases := []struct {
		in           string
		user         int64
		games, weeks int
		bad          bool
	}{
		{"", 0, 45, 1, false},
		{"30", 0, 30, 1, false},
		{"30 4", 0, 30, 4, false},
		{"125311351", 125311351, 45, 1, false},
		{"125311351 50 2", 125311351, 50, 2, false},
		{"abc", 0, 0, 0, true},
		{"1 2 3", 0, 0, 0, true},
		{"45 53", 0, 0, 0, true},
	}
	for _, c := range cases {
		u, g, w, err := parseArgs(c.in, 45)
		if (err != nil) != c.bad || (!c.bad && (u != c.user || g != c.games || w != c.weeks)) {
			t.Errorf("%q: got %d %d %d %v", c.in, u, g, w, err)
		}
	}
}

func TestWeeklyReportsInTicketTopic(t *testing.T) {
	p, h := setup()
	ctx := context.Background()
	cmd(p, "checkgames")(ctx, &plugin.Call{Msg: msg(101), Args: "45 2", Ticket: &plugin.Ticket{UserID: 42, ThreadID: 101, Name: "Ann"}})
	if !strings.Contains(last(h.replies), "45 games a week</b> for 2 weeks") || !strings.Contains(last(h.replies), "1000 games") {
		t.Fatalf("start reply: %q", last(h.replies))
	}

	h.now = h.now.Add(6 * 24 * time.Hour)
	p.RunDue(ctx)
	if len(h.posts) != 0 {
		t.Fatal("report sent too early")
	}

	h.now = h.now.Add(24 * time.Hour)
	h.stats.total = 1050
	p.RunDue(ctx)
	if len(h.posts) != 1 || h.posts[0].thread != 101 || !strings.Contains(h.posts[0].text, "<b>50</b> / 45 ✅") ||
		!strings.Contains(h.posts[0].text, "week 1 of 2") {
		t.Fatalf("week 1: %+v", h.posts)
	}
	p.RunDue(ctx)
	if len(h.posts) != 1 {
		t.Fatal("same week reported twice")
	}

	h.now = h.now.Add(7 * 24 * time.Hour)
	h.stats.total = 1080
	p.RunDue(ctx)
	if !strings.Contains(h.posts[1].text, "<b>30</b> / 45 ❌") || !strings.Contains(h.posts[1].text, "met in 1 of 2 weeks") {
		t.Fatalf("week 2: %q", h.posts[1].text)
	}
	if m, _ := h.kv.List(ctx, checkPrefix); len(m) != 0 {
		t.Fatal("finished check not removed")
	}
}

func TestAPIDownPostponesReport(t *testing.T) {
	p, h := setup()
	ctx := context.Background()
	cmd(p, "checkgames")(ctx, &plugin.Call{Msg: msg(0), Args: "555555 45"})
	if !strings.Contains(last(h.replies), "Nuel") {
		t.Fatalf("name from API: %q", last(h.replies))
	}
	h.now = h.now.Add(8 * 24 * time.Hour)
	h.stats.err = errors.New("down")
	p.RunDue(ctx)
	if len(h.posts) != 0 {
		t.Fatal("should wait for the API")
	}
	h.stats.err, h.stats.total = nil, 1046
	p.RunDue(ctx)
	if len(h.posts) != 1 || h.posts[0].thread != 0 || !strings.Contains(h.posts[0].text, "<b>46</b> / 45 ✅") {
		t.Fatalf("report in General: %+v", h.posts)
	}
}

func TestStartNeedsAPIAndUser(t *testing.T) {
	p, h := setup()
	ctx := context.Background()
	cmd(p, "checkgames")(ctx, &plugin.Call{Msg: msg(0), Args: "45"})
	if !strings.Contains(last(h.replies), "Usage") {
		t.Fatalf("no user outside a ticket: %q", last(h.replies))
	}
	h.stats.err = errors.New("down")
	cmd(p, "checkgames")(ctx, &plugin.Call{Msg: msg(0), Args: "555555"})
	if !strings.Contains(last(h.replies), "unavailable") {
		t.Fatalf("API down: %q", last(h.replies))
	}
	if m, _ := h.kv.List(ctx, checkPrefix); len(m) != 0 {
		t.Fatal("check saved without a starting point")
	}
}

func TestDefaultListAndCancel(t *testing.T) {
	p, h := setup()
	ctx := context.Background()
	cmd(p, "setcheckgames")(ctx, &plugin.Call{Msg: msg(0), Args: "30"})
	cmd(p, "checkgames")(ctx, &plugin.Call{Msg: msg(0), Args: "555555"})
	if !strings.Contains(last(h.replies), "30 games a week") {
		t.Fatalf("default not used: %q", last(h.replies))
	}
	cmd(p, "checkgames")(ctx, &plugin.Call{Msg: msg(0), Args: "555555 40"})
	if !strings.Contains(last(h.replies), "replaces") {
		t.Fatalf("replace note: %q", last(h.replies))
	}
	cmd(p, "checks")(ctx, &plugin.Call{Msg: msg(0)})
	if !strings.Contains(last(h.replies), "40/week") {
		t.Fatalf("list: %q", last(h.replies))
	}
	cmd(p, "cancelcheck")(ctx, &plugin.Call{Msg: msg(0), Args: "555555"})
	cmd(p, "checks")(ctx, &plugin.Call{Msg: msg(0)})
	if last(h.replies) != "No games checks are running." {
		t.Fatalf("after cancel: %q", last(h.replies))
	}
}

func TestLastGames(t *testing.T) {
	p, h := setup()
	ctx := context.Background()
	last7 := cmd(p, "lastgames")
	ticket := &plugin.Ticket{UserID: 42, ThreadID: 101, Name: "Ann"}
	last7(ctx, &plugin.Call{Msg: msg(101), Ticket: ticket})
	if !strings.Contains(last(h.replies), "/setgroup") {
		t.Fatalf("no group: %q", last(h.replies))
	}
	h.group = -1001
	h.stats.games = &bww.GroupGames{Total: 60, ByPlayer: map[int64]int{42: 37, 555555: 1}}

	last7(ctx, &plugin.Call{Msg: msg(101), Ticket: ticket})
	if r := last(h.replies); !strings.Contains(r, "Last 7 days</b> in The Origin (60 games") || !strings.Contains(r, "<b>37</b> games") ||
		strings.Contains(r, "target") || !h.stats.since.Equal(h.now.AddDate(0, 0, -7)) {
		t.Fatalf("in a ticket: %q since %v", r, h.stats.since)
	}
	last7(ctx, &plugin.Call{Msg: msg(101), Args: "14", Ticket: ticket})
	if !strings.Contains(last(h.replies), "Last 14 days") || !h.stats.since.Equal(h.now.AddDate(0, 0, -14)) {
		t.Fatalf("14 days: %q", last(h.replies))
	}

	last7(ctx, &plugin.Call{Msg: msg(0)})
	if !strings.Contains(last(h.replies), "No games checks are running") {
		t.Fatalf("General without checks: %q", last(h.replies))
	}
	cmd(p, "checkgames")(ctx, &plugin.Call{Msg: msg(0), Args: "555555 40"})
	cmd(p, "checkgames")(ctx, &plugin.Call{Msg: msg(0), Args: "666666 30"})
	last7(ctx, &plugin.Call{Msg: msg(0), Args: "1"})
	if r := last(h.replies); !strings.Contains(r, "Last 1 day<") || !strings.Contains(r, "<b>1</b> game, target 40 a week") ||
		!strings.Contains(r, "<b>0</b> games, target 30") || strings.Contains(r, "Ann") {
		t.Fatalf("everyone being checked: %q", r)
	}

	for _, bad := range []string{"abc", "0", "91", "7 7", "555555 7 7"} {
		last7(ctx, &plugin.Call{Msg: msg(101), Args: bad, Ticket: ticket})
		if !strings.Contains(last(h.replies), "Usage") {
			t.Errorf("%q: %q", bad, last(h.replies))
		}
	}
	h.stats.err = errors.New("down")
	last7(ctx, &plugin.Call{Msg: msg(101), Ticket: ticket})
	if !strings.Contains(last(h.replies), "unavailable") {
		t.Fatalf("API down: %q", last(h.replies))
	}
}

func TestStopCheckGamesInTicket(t *testing.T) {
	p, h := setup()
	ctx := context.Background()
	ticket := &plugin.Ticket{UserID: 42, ThreadID: 101, Name: "Ann"}
	cmd(p, "checkgames")(ctx, &plugin.Call{Msg: msg(101), Ticket: ticket})
	cmd(p, "stopcheckgames")(ctx, &plugin.Call{Msg: msg(101), Ticket: ticket})
	h.now = h.now.Add(8 * 24 * time.Hour)
	p.RunDue(ctx)
	if !strings.Contains(last(h.replies), "stopped") || len(h.posts) != 0 {
		t.Fatalf("stopped check still reports: %q %+v", last(h.replies), h.posts)
	}
}
