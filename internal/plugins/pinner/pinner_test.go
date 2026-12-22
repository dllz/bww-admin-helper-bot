package pinner

import (
	"context"
	"io"
	"log/slog"
	"maps"
	"strings"
	"testing"
	"time"

	"github.com/go-telegram/bot/models"

	"github.com/dllz/bww-admin-helper-bot/internal/bww"
	"github.com/dllz/bww-admin-helper-bot/internal/plugin"
)

const (
	group   = int64(-1001234567890)
	admins  = int64(-1005555555555)
	support = int64(-1009999999999)
)

type memKV map[string]string

func (k memKV) Get(_ context.Context, key string) (string, bool, error) {
	v, ok := k[key]
	return v, ok, nil
}
func (k memKV) Set(_ context.Context, key, v string) error { k[key] = v; return nil }
func (k memKV) Delete(_ context.Context, key string) error { delete(k, key); return nil }
func (k memKV) List(_ context.Context, prefix string) (map[string]string, error) {
	out := maps.Clone(k)
	maps.DeleteFunc(out, func(key, _ string) bool { return !strings.HasPrefix(key, prefix) })
	return out, nil
}

type fakeStats struct {
	plugin.Stats
	live *bww.LiveGame
	err  error
}

func (s *fakeStats) LiveGame(context.Context, int64) (*bww.LiveGame, error) { return s.live, s.err }

// fakeHost is a Telegram that shows the newest pinned message, whenever it was pinned.
type fakeHost struct {
	plugin.Host
	kv      memKV
	now     time.Time
	stats   *fakeStats
	pinned  map[int]*models.Message
	deleted map[int]bool
	pins    int // calls
	replies []string
	buttons []plugin.Button
	asked   int64 // chat of the last Send
	edits   []string
}

func (h *fakeHost) Pin(_ context.Context, _ int64, id int, _ bool) error {
	if h.deleted[id] {
		return plugin.ErrMessageGone
	}
	h.pins++
	h.pinned[id] = &models.Message{ID: id}
	return nil
}
func (h *fakeHost) Unpin(_ context.Context, _ int64, id int) error { delete(h.pinned, id); return nil }
func (h *fakeHost) PinnedMessage(context.Context, int64) (*models.Message, error) {
	var top *models.Message
	for id, m := range h.pinned {
		if top == nil || id > top.ID {
			top = m
		}
	}
	return top, nil
}
func (h *fakeHost) Reply(_ context.Context, _ *models.Message, text string) {
	h.replies = append(h.replies, text)
}
func (h *fakeHost) Send(_ context.Context, chat int64, _ int, text string, b ...plugin.Button) (int, error) {
	h.replies, h.buttons, h.asked = append(h.replies, text), b, chat
	return 1, nil
}
func (h *fakeHost) Edit(_ context.Context, _ int64, _ int, text string, _ ...plugin.Button) error {
	h.edits = append(h.edits, text)
	return nil
}
func (h *fakeHost) IsAdmin(_ context.Context, id int64) bool { return id >= 90 }
func (h *fakeHost) AdminChats() []int64                      { return []int64{admins} }
func (h *fakeHost) WerewolfGroup() int64                     { return group }
func (h *fakeHost) BotUsername() string                      { return "helperbot" }
func (h *fakeHost) ChatID(context.Context, string) (int64, error) {
	return group, nil
}
func (h *fakeHost) Stats() plugin.Stats { return h.stats }
func (h *fakeHost) Data() plugin.KV     { return h.kv }
func (h *fakeHost) Log() *slog.Logger   { return slog.New(slog.NewTextHandler(io.Discard, nil)) }
func (h *fakeHost) Now() time.Time      { return h.now }

type specials map[int]time.Time

func (s specials) Start(_ context.Context, n int) (string, time.Time, bool) {
	t, ok := s[n]
	return "Chaos night", t, ok
}
func (s specials) Coming(context.Context) []int { return []int{3} }

type test struct {
	*testing.T
	p   *Plugin
	h   *fakeHost
	ctx context.Context
}

func setup(t *testing.T) *test {
	h := &fakeHost{kv: memKV{}, now: time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC), stats: &fakeStats{},
		pinned: map[int]*models.Message{}, deleted: map[int]bool{}}
	p := New()
	p.Init(h)
	return &test{t, p, h, context.Background()}
}

