package piccontest

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/go-telegram/bot/models"

	"github.com/dllz/bww-admin-helper-bot/internal/aicheck"
	"github.com/dllz/bww-admin-helper-bot/internal/plugin"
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

type sent struct {
	to      int64 // user, or thread
	id      int
	text    string
	buttons []plugin.Button
	pic     plugin.Picture
}

// fakeHost records what the plugin does. Unused methods panic through the nil Host.
type fakeHost struct {
	plugin.Host
	kv          memKV
	now         time.Time
	nextID      int
	topics      []string
	replies     []string
	posts       []sent
	private     []sent
	edits       []sent
	pictures    []sent
	captions    []sent
	relayed     []*models.Message
	postErr     []error // for the next PostPicture calls
	downloadErr error
	alerts      []sent
	sendErr     error // from Send
	deleted     []int
	deleteErr   error
	replaced    []sent
	onDownload  func()
}

func (h *fakeHost) id() int { h.nextID++; return h.nextID }

func (h *fakeHost) Reply(_ context.Context, _ *models.Message, text string) {
	h.replies = append(h.replies, text)
}
func (h *fakeHost) Post(_ context.Context, thread int, text string, _ ...plugin.Button) error {
	h.posts = append(h.posts, sent{to: int64(thread), text: text})
	return nil
}
func (h *fakeHost) CreateTopic(_ context.Context, name string) (int, error) {
	h.topics = append(h.topics, name)
	return 500 + len(h.topics), nil
}
func (h *fakeHost) PostPicture(_ context.Context, thread int, pic plugin.Picture, caption string, b ...plugin.Button) (int, error) {
	if len(h.postErr) > 0 {
		err := h.postErr[0]
		h.postErr = h.postErr[1:]
		return 0, err
	}
	h.pictures = append(h.pictures, sent{int64(thread), h.id(), caption, b, pic})
	return h.nextID, nil
}
func (h *fakeHost) EditCaption(_ context.Context, id int, caption string, b ...plugin.Button) error {
	h.captions = append(h.captions, sent{id: id, text: caption, buttons: b})
	return nil
}
func (h *fakeHost) DeletePost(_ context.Context, id int) error {
	if h.deleteErr != nil {
		return h.deleteErr
	}
	h.deleted = append(h.deleted, id)
	return nil
}
func (h *fakeHost) ReplacePicture(_ context.Context, id int, pic plugin.Picture, caption string, b ...plugin.Button) error {
	h.replaced = append(h.replaced, sent{0, id, caption, b, pic})
	return nil
}
func (h *fakeHost) Download(context.Context, string) ([]byte, error) {
	if h.onDownload != nil {
		h.onDownload()
	}
	return []byte("picture"), h.downloadErr
}
func (h *fakeHost) ReplyPrivate(_ context.Context, m *models.Message, text string, b ...plugin.Button) (int, error) {
	h.private = append(h.private, sent{to: m.From.ID, id: h.id(), text: text, buttons: b})
	return h.nextID, nil
}
func (h *fakeHost) Edit(_ context.Context, chat int64, id int, text string, b ...plugin.Button) error {
	h.edits = append(h.edits, sent{to: chat, id: id, text: text, buttons: b})
	return nil
}
func (h *fakeHost) Send(_ context.Context, chat int64, _ int, text string, b ...plugin.Button) (int, error) {
	if h.sendErr != nil {
		return 0, h.sendErr
	}
	h.alerts = append(h.alerts, sent{to: chat, id: h.id(), text: text, buttons: b})
	return h.nextID, nil
}
func (h *fakeHost) Relay(_ context.Context, m *models.Message)         { h.relayed = append(h.relayed, m) }
func (h *fakeHost) RelayToTeam(ctx context.Context, m *models.Message) { h.Relay(ctx, m) }
func (h *fakeHost) Show(context.Context, *models.Message)              {}
func (h *fakeHost) BotUsername() string                                { return "wolfbot" }
func (h *fakeHost) Data() plugin.KV                                    { return h.kv }
func (h *fakeHost) Log() *slog.Logger                                  { return slog.New(slog.NewTextHandler(io.Discard, nil)) }
func (h *fakeHost) Now() time.Time                                     { return h.now }

