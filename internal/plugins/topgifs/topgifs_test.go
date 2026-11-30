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
	thread  int
	text    string
	buttons []plugin.Button
}

type reply struct {
	to      int
	text    string
	buttons []plugin.Button
}

type edited struct {
	chat int64
	msg  int
	text string
}

type fakeHost struct {
	kv       *memKV
	stats    *fakeStats
	now      time.Time
	replies  []string
	posts    []post
	dms      map[int64][]string
	buttons  map[int64][]plugin.Button // buttons on each user's last DM
	unreach  map[int64]bool
	edits    []edited
	relayed  []int
	replies2 []reply
	admins   map[int64]bool
}

func (h *fakeHost) Reply(_ context.Context, _ *models.Message, text string) {
	h.replies = append(h.replies, text)
}
func (h *fakeHost) Post(_ context.Context, thread int, text string, b ...plugin.Button) error {
	h.posts = append(h.posts, post{thread, text, b})
	return nil
}
func (h *fakeHost) Edit(_ context.Context, chat int64, msg int, text string, _ ...plugin.Button) error {
	h.edits = append(h.edits, edited{chat, msg, text})
	return nil
}
func (h *fakeHost) ReplyPrivate(_ context.Context, m *models.Message, text string, b ...plugin.Button) error {
	h.replies2 = append(h.replies2, reply{m.ID, text, b})
	return nil
}
func (h *fakeHost) Relay(_ context.Context, m *models.Message) { h.relayed = append(h.relayed, m.ID) }
func (h *fakeHost) IsAdmin(_ context.Context, id int64) bool   { return h.admins[id] }
func (h *fakeHost) SendPrivate(_ context.Context, id int64, text string, b ...plugin.Button) error {
	if h.unreach[id] {
		return plugin.ErrCannotMessage
	}
	h.dms[id] = append(h.dms[id], text)
	h.buttons[id] = b
	return nil
}
func (h *fakeHost) WerewolfGroup() int64                                        { return -1001 }
func (h *fakeHost) TicketByThread(context.Context, int) (*plugin.Ticket, error) { return nil, nil }
func (h *fakeHost) TicketByUser(_ context.Context, id int64) (*plugin.Ticket, error) {
	if id == 2 {
		return &plugin.Ticket{UserID: 2, ThreadID: 202}, nil // sheissbh-style: has a ticket
	}
	return nil, nil
}
func (h *fakeHost) Stats() plugin.Stats { return h.stats }
func (h *fakeHost) Data() plugin.KV     { return h.kv }
func (h *fakeHost) Log() *slog.Logger   { return slog.New(slog.NewTextHandler(io.Discard, nil)) }
func (h *fakeHost) Now() time.Time      { return h.now }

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
		buttons: map[int64][]plugin.Button{},
		unreach: map[int64]bool{},
		admins:  map[int64]bool{99: true},
	}
	p := New().(*Plugin)
	p.Init(h)
	return p, h
}

func dm(id int64, text string) *models.Message {
	return &models.Message{From: &models.User{ID: id}, Chat: models.Chat{ID: id, Type: models.ChatTypePrivate}, Text: text}
}