func (x *test) cmd(chat int64, replyTo int, args string) string {
	m := &models.Message{ID: 9000, Chat: models.Chat{ID: chat}, From: &models.User{ID: 99}}
	if replyTo != 0 {
		m.ReplyToMessage = &models.Message{ID: replyTo, Text: "read the rules"}
	}
	x.p.cmdPin(x.ctx, &plugin.Call{Msg: m, Args: args, SupportChat: support})
	return x.h.replies[len(x.h.replies)-1]
}

// pinnedBy is someone else pinning a message. Pins of bots are only found by looking.
func (x *test) pinnedBy(bot bool, id int) {
	m := &models.Message{ID: id, Date: int(x.h.now.Unix()), From: &models.User{ID: 5, IsBot: bot, Username: "someone"}, Text: "hey"}
	x.h.pinned[id] = m
	if !bot {
		x.p.HandlePinned(x.ctx, group, m)
	}
	x.after(20 * time.Second)
}

func (x *test) after(d time.Duration) {
	x.h.now = x.h.now.Add(d)
	x.p.Process(x.ctx)
}

func (x *test) shows(id int) {
	x.Helper()
	top, _ := x.h.PinnedMessage(x.ctx, group)
	switch {
	case top == nil && id != 0:
		x.Fatalf("nothing pinned, want %d", id)
	case top != nil && top.ID != id:
		x.Fatalf("%d is pinned, want %d", top.ID, id)
	}
}

func TestTimeLimit(t *testing.T) {
	x := setup(t)
	if s := x.cmd(group, 10, "1h 30m"); !strings.Contains(s, "Pinned until") {
		t.Fatal(s)
	}
	x.after(89 * time.Minute)
	x.shows(10)
	x.after(time.Minute)
	x.shows(0)
	if len(x.h.kv) != 0 {
		t.Fatal(x.h.kv)
	}
}

func TestPlayerListUntilJoiningEnds(t *testing.T) {
	for _, joiningShows := range []bool{true, false} {
		x := setup(t)
		x.cmd(group, 10, "1d")
		if joiningShows {
			x.h.stats.live = &bww.LiveGame{GamePhase: "JOINING"}
		}
		x.pinnedBy(true, 20)
		x.after(5 * time.Minute)
		x.shows(20)
		x.h.stats.live = &bww.LiveGame{GamePhase: "NIGHT", Day: 1}
		x.after(20 * time.Second)
		x.shows(10)
		if x.h.pins != 1 {
			t.Fatal("pinned again without need, which posts a notice")
		}
	}
}

func TestCancelledGame(t *testing.T) {
	x := setup(t)
	x.cmd(group, 10, "1d")
	x.h.stats.live = &bww.LiveGame{GamePhase: "JOINING"}
	x.pinnedBy(true, 20)
	x.shows(20)
	x.h.stats.live = nil
	x.after(20 * time.Second)
	x.shows(10)
}

func TestStatsStillShowThePreviousGame(t *testing.T) {
	x := setup(t)
	x.cmd(group, 10, "1d")
	x.h.stats.live = &bww.LiveGame{GamePhase: "DAY", Day: 4}
	x.pinnedBy(true, 20)
	x.h.stats.live = nil
	x.after(20 * time.Second)
	x.shows(20)
	x.h.stats.live = &bww.LiveGame{GamePhase: "NIGHT"}
	x.after(5 * time.Minute)
	x.shows(10)
}

func TestOrdinaryMessage(t *testing.T) {
	x := setup(t)
	x.cmd(group, 10, "1d")
	x.pinnedBy(false, 20) // no game: an hour
	x.after(59 * time.Minute)
	x.shows(20)
	x.after(time.Minute)
	x.shows(10)

	x.h.stats.live = &bww.LiveGame{GamePhase: "NIGHT", Day: 1}
	x.pinnedBy(false, 30) // for the game
	x.after(90 * time.Minute)
	x.shows(30)
	x.h.stats.live = nil
	x.after(20 * time.Second)
	x.shows(10)
}

// Without a game, a list of players that is pinned gets an hour, like any other message.
func TestListWithoutGame(t *testing.T) {
	x := setup(t)
	x.cmd(group, 10, "1d")
	x.pinnedBy(true, 20) // new: maybe people are joining, which the stats don't always show
	x.after(58 * time.Minute)
	x.shows(20)
	x.after(2 * time.Minute)
	x.shows(10)

	old := &models.Message{ID: 30, Date: int(x.h.now.Add(-3 * time.Hour).Unix()), From: &models.User{ID: 5, IsBot: true, Username: "wolfbot"}}
	x.h.pinned[30] = old
	x.p.HandlePinned(x.ctx, group, old)
	if q := x.p.pins(x.ctx, group)[1]; q.Turn != turnHour {
		t.Fatal(q.Turn)
	}
	x.after(time.Hour)
	x.shows(10)
}