type fakeChecker struct {
	mu     sync.Mutex
	calls  int
	result aicheck.Result
	err    error
}

func (c *fakeChecker) Name() string { return "OpenAI" }
func (c *fakeChecker) Check(context.Context, []byte) (aicheck.Result, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.calls++
	return c.result, c.err
}

var ctx = context.Background()

func setup(t *testing.T) (*Plugin, *fakeHost, *fakeChecker) {
	t.Helper()
	h := &fakeHost{kv: memKV{}, now: time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)}
	c := &fakeChecker{result: aicheck.Result{Detail: "no OpenAI marks"}}
	p := New(c)
	p.Init(h)
	return p, h, c
}

func run(p *Plugin, name, args string) {
	for _, c := range p.Commands() {
		if c.Name == name {
			c.Handle(ctx, &plugin.Call{Msg: &models.Message{Chat: models.Chat{ID: -1009}}, Args: args})
			return
		}
	}
	panic(name)
}

func last[T any](s []T) T { return s[len(s)-1] }

func photo(user int64, id int) *models.Message {
	return &models.Message{ID: id, From: &models.User{ID: user, FirstName: fmt.Sprintf("P%d <x>", user)},
		Chat: models.Chat{ID: user}, Photo: []models.PhotoSize{{FileID: "small"}, {FileID: fmt.Sprintf("pic%d", id)}}}
}

// press presses the button on m whose text contains label.
func press(t *testing.T, p *Plugin, user int64, m sent, label string) string {
	t.Helper()
	for _, b := range m.buttons {
		if strings.Contains(b.Text, label) {
			c := &plugin.Callback{Data: b.Data, UserID: user, MessageID: m.id, ChatID: m.to, Private: m.to == user}
			c.InSupportGroup = !c.Private
			return p.HandleCallback(ctx, c)
		}
	}
	t.Fatalf("no button %q on %+v", label, m)
	return ""
}

func enter(t *testing.T, p *Plugin, h *fakeHost, user int64, id int) {
	t.Helper()
	if !p.HandlePrivate(ctx, photo(user, id)) {
		t.Fatal("the player should have been asked")
	}
	if got := press(t, p, user, last(h.private), "Enter"); got != "You're in!" {
		t.Fatal(got)
	}
}

func TestEntryIsCheckedPostedAndRated(t *testing.T) {
	p, h, checker := setup(t)
	run(p, "startcontest", "Best <wolf>")
	if h.topics[0] != "📸 Best <wolf>" || !strings.Contains(last(h.replies), "@wolfbot") || !strings.Contains(last(h.replies), "sent to OpenAI") {
		t.Fatalf("start: %v %q", h.topics, last(h.replies))
	}
	checker.result = aicheck.Result{Level: aicheck.Likely, Detail: "made with OpenAI (SynthID watermark)"}
	enter(t, p, h, 1, 10)
	if len(h.pictures) != 0 || len(h.relayed) != 0 {
		t.Fatal("not posted before the check, and never relayed")
	}
	p.Process(ctx)
	p.Process(ctx)
	if len(h.pictures) != 1 || checker.calls != 1 {
		t.Fatalf("posted %d times, %d checks", len(h.pictures), checker.calls)
	}
	post := h.pictures[0]
	if post.to != 501 || post.pic.FileID != "pic10" || len(post.buttons) != 6 ||
		!strings.Contains(post.text, "Likely AI") || !strings.Contains(post.text, "P1 &lt;x&gt;") || !strings.Contains(post.text, "Not rated yet") {
		t.Fatalf("post: %+v", post)
	}

	press(t, p, 7, post, "5")
	press(t, p, 8, post, "2")
	press(t, p, 8, post, "4") // changes it
	p.Process(ctx)
	if c := last(h.captions); c.id != post.id || !strings.Contains(c.text, "<b>4.5</b> (2 ratings)") || len(c.buttons) != 6 {
		t.Fatalf("caption: %+v", c)
	}
	if got := press(t, p, 8, post, "4"); got != "Rating removed" {
		t.Fatal(got)
	}
	n := len(h.captions)
	p.Process(ctx)
	p.Process(ctx)
	if len(h.captions) != n+1 || !strings.Contains(last(h.captions).text, "<b>5.0</b> (1 rating)") {
		t.Fatalf("caption: %+v", last(h.captions))
	}
}