func last[T any](s []T) T { return s[len(s)-1] }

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
	if p.HandlePrivate(ctx, dm(3, "StartGame "+hash)) || p.HandlePrivate(ctx, dm(3, "/gif")) {
		t.Fatal("once the GIF is claimed, their messages are ordinary ones")
	}
	if p.HandlePrivate(ctx, dm(1, "")) {
		t.Fatal("not invited")
	}
	p.cmdStatus(ctx, &plugin.Call{Msg: &models.Message{}})
	if s := last(h.replies); !strings.Contains(s, "chose <b>WolvesWin</b>") || !strings.Contains(s, "waiting for their choice") {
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

func press(p *Plugin, user int64, private bool, data string) string {
	c := &plugin.Callback{Data: data, UserID: user, UserName: "Roman", ChatID: user, MessageID: 500,
		Private: private, InSupportGroup: !private}
	if !private {
		c.ChatID = -100
	}
	return p.HandleCallback(context.Background(), c)
}

func TestPlayerSendsGifAndAdminMarksDone(t *testing.T) {
	p, h := setup()
	ctx := context.Background()
	p.cmdNow(ctx, &plugin.Call{Msg: &models.Message{}})

	gif := dm(2, "")
	gif.ID = 321
	gif.Animation = &models.Animation{FileID: "x"}
	if !p.HandlePrivate(ctx, gif) {
		t.Fatal("GIF from an invited player not handled")
	}
	if len(h.relayed) != 1 || h.relayed[0] != 321 {
		t.Fatal("the GIF must still reach the ticket")
	}
	r := last(h.replies2)
	if r.to != 321 || !strings.Contains(r.text, "I assume this is for your top-player GIF") || !strings.Contains(r.text, "#3 this week") ||
		!strings.Contains(r.text, "<code>StartGame CgAD") || len(r.buttons) != 1 || r.buttons[0].Data != "ignore" {
		t.Fatalf("reply to the GIF: %+v", r)
	}
	other := dm(1, "")
	other.Animation = &models.Animation{FileID: "y"}
	if p.HandlePrivate(ctx, other) {
		t.Fatal("GIFs from players who weren't invited are ordinary messages")
	}

	press(p, 2, true, "ignore")
	if !strings.Contains(last(h.edits).text, "leave your GIFs alone") {
		t.Fatalf("ignore: %q", last(h.edits).text)
	}
	if p.HandlePrivate(ctx, gif) {
		t.Fatal("after Ignore, their GIFs are ordinary messages")
	}

	// They can still claim it with the hash; the command goes to their ticket.
	if !p.HandlePrivate(ctx, dm(2, "StartGame CgADBAADXgADUTNMUuHiHcI7QL00Ag")) {
		t.Fatal("hash choice after ignore")
	}
	req := last(h.posts)
	if req.thread != 202 || !strings.Contains(req.text, "/addgif StartGame CgADBAADXgADUTNMUuHiHcI7QL00Ag 2") ||
		len(req.buttons) != 1 || req.buttons[0].Data != "done:2" {
		t.Fatalf("request: %+v", req)
	}
	if got := press(p, 5, false, "done:2"); !strings.Contains(got, "Only admins") {
		t.Fatalf("non-admin: %q", got)
	}
	press(p, 99, false, "done:2")
	if !strings.Contains(last(h.edits).text, "✅ Done by Roman") || !strings.Contains(last(h.dms[2]), "added your GIF") {
		t.Fatalf("done: %q / %q", last(h.edits).text, last(h.dms[2]))
	}
	if got := press(p, 99, false, "done:2"); !strings.Contains(got, "Already done") {
		t.Fatalf("twice: %q", got)
	}
	p.cmdStatus(ctx, &plugin.Call{Msg: &models.Message{}})
	if !strings.Contains(last(h.replies), "GIF added by Roman") {
		t.Fatalf("status: %q", last(h.replies))
	}

	// A new round forgets Ignore: if they're top again, the flow starts over.
	h.now = time.Date(2026, 12, 7, 0, 1, 0, 0, time.UTC)
	p.RunDue(ctx)
	if !p.HandlePrivate(ctx, gif) {
		t.Fatal("re-invited player's GIF should be handled again")
	}
}

func TestInviteOnePlayer(t *testing.T) {
	p, h := setup()
	ctx := context.Background()
	h.unreach[3] = true
	p.cmdNow(ctx, &plugin.Call{Msg: &models.Message{}}) // whole round: AIZEN (3) can't be reached
	if len(h.dms[2]) != 1 || len(h.dms[4]) != 1 || len(h.dms[3]) != 0 {
		t.Fatalf("round: %v", h.dms)
	}
	h.unreach[3] = false

	// In AIZEN's ticket: only AIZEN is invited.
	p.cmdNow(ctx, &plugin.Call{Msg: &models.Message{}, Ticket: &plugin.Ticket{UserID: 3}})
	if len(h.dms[3]) != 1 || len(h.dms[2]) != 1 || len(h.dms[4]) != 1 || !strings.Contains(last(h.replies), "#1") ||
		!strings.Contains(last(h.replies), "invited ✅") {
		t.Fatalf("one player: %v / %q", h.dms, last(h.replies))
	}
	if inv := p.invite(ctx, 2); inv == nil {
		t.Fatal("other invitations must be kept")
	}

	// By ID; not a top player; already claimed.
	p.cmdNow(ctx, &plugin.Call{Msg: &models.Message{}, Args: "1"})
	if !strings.Contains(last(h.replies), "isn't in this week's top 3") {
		t.Fatalf("not top: %q", last(h.replies))
	}
	p.HandlePrivate(ctx, dm(4, "StartGame CgADBAADXgADUTNMUuHiHcI7QL00Ag"))
	p.cmdNow(ctx, &plugin.Call{Msg: &models.Message{}, Args: "4"})
	if !strings.Contains(last(h.replies), "already chose") || len(h.dms[4]) != 2 {
		t.Fatalf("claimed: %q %v", last(h.replies), h.dms[4])
	}
	p.cmdNow(ctx, &plugin.Call{Msg: &models.Message{}, Args: "abc"})
	if !strings.Contains(last(h.replies), "Usage") {
		t.Fatal("bad id")
	}
}