// A bot's old message, such as the rules, is no list of players, so it comes back after ours.
func TestOldBotMessageComesBack(t *testing.T) {
	x := setup(t)
	x.h.pinned[50] = &models.Message{ID: 50, Date: int(x.h.now.Add(-24 * time.Hour).Unix()), From: &models.User{ID: 5, IsBot: true, Username: "rulesbot"}}
	x.cmd(group, 10, "2h")
	x.shows(10)
	x.after(2 * time.Hour)
	x.shows(50)
}

func TestAskWhenUnsure(t *testing.T) {
	press := func(x *test, choice string) {
		t.Helper()
		if x.h.asked != group {
			t.Fatal("asked in", x.h.asked)
		}
		for _, b := range x.h.buttons {
			if len("pinner:"+b.Data) > 64 {
				t.Fatalf("Telegram refuses %q", b.Data)
			}
			if strings.HasSuffix(b.Data, ":"+choice) {
				before := x.h.kv[chatKey(group)]
				if s := x.p.HandleCallback(x.ctx, &plugin.Callback{Data: b.Data, UserID: 5, ChatID: group, MessageID: 1}); s == "" || x.h.kv[chatKey(group)] != before {
					t.Fatal("a player pressed it")
				}
				if s := x.p.HandleCallback(x.ctx, &plugin.Callback{Data: b.Data, UserID: 99, ChatID: group, MessageID: 1}); s != "" {
					t.Fatal(s)
				}
				return
			}
		}
		t.Fatalf("no button for %s: %v", choice, x.h.buttons)
	}
	asked := func(x *test) int {
		n := 0
		for _, s := range x.h.replies {
			if strings.Contains(s, "how long should it stay") {
				n++
			}
		}
		return n
	}
	start := func() *test {
		x := setup(t)
		x.cmd(group, 10, "7d")
		x.pinnedBy(true, 20)
		if asked(x) != 0 {
			t.Fatal("asked before the stats could show the game")
		}
		x.after(2 * time.Minute)
		x.after(time.Minute)
		if asked(x) != 1 {
			t.Fatal(x.h.replies)
		}
		return x
	}

	x := start()
	press(x, "3h")
	x.h.stats.live = &bww.LiveGame{GamePhase: "NIGHT"} // the team picked, so games don't matter
	x.after(179 * time.Minute)
	x.shows(20)
	x.after(time.Minute)
	x.shows(10)

	x = start()
	press(x, "now")
	x.shows(10)

	x = start()
	press(x, "join")
	x.h.stats.live = &bww.LiveGame{GamePhase: "NIGHT"}
	x.after(time.Minute)
	x.shows(10)

	x = start() // no answer
	x.after(time.Hour)
	x.shows(10)
	if n := len(x.h.edits); n != 1 || !strings.Contains(x.h.edits[0], "no need to pick") {
		t.Fatal(x.h.edits)
	}
	press(x, "1h") // too late
	if s := x.h.edits[len(x.h.edits)-1]; !strings.Contains(s, "isn't pinned any more") {
		t.Fatal(s)
	}

	for name, live := range map[string]*bww.LiveGame{"joining": {GamePhase: "JOINING"}, "playing": {GamePhase: "NIGHT"}} {
		x = setup(t)
		x.cmd(group, 10, "7d")
		x.h.stats.live = live
		x.pinnedBy(true, 20)
		x.after(5 * time.Minute)
		if asked(x) != 0 {
			t.Fatal("asked while " + name)
		}
	}
	x = setup(t)
	x.cmd(group, 10, "7d")
	x.pinnedBy(false, 20) // a person's message has its hour
	x.after(5 * time.Minute)
	if asked(x) != 0 {
		t.Fatal(x.h.replies)
	}
}

func TestOlderMessagePinnedByHand(t *testing.T) {
	x := setup(t)
	x.cmd(group, 10, "1d")
	x.pinnedBy(false, 4) // sent before ours, so Telegram would keep showing ours
	x.shows(4)
	x.after(time.Hour)
	x.shows(10)
}