func TestOnlyStaffCanRate(t *testing.T) {
	p, h, _ := setup(t)
	run(p, "startcontest", "Wolf")
	enter(t, p, h, 1, 10)
	p.Process(ctx)
	p.HandleCallback(ctx, &plugin.Callback{Data: h.pictures[0].buttons[4].Data, UserID: 1, Private: true})
	for _, bad := range []string{"rate:1:1:6", "rate:1:1:x", "rate:1:99:3", "rate:x", "rate:9:1:3", ""} {
		p.HandleCallback(ctx, &plugin.Callback{Data: bad, UserID: 7, InSupportGroup: true})
	}
	run(p, "contestresults", "")
	if !strings.Contains(last(h.replies), "Not rated yet") {
		t.Fatal(last(h.replies))
	}
}

func TestPictureForTheTeam(t *testing.T) {
	p, h, checker := setup(t)
	if p.HandlePrivate(ctx, photo(1, 9)) {
		t.Fatal("without a contest pictures go to the ticket")
	}
	run(p, "startcontest", "Wolf")
	m := photo(1, 10)
	m.ReplyToMessage = &models.Message{ID: 5}
	p.HandlePrivate(ctx, m)
	press(t, p, 1, last(h.private), "No")
	if len(h.relayed) != 1 || h.relayed[0].ID != 10 || h.relayed[0].From.FirstName != "P1 <x>" || h.relayed[0].ReplyToMessage.ID != 5 {
		t.Fatalf("relayed: %+v", h.relayed)
	}
	press(t, p, 1, last(h.private), "No")
	if got := press(t, p, 1, last(h.private), "Enter"); !strings.Contains(got, "already dealt") || len(h.relayed) != 1 {
		t.Fatal("handled twice", got)
	}

	p.HandlePrivate(ctx, photo(1, 11)) // no answer
	h.now = h.now.Add(9 * time.Minute)
	p.Process(ctx)
	if len(h.relayed) != 1 {
		t.Fatal("too early")
	}
	h.now = h.now.Add(time.Minute)
	p.Process(ctx)
	if len(h.relayed) != 2 || !strings.Contains(last(h.edits).text, "passed your picture on") || checker.calls != 0 {
		t.Fatalf("an unanswered picture must reach the team, unchecked: %d", len(h.relayed))
	}
}

func TestOneEntryPerPlayerAndWithdraw(t *testing.T) {
	p, h, _ := setup(t)
	run(p, "startcontest", "Wolf")
	p.HandlePrivate(ctx, photo(1, 10))
	first := last(h.private)
	enter(t, p, h, 1, 11)
	if got := press(t, p, 1, first, "Enter"); !strings.Contains(got, "already have") {
		t.Fatal(got)
	}
	if p.HandlePrivate(ctx, photo(1, 12)) {
		t.Fatal("later pictures go to the ticket")
	}
	p.Process(ctx)
	confirm := h.edits[0]
	press(t, p, 1, confirm, "Withdraw")
	p.Process(ctx)
	if len(h.deleted) != 1 || h.deleted[0] != h.pictures[0].id {
		t.Fatalf("a withdrawn picture must leave the topic: %v", h.deleted)
	}
	if got := press(t, p, 7, h.pictures[0], "5"); !strings.Contains(got, "any more") {
		t.Fatal(got)
	}
	enter(t, p, h, 1, 13)
	if !strings.Contains(last(h.edits).text, "#2") {
		t.Fatal(last(h.edits).text)
	}
}

