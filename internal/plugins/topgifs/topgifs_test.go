package topgifs

import (
	"context"
	"io"
	"log/slog"
	"strconv"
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
	group *bww.Group
}

func (s *fakeStats) PlayerStats(context.Context, int64) (*bww.PlayerStats, error) { return nil, nil }
func (s *fakeStats) Player(_ context.Context, id int64) (*bww.Player, error) {
	if id == 8 { // never played
		return nil, nil
	}
	return &bww.Player{TelegramID: id, Name: "Player" + strconv.FormatInt(id, 10)}, nil
}
func (s *fakeStats) Group(context.Context, int64) (*bww.Group, error) { return s.group, nil }

func (s *fakeStats) GamesSince(context.Context, int64, time.Time) (*bww.GroupGames, error) {
	return nil, nil
}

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
	plugin.Host // for the methods this plugin doesn't use
	kv          *memKV
	stats       *fakeStats
	now         time.Time
	replies     []string
	posts       []post
	dms         map[int64][]string
	buttons     map[int64][]plugin.Button // buttons on each user's last DM
	unreach     map[int64]bool
	edits       []edited
	relayed     []int
	replies2    []reply
	admins      map[int64]bool
	nextID      int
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
func (h *fakeHost) ReplyPrivate(_ context.Context, m *models.Message, text string, b ...plugin.Button) (int, error) {
	h.replies2 = append(h.replies2, reply{m.ID, text, b})
	h.nextID++
	return h.nextID, nil
}
func (h *fakeHost) Relay(_ context.Context, m *models.Message)         { h.relayed = append(h.relayed, m.ID) }
func (h *fakeHost) RelayToTeam(ctx context.Context, m *models.Message) { h.Relay(ctx, m) }
func (h *fakeHost) Show(context.Context, *models.Message)              {}
func (h *fakeHost) IsAdmin(_ context.Context, id int64) bool           { return h.admins[id] }
func (h *fakeHost) SendPrivate(_ context.Context, id int64, text string, b ...plugin.Button) (int, error) {
	if h.unreach[id] {
		return 0, plugin.ErrCannotMessage
	}
	h.dms[id] = append(h.dms[id], text)
	h.buttons[id] = b
	h.nextID++
	return h.nextID, nil
}
func (h *fakeHost) WerewolfGroup() int64                                        { return -1001 }
func (h *fakeHost) TicketByThread(context.Context, int) (*plugin.Ticket, error) { return nil, nil }
func (h *fakeHost) TicketByUser(_ context.Context, id int64) (*plugin.Ticket, error) {
	switch id {
	case 2:
		return &plugin.Ticket{UserID: 2, ThreadID: 202}, nil // sheissbh-style: has a ticket
	case 5:
		return &plugin.Ticket{UserID: 5, ThreadID: 205, Name: "Newbie"}, nil
	}
	return nil, nil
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
func (h *fakeHost) Download(context.Context, string) ([]byte, error) { return nil, nil }
func (h *fakeHost) BotUsername() string                              { return "bwwhelperbot" }
func (h *fakeHost) UserByUsername(_ context.Context, u string) (*plugin.Ticket, error) {
	if strings.EqualFold(u, "newbie") {
		return &plugin.Ticket{UserID: 5, ThreadID: 205, Name: "Newbie"}, nil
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
	p := New(nil).(*Plugin)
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
	if !p.HandlePrivate(ctx, dm(3, hash)) || !strings.Contains(last(h.replies2).text, "send me the <b>purpose</b>") {
		t.Fatalf("hash only: %+v", h.replies2)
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
	if !p.HandlePrivate(ctx, other) || !strings.Contains(last(h.posts).text, "Did a top player give them their GIF") {
		t.Fatal("a GIF from a player who wasn't invited asks the admins whether it was transferred")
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
	if got := press(p, 5, false, "done:2"); !strings.Contains(got, "Only members") {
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

func gifFrom(id int64, msgID int) *models.Message {
	m := dm(id, "")
	m.ID = msgID
	m.From.FirstName = "Newbie"
	m.Animation = &models.Animation{FileID: "g"}
	return m
}

func TestRandomGifAsksAdminsAndTransfers(t *testing.T) {
	p, h := setup()
	ctx := context.Background()
	if p.HandlePrivate(ctx, gifFrom(5, 700)) {
		t.Fatal("before any round, a random GIF is an ordinary message")
	}
	p.cmdNow(ctx, &plugin.Call{Msg: &models.Message{}}) // AIZEN #1, maybe #3, Zephyr #2
	aizenInvite := p.invite(ctx, 3).Msgs[0]
	p.HandlePrivate(ctx, gifFrom(3, 600)) // AIZEN's GIF gets the format reply too
	if len(p.invite(ctx, 3).Msgs) != 2 {
		t.Fatal("the GIF reply should be remembered for editing")
	}

	n := len(h.posts)
	if !p.HandlePrivate(ctx, gifFrom(5, 701)) || last(h.relayed) != 701 {
		t.Fatal("a random GIF should still reach the ticket")
	}
	q := last(h.posts)
	if len(h.posts) != n+1 || q.thread != 205 || !strings.Contains(q.text, "Did a top player give them their GIF") {
		t.Fatalf("question: %+v", q)
	}
	if len(q.buttons) != 4 || q.buttons[0].Data != "xfer:3:5" || !strings.Contains(q.buttons[0].Text, "#1 AIZEN") ||
		q.buttons[3].Data != "xno:5" {
		t.Fatalf("buttons: %+v", q.buttons)
	}
	if p.HandlePrivate(ctx, gifFrom(5, 702)) || len(h.posts) != n+1 {
		t.Fatal("only ask once a round")
	}

	if got := press(p, 7, false, "xfer:3:5"); !strings.Contains(got, "Only members") {
		t.Fatalf("non-admin: %q", got)
	}
	edits := len(h.edits)
	if got := press(p, 99, false, "xfer:3:5"); got != "Transferred" {
		t.Fatalf("transfer: %q", got)
	}
	giverEdits := h.edits[edits : edits+2]
	if giverEdits[0].chat != 3 || giverEdits[0].msg != aizenInvite || !strings.Contains(giverEdits[0].text, "transferred to <b>Newbie</b>") ||
		giverEdits[1].chat != 3 {
		t.Fatalf("giver's messages: %+v", giverEdits)
	}
	if e := last(h.edits); e.chat != -100 || !strings.Contains(e.text, "transferred by Roman") || !strings.Contains(e.text, "(from ") {
		t.Fatalf("question edit: %+v", e)
	}
	if d := last(h.dms[5]); !strings.Contains(d, "AIZEN, <b>#1</b> of this week's top players in The Origin, gave you") ||
		!strings.Contains(d, "@blackwerewolfgifs") {
		t.Fatalf("new player's invite: %q", d)
	}
	if got := press(p, 99, false, "xfer:3:5"); !strings.Contains(got, "already gave their GIF to Newbie") {
		t.Fatalf("twice: %q", got)
	}

	// The giver's messages are ordinary now; the new player goes through the GIF flow.
	if p.HandlePrivate(ctx, dm(3, "StartGame CgADBAADXgADUTNMUuHiHcI7QL00Ag")) {
		t.Fatal("the giver gave their GIF away")
	}
	if !p.HandlePrivate(ctx, gifFrom(5, 703)) || !strings.Contains(last(h.replies2).text, "since AIZEN gave you theirs") {
		t.Fatalf("new player's GIF: %+v", last(h.replies2))
	}
	if !p.HandlePrivate(ctx, dm(5, "WolvesWin CgADBAADXgADUTNMUuHiHcI7QL00Ag")) {
		t.Fatal("new player's choice")
	}
	if r := last(h.posts); r.thread != 205 || !strings.Contains(r.text, "/addgif WolvesWin CgADBAADXgADUTNMUuHiHcI7QL00Ag 5") ||
		!strings.Contains(r.text, "Top #1") || r.buttons[0].Data != "done:5" {
		t.Fatalf("request: %+v", r)
	}
	p.cmdStatus(ctx, &plugin.Call{Msg: &models.Message{}})
	if s := last(h.replies); !strings.Contains(s, "gave their GIF to") || !strings.Contains(s, "(from ") {
		t.Fatalf("status: %q", s)
	}
}

func TestRandomGifNo(t *testing.T) {
	p, h := setup()
	ctx := context.Background()
	p.cmdNow(ctx, &plugin.Call{Msg: &models.Message{}})
	p.HandlePrivate(ctx, gifFrom(5, 701))
	press(p, 99, false, "xno:5")
	if !strings.Contains(last(h.edits).text, "Not a transferred") || p.invite(ctx, 5) != nil {
		t.Fatalf("no: %+v", last(h.edits))
	}
}

func TestTransferCommand(t *testing.T) {
	p, h := setup()
	ctx := context.Background()
	p.cmdNow(ctx, &plugin.Call{Msg: &models.Message{}})
	ticket := &plugin.Ticket{UserID: 5, ThreadID: 205, Name: "Newbie"}

	n := len(h.posts)
	p.cmdTransfer(ctx, &plugin.Call{Msg: &models.Message{}, Ticket: ticket})
	if len(h.posts) != n+1 || len(last(h.posts).buttons) != 4 || last(h.posts).thread != 205 {
		t.Fatalf("buttons in ticket: %+v", h.posts)
	}
	for args, want := range map[string]string{
		"":    "Usage", // not in a ticket
		"x 5": "Usage",
		"1 5": "one of this week",
		"5 5": "themselves",
		"3 2": "already has a top-player GIF",
	} {
		p.cmdTransfer(ctx, &plugin.Call{Msg: &models.Message{}, Args: args})
		if !strings.Contains(last(h.replies), want) {
			t.Fatalf("%q: %q", args, last(h.replies))
		}
	}
	p.cmdTransfer(ctx, &plugin.Call{Msg: &models.Message{}, Args: "4", Ticket: ticket})
	if r := last(h.replies); !strings.Contains(r, "GIF transferred") || !strings.Contains(r, "#2") || len(h.dms[5]) != 1 {
		t.Fatalf("transfer: %q", r)
	}
	// An unreachable new player can be invited again from their ticket once they start the bot.
	h.unreach[6] = true
	p.cmdTransfer(ctx, &plugin.Call{Msg: &models.Message{}, Args: "3 6"})
	if !strings.Contains(last(h.replies), "hasn't started the bot") {
		t.Fatalf("unreachable: %q", last(h.replies))
	}
	h.unreach[6] = false
	p.cmdNow(ctx, &plugin.Call{Msg: &models.Message{}, Args: "6"})
	if !strings.Contains(last(h.replies), "invited ✅") || len(h.dms[6]) != 1 {
		t.Fatalf("re-invite: %q", last(h.replies))
	}
	p.cmdNow(ctx, &plugin.Call{Msg: &models.Message{}, Args: "3"})
	if !strings.Contains(last(h.replies), "gave their GIF to") {
		t.Fatalf("giver: %q", last(h.replies))
	}
}

func TestPlayerGivesGifAway(t *testing.T) {
	p, h := setup()
	ctx := context.Background()
	h.stats.group.TopPlayers[0].Player.Username = "melat_w" // Melat (#4) isn't top 3 but is on the list
	p.cmdNow(ctx, &plugin.Call{Msg: &models.Message{}})
	if b := h.buttons[3]; len(b) != 1 || b[0].Data != "give" {
		t.Fatalf("invite buttons: %+v", b)
	}
	inviteID := p.invite(ctx, 3).Msgs[0]

	if p.HandlePrivate(ctx, dm(3, "@newbie")) {
		t.Fatal("before pressing Give, a username is an ordinary message")
	}
	press(p, 3, true, "give")
	if !strings.Contains(last(h.dms[3]), "Who should get your top-player GIF") || h.buttons[3][0].Data != "givecancel" {
		t.Fatalf("give prompt: %q", last(h.dms[3]))
	}
	for who, want := range map[string]string{
		"@nobody_here": "I don't know @nobody_here",
		"8":            "isn't a Black Werewolf player",
		"3":            "That's you",
		"2":            "already has a top-player GIF",
	} {
		if !p.HandlePrivate(ctx, dm(3, who)) || !strings.Contains(last(h.replies2).text, want) {
			t.Fatalf("%q: %q", who, last(h.replies2).text)
		}
	}
	if p.HandlePrivate(ctx, dm(3, "can I ask something else?")) {
		t.Fatal("ordinary messages still reach the ticket while giving")
	}
	if !p.HandlePrivate(ctx, dm(3, "@melat_w")) || last(h.replies2).buttons[0].Data != "giveto:1" {
		t.Fatalf("username from the top list: %+v", last(h.replies2))
	}
	if !p.HandlePrivate(ctx, dm(3, "@Newbie")) {
		t.Fatal("known username")
	}
	confirm := last(h.replies2)
	if !strings.Contains(confirm.text, "Newbie") || confirm.buttons[0].Data != "giveto:5" {
		t.Fatalf("confirm: %+v", confirm)
	}

	n := len(h.edits)
	if got := press(p, 3, true, "giveto:5"); got != "Transferred" {
		t.Fatalf("giveto: %q", got)
	}
	if e := h.edits[n]; e.chat != 3 || e.msg != inviteID || !strings.Contains(e.text, "transferred to <b>Newbie</b>") {
		t.Fatalf("invite edit: %+v", e)
	}
	if e := last(h.edits); !strings.Contains(e.text, "Done! <b>Newbie</b> gets your top-player GIF") {
		t.Fatalf("confirm edit: %+v", e)
	}
	if !strings.Contains(last(h.dms[5]), "gave you their top-player GIF") || len(h.buttons[5]) != 0 {
		t.Fatalf("new player's invite: %q %+v", last(h.dms[5]), h.buttons[5])
	}
	if !strings.Contains(last(h.posts).text, "gave their top-player GIF away themselves") {
		t.Fatalf("admin note: %+v", last(h.posts))
	}
	if got := press(p, 3, true, "give"); !strings.Contains(got, "already gave your GIF") {
		t.Fatalf("again: %q", got)
	}
	if got := press(p, 5, true, "give"); !strings.Contains(got, "can't be passed on") {
		t.Fatalf("re-gift: %q", got)
	}
}

func TestGiveCancelAndLateStart(t *testing.T) {
	p, h := setup()
	ctx := context.Background()
	h.unreach[4] = true
	p.cmdNow(ctx, &plugin.Call{Msg: &models.Message{}})
	press(p, 3, true, "give")
	press(p, 3, true, "givecancel")
	if !strings.Contains(last(h.edits).text, "stays yours") || p.HandlePrivate(ctx, dm(3, "@newbie")) {
		t.Fatal("cancel")
	}
	// Giving to someone who hasn't started the bot: the giver is told to have them start it.
	h.unreach[6] = true
	press(p, 3, true, "give")
	press(p, 3, true, "giveto:6")
	if d := last(h.dms[3]); !strings.Contains(d, "hasn't started me yet") || !strings.Contains(d, "@bwwhelperbot") {
		t.Fatalf("unreachable recipient: %q", d)
	}
	h.unreach[6] = false
	if p.HandlePrivate(ctx, dm(6, "hi")) || len(h.dms[6]) != 1 || !strings.Contains(last(h.dms[3]), "has started me") {
		t.Fatalf("recipient starts later: %v / %q", h.dms[6], last(h.dms[3]))
	}
	// Zephyr couldn't be invited; their first message to the bot sends the invitation.
	h.unreach[4] = false
	if p.HandlePrivate(ctx, dm(4, "hello")) || len(h.dms[4]) != 1 || !p.invite(ctx, 4).Reachable {
		t.Fatalf("late start: %v", h.dms[4])
	}
}

func TestGiveGifToAnyone(t *testing.T) {
	p, h := setup()
	ctx := context.Background()
	p.cmdNow(ctx, &plugin.Call{Msg: &models.Message{}})
	give := func(args string, ticket *plugin.Ticket) string {
		p.cmdGive(ctx, &plugin.Call{Msg: &models.Message{}, Args: args, Ticket: ticket})
		return last(h.replies)
	}
	for args, want := range map[string]string{"": "Usage", "5 6": "Usage", "!!": "Usage", "8": "isn't a Black Werewolf player", "@nobody": "I don't know @nobody"} {
		if got := give(args, nil); !strings.Contains(got, want) {
			t.Fatalf("%q: %q", args, got)
		}
	}

	// In a ticket: Newbie isn't a top player, but goes through the same steps.
	if got := give("", &plugin.Ticket{UserID: 5, ThreadID: 205, Name: "Newbie"}); !strings.Contains(got, "invited ✅") || strings.Contains(got, "#0") {
		t.Fatalf("give: %q", got)
	}
	if d := last(h.dms[5]); !strings.Contains(d, "The admins of The Origin are giving you a personal GIF") || len(h.buttons[5]) != 0 {
		t.Fatalf("invitation: %q %+v", d, h.buttons[5])
	}
	if len(p.givers(ctx)) != 3 {
		t.Fatal("a given GIF isn't one to give away")
	}
	if _, err := p.transfer(ctx, 5, 6, ""); err == nil {
		t.Fatal("a given GIF can't be transferred")
	}
	if !p.HandlePrivate(ctx, gifFrom(5, 800)) || !strings.Contains(last(h.replies2).text, "your personal GIF, since the admins gave you one") {
		t.Fatalf("GIF reply: %+v", last(h.replies2))
	}

	// A new round doesn't take it away.
	h.now = time.Date(2026, 11, 30, 0, 1, 0, 0, time.UTC)
	if err := p.startRound(ctx, "next"); err != nil || p.invite(ctx, 5) == nil {
		t.Fatalf("lost in the new round: %v", err)
	}
	if !p.HandlePrivate(ctx, dm(5, "WolvesWin CgADBAADXgADUTNMUuHiHcI7QL00Ag")) {
		t.Fatal("choice")
	}
	r := last(h.posts)
	if r.thread != 205 || !strings.Contains(r.text, "/addgif WolvesWin CgADBAADXgADUTNMUuHiHcI7QL00Ag 5") || strings.Contains(r.text, "Top #") {
		t.Fatalf("request: %+v", r)
	}
	if got := give("@newbie", nil); !strings.Contains(got, "waiting for an admin") {
		t.Fatalf("pending choice: %q", got)
	}
	p.cmdStatus(ctx, &plugin.Call{Msg: &models.Message{}})
	if s := last(h.replies); !strings.Contains(s, "From the admins:") || strings.Contains(s, "#0") ||
		strings.Index(s, "From the admins:") < strings.Index(s, "#3") {
		t.Fatalf("status: %q", s)
	}
	press(p, 99, false, "done:5")
	if got := give("5", nil); !strings.Contains(got, "invited ✅") || !p.invite(ctx, 5).open() {
		t.Fatalf("another one after the first is done: %q", got)
	}

	// An unfinished one is dropped by a round more than a week later.
	h.now = h.now.AddDate(0, 0, 8)
	if err := p.startRound(ctx, "later"); err != nil || p.invite(ctx, 5) != nil {
		t.Fatalf("should have expired: %v", err)
	}
}

func TestGiveGifEdgeCases(t *testing.T) {
	p, h := setup()
	ctx := context.Background()
	h.unreach[6] = true
	p.cmdGive(ctx, &plugin.Call{Msg: &models.Message{}, Args: "6"})
	if !strings.Contains(last(h.replies), "as soon as they do") {
		t.Fatalf("unreachable: %q", last(h.replies))
	}
	h.unreach[6] = false
	p.HandlePrivate(ctx, dm(6, "/start"))
	if len(h.dms[6]) != 1 || !p.invite(ctx, 6).Reachable {
		t.Fatalf("instructions once they start the bot: %+v", h.dms[6])
	}

	// A top player who still has their own GIF to choose just gets that invitation again.
	p.cmdNow(ctx, &plugin.Call{Msg: &models.Message{}, Args: "3"})
	p.cmdGive(ctx, &plugin.Call{Msg: &models.Message{}, Args: "3"})
	if inv := p.invite(ctx, 3); inv.Gift || inv.Rank != 1 || len(h.dms[3]) != 2 {
		t.Fatalf("top player: %+v", inv)
	}
}