func TestPinsFromBeforeComeBack(t *testing.T) {
	x := setup(t)
	x.h.pinned[50], x.h.pinned[60] = &models.Message{ID: 50}, &models.Message{ID: 60}
	x.cmd(group, 10, "2h")
	x.shows(10)
	x.after(time.Hour)
	x.shows(10)
	x.after(time.Hour)
	x.shows(60)
	if len(x.h.pinned) != 2 || len(x.h.kv) != 0 {
		t.Fatalf("%v %v", x.h.pinned, x.h.kv)
	}
}

func TestSeveralOfOurs(t *testing.T) {
	x := setup(t)
	x.cmd(group, 30, "1d")
	x.cmd(group, 10, "1h")
	x.shows(10)
	x.after(time.Hour)
	x.shows(30)
	x.cmd(group, 0, "off")
	x.shows(0)
}

func TestUnpinnedByHandAndDeleted(t *testing.T) {
	x := setup(t)
	x.cmd(group, 10, "1d")
	x.after(time.Minute)
	delete(x.h.pinned, 10)
	x.after(time.Minute)
	x.shows(10)

	x.pinnedBy(false, 20)
	delete(x.h.pinned, 20) // theirs isn't put back
	x.after(time.Minute)
	x.shows(10)

	delete(x.h.pinned, 10)
	x.h.deleted[10] = true
	x.after(time.Minute)
	if x.shows(0); len(x.h.kv) != 0 {
		t.Fatal(x.h.kv)
	}
}

func TestSpecialAndContest(t *testing.T) {
	x := setup(t)
	ss := specials{3: x.h.now.Add(2 * time.Hour)}
	open := true
	x.p.FollowSpecials(ss)
	x.p.FollowContest(func(context.Context) (int, string, time.Time, bool) { return 7, "Best wolf", time.Time{}, open })

	if s := x.cmd(group, 10, "#4"); !strings.Contains(s, "no special #4") {
		t.Fatal(s)
	}
	if s := x.cmd(group, 10, "#3"); !strings.Contains(s, "Chaos night") {
		t.Fatal(s)
	}
	ss[3] = ss[3].Add(time.Hour) // moved
	x.after(2 * time.Hour)
	x.shows(10)
	x.after(time.Hour)
	x.shows(0)

	if s := x.cmd(group, 12, "best WOLF"); !strings.Contains(s, "<b>Best wolf</b> ends") {
		t.Fatal(s)
	}
	x.cmd(group, 12, "off")
	x.cmd(group, 11, "contest")
	x.after(48 * time.Hour)
	x.shows(11)
	open = false
	x.after(time.Minute)
	x.shows(0)
}

func TestButtons(t *testing.T) {
	x := setup(t)
	x.p.FollowSpecials(specials{3: x.h.now.Add(2 * time.Hour)})
	x.cmd(group, 10, "")
	pick := ""
	for _, b := range x.h.buttons {
		if len("pinner:"+b.Data) > 64 {
			t.Fatalf("Telegram refuses %q", b.Data)
		}
		if strings.Contains(b.Text, "Chaos night") {
			pick = b.Data
		}
	}
	press := func(user int64) string {
		return x.p.HandleCallback(x.ctx, &plugin.Callback{Data: pick, UserID: user, ChatID: group, MessageID: 1})
	}
	if press(5) == "" || len(x.h.pinned) != 0 {
		t.Fatal("a player pressed it")
	}
	if press(99) != "" || !strings.Contains(x.h.edits[0], "Pinned until special #3") {
		t.Fatal(x.h.edits)
	}
	x.shows(10)
}

func TestWhere(t *testing.T) {
	x := setup(t)
	if s := x.cmd(support, 10, "1h"); !strings.Contains(s, "players' cards") {
		t.Fatal(s)
	}
	if s := x.cmd(support, 0, "https://t.me/c/1234567890/77 1h"); !strings.Contains(s, "Pinned") {
		t.Fatal(s)
	}
	x.shows(77)
	if s := x.cmd(admins, 0, ""); !strings.Contains(s, "https://t.me/c/1234567890/77") || !strings.Contains(s, "game group") {
		t.Fatal(s)
	}
}

func TestReadLength(t *testing.T) {
	for in, want := range map[string]time.Duration{"30m": 30 * time.Minute, "2 hours": 2 * time.Hour, "1d12h": 36 * time.Hour,
		"1 day and 2h": 26 * time.Hour, "1w": 168 * time.Hour, "5": 0, "soon": 0, "0m": 0, "": 0} {
		if got, ok := readLength(in); got != want || ok != (want > 0) {
			t.Errorf("%q: %v %v", in, got, ok)
		}
	}
}