func TestWithdrawnDuringTheCheck(t *testing.T) {
	p, h, _ := setup(t)
	run(p, "startcontest", "Wolf")
	enter(t, p, h, 1, 10)
	h.onDownload = func() { press(t, p, 1, h.edits[0], "Withdraw") }
	p.Process(ctx)
	if len(h.pictures) != 0 {
		t.Fatal("a withdrawn picture was posted")
	}
}

func TestFailedChecksCanBeRepeated(t *testing.T) {
	p, h, checker := setup(t)
	run(p, "startcontest", "Wolf")
	checker.err = errors.New("dial tcp: secret detail")
	enter(t, p, h, 1, 10)
	p.Process(ctx)
	post := h.pictures[0]
	if !strings.Contains(post.text, "Not fully checked") || strings.Contains(post.text, "secret") || !last(post.buttons).NewRow {
		t.Fatalf("post: %+v", post)
	}
	checker.err = nil
	press(t, p, 7, post, "again")
	p.Process(ctx)
	p.Process(ctx)
	if c := last(h.captions); !strings.Contains(c.text, "No signs of AI") || len(c.buttons) != 6 || checker.calls != 2 {
		t.Fatalf("caption: %+v", c)
	}

	h.downloadErr = errors.New("down")
	enter(t, p, h, 2, 20)
	p.Process(ctx)
	if !strings.Contains(last(h.pictures).text, "not checked: the picture") {
		t.Fatal(last(h.pictures).text)
	}
}

func TestPostingIsRetried(t *testing.T) {
	p, h, checker := setup(t)
	run(p, "startcontest", "Wolf")
	enter(t, p, h, 1, 10)
	h.postErr = []error{errors.New("telegram is down")}
	p.Process(ctx)
	h.postErr = []error{plugin.ErrTopicGone}
	p.Process(ctx)
	if len(h.pictures) != 1 || h.pictures[0].to != 502 || checker.calls != 1 {
		t.Fatalf("%+v, %d checks", h.pictures, checker.calls)
	}
}

func TestContestEnds(t *testing.T) {
	p, h, _ := setup(t)
	run(p, "startcontest", "7d Wolf")
	if !strings.Contains(last(h.replies), "Monday 28 December 12:00 UTC") {
		t.Fatal(last(h.replies))
	}
	enter(t, p, h, 1, 10)
	enter(t, p, h, 2, 20)
	p.Process(ctx)
	press(t, p, 7, h.pictures[0], "3")
	press(t, p, 7, h.pictures[1], "5")
	p.HandlePrivate(ctx, photo(3, 30))
	late := last(h.private)
	h.now = h.now.AddDate(0, 0, 7)
	if got := press(t, p, 3, late, "Enter"); !strings.Contains(got, "closed") {
		t.Fatal(got)
	}
	p.Process(ctx)
	p.Process(ctx)
	r := last(h.posts)
	if len(h.posts) != 2 || r.to != 501 || !strings.Contains(r.text, "2 pictures") || strings.Index(r.text, "#2") > strings.Index(r.text, "#1") ||
		!strings.Contains(r.text, "https://t.me/c/9/") {
		t.Fatalf("results: %+v", h.posts)
	}
	if len(h.relayed) != 1 || p.HandlePrivate(ctx, photo(4, 40)) {
		t.Fatal("after the end pictures go to tickets")
	}

	run(p, "startcontest", "Second")
	if len(h.topics) != 2 {
		t.Fatalf("second contest: %q", last(h.replies))
	}
	if got := press(t, p, 7, h.pictures[0], "1"); got != "That contest is over." {
		t.Fatal(got)
	}
	run(p, "contestresults", "")
	if !strings.Contains(last(h.replies), "Second</b>: 0 pictures") {
		t.Fatal(last(h.replies))
	}
}

func TestStartAndStop(t *testing.T) {
	p, h, _ := setup(t)
	for _, bad := range []string{"", "7d", "0d Wolf", strings.Repeat("x", 61)} {
		run(p, "startcontest", bad)
		if !strings.Contains(last(h.replies), "Usage") {
			t.Errorf("%q: %q", bad, last(h.replies))
		}
	}
	run(p, "stopcontest", "")
	if !strings.Contains(last(h.replies), "No contest") {
		t.Fatal(last(h.replies))
	}
	run(p, "startcontest", "7 deadly wolves")
	if last(h.topics) != "📸 7 deadly wolves" {
		t.Fatal(h.topics)
	}
	run(p, "startcontest", "Another")
	if !strings.Contains(last(h.replies), "still running") || len(h.topics) != 1 {
		t.Fatal(last(h.replies))
	}
	run(p, "stopcontest", "")
	if !strings.Contains(last(h.replies), "closed") {
		t.Fatal(last(h.replies))
	}
}

func TestPicturesThatCannotBeEntered(t *testing.T) {
	p, h, _ := setup(t)
	run(p, "startcontest", "Wolf")
	album1, album2 := photo(1, 10), photo(1, 11)
	album1.MediaGroupID, album2.MediaGroupID = "a", "a"
	if p.HandlePrivate(ctx, album1) || p.HandlePrivate(ctx, album2) || len(h.private) != 1 || !strings.Contains(h.private[0].text, "album") {
		t.Fatalf("album: %+v", h.private)
	}
	doc := func(mime string, size int64) *models.Message {
		m := photo(1, 12)
		m.Photo, m.Document = nil, &models.Document{FileID: "d", MimeType: mime, FileSize: size}
		return m
	}
	if p.HandlePrivate(ctx, doc("image/heic", 1)) || !strings.Contains(last(h.private).text, "JPG") {
		t.Fatal(last(h.private).text)
	}
	if p.HandlePrivate(ctx, doc("image/png", 21<<20)) || !strings.Contains(last(h.private).text, "20 MB") {
		t.Fatal(last(h.private).text)
	}
	n := len(h.private)
	if p.HandlePrivate(ctx, doc("application/pdf", 1)) || p.HandlePrivate(ctx, doc("image/gif", 1)) || len(h.private) != n {
		t.Fatal("other files are none of the contest's business")
	}
	if !p.HandlePrivate(ctx, doc("image/png", 1)) || strings.Contains(last(h.private).text, "Sent as a <b>file</b>") {
		t.Fatal("a PNG file can be entered")
	}
}

func TestContestInfoForPlayers(t *testing.T) {
	p, h, _ := setup(t)
	m := &models.Message{From: &models.User{ID: 1}, Text: "/contest"}
	if !p.HandlePrivate(ctx, m) || !strings.Contains(last(h.private).text, "no picture contest") {
		t.Fatal("no contest")
	}
	run(p, "startcontest", "Wolf")
	if !p.HandlePrivate(ctx, m) || !strings.Contains(last(h.private).text, "Wolf") {
		t.Fatal(last(h.private).text)
	}
	m.Text = "hello"
	if p.HandlePrivate(ctx, m) {
		t.Fatal("ordinary messages must be relayed")
	}
}

func TestCaptionFitsTelegramsLimit(t *testing.T) {
	long := strings.Repeat("x", 2000)
	c := &Contest{Title: strings.Repeat("t", maxTitle)}
	e := &Entry{From: models.User{ID: 1234567890, FirstName: long}, Caption: truncate(long, maxCaption),
		Checks: []aicheck.Result{{Checker: "OpenAI", Detail: long}, {Checker: "Google", Err: long}, {Checker: "Sightengine", Err: long}, {Checker: "File", Detail: long}}}
	text, _ := view(c, []*Entry{e}, 0)
	if n := len([]rune(text)); n > 1024 {
		t.Fatalf("%d characters", n)
	}
}

func TestContestEndsWithSpecial(t *testing.T) {
	p, h, _ := setup(t)
	run(p, "startcontest", "#3 Holiday Pictures")
	if !strings.Contains(last(h.replies), "events plugin") {
		t.Fatal(last(h.replies))
	}
	start, on := h.now.Add(74*time.Hour), true
	p.FollowSpecials(func(_ context.Context, n int) (string, time.Time, bool) { return "Snow <3", start, on && n == 3 })
	run(p, "startcontest", "#4 Holiday Pictures")
	if !strings.Contains(last(h.replies), "no special #4") || len(h.topics) != 0 {
		t.Fatal(last(h.replies))
	}
	run(p, "startcontest", "#3 Holiday Pictures")
	if last(h.topics) != "📸 Holiday Pictures" || !strings.Contains(last(h.replies), "Thursday 24 December 14:00 UTC, when the special <b>Snow &lt;3</b> starts") {
		t.Fatal(last(h.replies))
	}
	p.Process(ctx)
	posts := len(h.posts)

	start = start.Add(24 * time.Hour)
	h.now = h.now.Add(75 * time.Hour) // past the old start, before the new one
	p.Process(ctx)
	p.Process(ctx)
	if len(h.posts) != posts+1 || !strings.Contains(last(h.posts).text, "Friday 25 December 14:00") || p.contest(ctx).Closed {
		t.Fatalf("not moved: %+v", last(h.posts))
	}
	h.now = start
	p.Process(ctx)
	if !p.contest(ctx).Closed || !strings.Contains(last(h.posts).text, "contest is closed") {
		t.Fatal("still open when the special started")
	}
	run(p, "startcontest", "#3 Late")
	if !strings.Contains(last(h.replies), "already started") {
		t.Fatal(last(h.replies))
	}
}

func TestChangeTheEnd(t *testing.T) {
	p, h, _ := setup(t)
	start, on := h.now.Add(48*time.Hour), true
	p.FollowSpecials(func(context.Context, int) (string, time.Time, bool) { return "Snow", start, on })
	run(p, "contestends", "#3")
	if !strings.Contains(last(h.replies), "No contest") {
		t.Fatal(last(h.replies))
	}
	run(p, "startcontest", "Wolf")
	for _, bad := range []string{"", "soon", "0d", "4d extra"} {
		run(p, "contestends", bad)
		if !strings.Contains(last(h.replies), "Usage") {
			t.Fatalf("%q: %s", bad, last(h.replies))
		}
	}
	run(p, "contestends", "#3")
	if !p.contest(ctx).Ends.Equal(start) || !strings.Contains(last(h.replies), "when the special") {
		t.Fatal(last(h.replies))
	}
	on = false // cancelled: the end stays
	p.Process(ctx)
	p.Process(ctx)
	if c := p.contest(ctx); !c.Ends.Equal(start) || c.Special != 0 || !strings.Contains(last(h.posts).text, "isn't on any more") || len(h.posts) != 2 {
		t.Fatalf("%+v %+v", c, h.posts)
	}
	run(p, "contestends", "4d")
	if !p.contest(ctx).Ends.Equal(h.now.AddDate(0, 0, 4)) {
		t.Fatal(last(h.replies))
	}
	run(p, "contestends", "off")
	if !p.contest(ctx).Ends.IsZero() {
		t.Fatal(last(h.replies))
	}
}

func TestAtMostThreePictures(t *testing.T) {
	p, h, _ := setup(t)
	run(p, "startcontest", "Wolf")
	for i := 1; i <= maxEntered; i++ {
		enter(t, p, h, 1, 10+i)
		in := last(h.edits)
		if i == maxEntered-1 && !strings.Contains(in.text, "once more") || i == maxEntered && !strings.Contains(in.text, "last one") {
			t.Fatalf("%d: %s", i, in.text)
		}
		if got := press(t, p, 1, in, "Withdraw"); got != "Withdrawn" {
			t.Fatal(got)
		}
	}
	if s := last(h.edits).text; !strings.Contains(s, "can't enter another") {
		t.Fatal(s)
	}
	if p.HandlePrivate(ctx, photo(1, 30)) || !strings.Contains(last(h.private).text, "already entered 3 pictures") {
		t.Fatal("the fourth must go to the team, with the reason: " + last(h.private).text)
	}
	enter(t, p, h, 2, 40) // others still can
	p.Process(ctx)
	run(p, "stopcontest", "")
	run(p, "startcontest", "Next")
	enter(t, p, h, 1, 50) // a new contest starts from zero
}
