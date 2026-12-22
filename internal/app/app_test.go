package app

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/go-telegram/bot"
	"github.com/go-telegram/bot/models"

	"github.com/dllz/bww-admin-helper-bot/internal/bww"
	"github.com/dllz/bww-admin-helper-bot/internal/config"
	"github.com/dllz/bww-admin-helper-bot/internal/store"
)

const support = int64(-1009)

// fakeTG records calls. copyErr / sendErr let a test inject failures for the next call(s).
type fakeTG struct {
	mu        sync.Mutex
	nextID    int
	threads   int
	copies    []*bot.CopyMessageParams
	sends     []*bot.SendMessageParams
	edits     []*bot.EditMessageTextParams
	captions  []*bot.EditMessageCaptionParams
	media     []*bot.EditMessageMediaParams
	delErr    error
	topics    []*bot.CreateForumTopicParams
	closed    []int
	reopened  []int
	pins      []int
	copyErr   []error
	reopenEr  error
	nonAdmins map[int64]bool

	// For scan tests: when forum is set, only these thread IDs are topics.
	forum     map[int]string
	badAnswer bool // SendMessage into a topic returns a message without topic info
	deleted   []int
	actions   int
	// For cleanup tests: messages the bot "owns", by ID -> text.
	own        map[int]string
	markupEdit int
	answers    []*bot.AnswerCallbackQueryParams
	inline     []*bot.AnswerInlineQueryParams
	outsiders  map[int64]bool // not in the support group
	lookups    int
	photos     []*bot.SendPhotoParams
	documents  []*bot.SendDocumentParams
	pictureErr error
	filePath   string // what GetFile answers
	fileServer string
	canPost    bool                 // the bot may post in the channel
	oldServer  bool                 // doesn't know <tg-time>
	chat       *models.ChatFullInfo // what GetChat answers
	menus      []any                // chats that got or lost a command menu
	unpins     []int
	admins     map[int64][]int64 // chat -> its Telegram admins
}

func (f *fakeTG) SendPhoto(_ context.Context, p *bot.SendPhotoParams) (*models.Message, error) {
	if f.pictureErr != nil {
		return nil, f.pictureErr
	}
	f.photos = append(f.photos, p)
	return &models.Message{ID: f.id()}, nil
}

func (f *fakeTG) SendDocument(_ context.Context, p *bot.SendDocumentParams) (*models.Message, error) {
	f.documents = append(f.documents, p)
	return &models.Message{ID: f.id()}, nil
}

func (f *fakeTG) GetFile(_ context.Context, p *bot.GetFileParams) (*models.File, error) {
	return &models.File{FileID: p.FileID, FilePath: f.filePath}, nil
}

func (f *fakeTG) FileDownloadLink(file *models.File) string {
	return f.fileServer + "/file/botSECRET/" + file.FilePath
}

func (f *fakeTG) AnswerInlineQuery(_ context.Context, p *bot.AnswerInlineQueryParams) (bool, error) {
	f.inline = append(f.inline, p)
	return true, nil
}

func (f *fakeTG) AnswerCallbackQuery(_ context.Context, p *bot.AnswerCallbackQueryParams) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.answers = append(f.answers, p)
	return true, nil
}

func (f *fakeTG) EditMessageReplyMarkup(_ context.Context, p *bot.EditMessageReplyMarkupParams) (*models.Message, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.markupEdit++
	text, ok := f.own[p.MessageID]
	if !ok {
		return nil, fmt.Errorf("%w, Bad Request: message can't be edited", bot.ErrorBadRequest)
	}
	return &models.Message{ID: p.MessageID, Text: text}, nil
}

func (f *fakeTG) ID() int64 { return 1 }

func (f *fakeTG) SetMyCommands(_ context.Context, p *bot.SetMyCommandsParams) (bool, error) {
	f.menus = append(f.menus, p.Scope.(*models.BotCommandScopeChat).ChatID)
	return true, nil
}

func (f *fakeTG) DeleteMyCommands(_ context.Context, p *bot.DeleteMyCommandsParams) (bool, error) {
	f.menus = append(f.menus, "deleted")
	return true, nil
}

func (f *fakeTG) GetChat(_ context.Context, p *bot.GetChatParams) (*models.ChatFullInfo, error) {
	if f.chat == nil {
		return nil, fmt.Errorf("%w, Bad Request: chat not found", bot.ErrorBadRequest)
	}
	return f.chat, nil
}

func (f *fakeTG) id() int { f.nextID++; return 1000 + f.nextID }

func (f *fakeTG) SendMessage(_ context.Context, p *bot.SendMessageParams) (*models.Message, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.oldServer && strings.Contains(p.Text, "tg-time") {
		return nil, fmt.Errorf("%w, Bad Request: can't parse entities: Unsupported start tag \"tg-time\"", bot.ErrorBadRequest)
	}
	if f.forum != nil && p.MessageThreadID != 0 {
		name, ok := f.forum[p.MessageThreadID]
		if !ok {
			return nil, fmt.Errorf("%w, Bad Request: message thread not found", bot.ErrorBadRequest)
		}
		f.sends = append(f.sends, p)
		if f.badAnswer {
			return &models.Message{ID: f.id()}, nil
		}
		return &models.Message{ID: f.id(), IsTopicMessage: true, MessageThreadID: p.MessageThreadID,
			ReplyToMessage: &models.Message{ID: p.MessageThreadID, ForumTopicCreated: &models.ForumTopicCreated{Name: name}}}, nil
	}
	f.sends = append(f.sends, p)
	return &models.Message{ID: f.id(), Text: p.Text, Entities: p.Entities}, nil
}

func (f *fakeTG) SendChatAction(_ context.Context, p *bot.SendChatActionParams) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.actions++
	if f.forum != nil {
		if _, ok := f.forum[p.MessageThreadID]; !ok {
			return false, fmt.Errorf("%w, Bad Request: message thread not found", bot.ErrorBadRequest)
		}
	}
	return true, nil
}

func (f *fakeTG) DeleteMessage(_ context.Context, p *bot.DeleteMessageParams) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.delErr != nil && p.ChatID != support {
		return false, f.delErr
	}
	f.deleted = append(f.deleted, p.MessageID)
	return true, nil
}

func (f *fakeTG) CopyMessage(_ context.Context, p *bot.CopyMessageParams) (*models.MessageID, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.copies = append(f.copies, p)
	if len(f.copyErr) > 0 {
		err := f.copyErr[0]
		f.copyErr = f.copyErr[1:]
		if err != nil {
			return nil, err
		}
	}
	return &models.MessageID{ID: f.id()}, nil
}

func (f *fakeTG) EditMessageText(_ context.Context, p *bot.EditMessageTextParams) (*models.Message, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.edits = append(f.edits, p)
	return &models.Message{ID: p.MessageID, Text: p.Text, Entities: p.Entities}, nil
}

func (f *fakeTG) EditMessageCaption(_ context.Context, p *bot.EditMessageCaptionParams) (*models.Message, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.captions = append(f.captions, p)
	return &models.Message{}, nil
}

func (f *fakeTG) EditMessageMedia(_ context.Context, p *bot.EditMessageMediaParams) (*models.Message, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.media = append(f.media, p)
	return &models.Message{}, nil
}

func (f *fakeTG) CreateForumTopic(_ context.Context, p *bot.CreateForumTopicParams) (*models.ForumTopic, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.topics = append(f.topics, p)
	f.threads++
	return &models.ForumTopic{MessageThreadID: 100 + f.threads, Name: p.Name}, nil
}

func (f *fakeTG) CloseForumTopic(_ context.Context, p *bot.CloseForumTopicParams) (bool, error) {
	f.closed = append(f.closed, p.MessageThreadID)
	return true, nil
}

func (f *fakeTG) ReopenForumTopic(_ context.Context, p *bot.ReopenForumTopicParams) (bool, error) {
	f.reopened = append(f.reopened, p.MessageThreadID)
	return f.reopenEr == nil, f.reopenEr
}

func (f *fakeTG) PinChatMessage(_ context.Context, p *bot.PinChatMessageParams) (bool, error) {
	f.pins = append(f.pins, p.MessageID)
	return true, nil
}

func (f *fakeTG) UnpinChatMessage(_ context.Context, p *bot.UnpinChatMessageParams) (bool, error) {
	f.unpins = append(f.unpins, p.MessageID)
	return true, nil
}

func (f *fakeTG) GetChatAdministrators(_ context.Context, p *bot.GetChatAdministratorsParams) ([]models.ChatMember, error) {
	var out []models.ChatMember
	for _, id := range f.admins[p.ChatID.(int64)] {
		out = append(out, models.ChatMember{Administrator: &models.ChatMemberAdministrator{User: models.User{ID: id, IsBot: id == 1}}})
	}
	return out, nil
}

func (f *fakeTG) GetChatMember(_ context.Context, p *bot.GetChatMemberParams) (*models.ChatMember, error) {
	f.lookups++
	if f.outsiders[p.UserID] {
		return &models.ChatMember{Type: models.ChatMemberTypeLeft, Left: &models.ChatMemberLeft{}}, nil
	}
	if f.nonAdmins[p.UserID] {
		return &models.ChatMember{Type: models.ChatMemberTypeMember, Member: &models.ChatMemberMember{}}, nil
	}
	return &models.ChatMember{Type: models.ChatMemberTypeAdministrator, Administrator: &models.ChatMemberAdministrator{CanPostMessages: f.canPost}}, nil
}

func (f *fakeTG) lastSend() string {
	if len(f.sends) == 0 {
		return ""
	}
	return f.sends[len(f.sends)-1].Text
}

// fakeStats returns canned data or err.
type fakeStats struct {
	err     error
	summary *bww.Summary
	calls   int
	noGames bool
}

func (s *fakeStats) PlayerSummary(context.Context, int64, int64) (*bww.Summary, error) {
	s.calls++
	return s.summary, s.err
}
func (s *fakeStats) PlayerStats(context.Context, int64) (*bww.PlayerStats, error) {
	if s.err != nil {
		return nil, s.err
	}
	if s.noGames {
		return nil, nil
	}
	return &bww.PlayerStats{GamesPlayed: 7}, nil
}
func (s *fakeStats) Player(context.Context, int64) (*bww.Player, error) { return nil, s.err }
func (s *fakeStats) Group(context.Context, int64) (*bww.Group, error) {
	if s.err != nil {
		return nil, s.err
	}
	return &bww.Group{Name: "Wolves"}, nil
}
func (s *fakeStats) GamesPlayed(context.Context, int64) (int64, bool, error) {
	return 5, s.err == nil, s.err
}
func (s *fakeStats) GamesSince(context.Context, int64, time.Time) (*bww.GroupGames, error) {
	return &bww.GroupGames{}, s.err
}
func (s *fakeStats) LiveGame(context.Context, int64) (*bww.LiveGame, error) { return nil, s.err }

type env struct {
	app   *App
	tg    *fakeTG
	st    *store.Store
	stats *fakeStats
}

func newEnv(t *testing.T, withStats bool) *env {
	t.Helper()
	st, err := store.Open(context.Background(), filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	tg := &fakeTG{}
	cfg := config.Config{SupportChatID: support, NotePrefix: "//"}
	e := &env{tg: tg, st: st}
	var stats Stats
	if withStats {
		e.stats = &fakeStats{summary: &bww.Summary{Stats: &bww.PlayerStats{GamesPlayed: 3,
			PreviousActivity: &bww.Activity{Games: 2, Minutes: 30}}, TopKnown: true, TopRank: 1, TopGames: 2}}
		stats = e.stats
	}
	e.app = New(tg, st, stats, cfg, "helperbot", slog.New(slog.NewTextHandler(io.Discard, nil)))
	e.app.background = func(f func()) { f() }
	if err := st.SetSetting(context.Background(), keyWerewolfGroup, "-1001"); err != nil {
		t.Fatal(err)
	}
	if err := e.app.LoadSettings(context.Background()); err != nil {
		t.Fatal(err)
	}
	return e
}

func (e *env) handle(m *models.Message) {
	e.app.Handle(context.Background(), nil, &models.Update{Message: m})
}

var ann = &models.User{ID: 42, FirstName: "Ann", Username: "ann_w", LanguageCode: "en"}
var staffer = &models.User{ID: 7, FirstName: "Mod"}

func dm(id int, text string) *models.Message {
	return &models.Message{ID: id, From: ann, Chat: models.Chat{ID: ann.ID, Type: models.ChatTypePrivate}, Text: text}
}

func inTopic(thread, id int, text string) *models.Message {
	return &models.Message{ID: id, From: staffer, Chat: models.Chat{ID: support, Type: models.ChatTypeSupergroup},
		IsTopicMessage: true, MessageThreadID: thread, Text: text}
}

func inGeneral(id int, text string) *models.Message {
	return &models.Message{ID: id, From: staffer, Chat: models.Chat{ID: support, Type: models.ChatTypeSupergroup}, Text: text}
}

func ticket(t *testing.T, e *env) *store.Ticket {
	t.Helper()
	tk, err := e.st.TicketByUser(context.Background(), ann.ID)
	if err != nil || tk == nil {
		t.Fatalf("no ticket: %v", err)
	}
	return tk
}

func TestFirstMessageOpensTopicWithPinnedCard(t *testing.T) {
	e := newEnv(t, true)
	e.handle(dm(10, "help me"))

	if len(e.tg.topics) != 1 || !strings.Contains(e.tg.topics[0].Name, "Ann · 42") {
		t.Fatalf("topic: %+v", e.tg.topics)
	}
	tk := ticket(t, e)
	if tk.ThreadID != 101 || tk.CardMsgID == 0 || len(e.tg.pins) != 1 || e.tg.pins[0] != tk.CardMsgID {
		t.Fatalf("card not pinned: %+v pins=%v", tk, e.tg.pins)
	}
	card := e.tg.sends[0].Text
	if !strings.Contains(card, "<code>42</code>") || !strings.Contains(card, "Loading") {
		t.Fatalf("initial card: %s", card)
	}
	if len(e.tg.edits) != 1 || !strings.Contains(e.tg.edits[0].Text, "Top player last week: <b>#1</b>") ||
		!strings.Contains(e.tg.edits[0].Text, "2 games</b> (30m)") {
		t.Fatalf("card refresh: %+v", e.tg.edits)
	}
	if c := e.tg.copies[0]; c.ChatID != support || c.MessageThreadID != 101 || c.FromChatID != ann.ID {
		t.Fatalf("copy: %+v", c)
	}
	e.handle(dm(11, "again"))
	if len(e.tg.topics) != 1 {
		t.Fatal("second message must reuse the topic")
	}
}

func TestAPIDownNeverBlocksRelay(t *testing.T) {
	e := newEnv(t, true)
	e.stats.err = fmt.Errorf("%w: boom", bww.ErrUnavailable)
	e.stats.summary = nil
	e.handle(dm(10, "hello"))
	if len(e.tg.copies) != 1 {
		t.Fatal("message not relayed while API down")
	}
	if !strings.Contains(e.tg.edits[0].Text, "unavailable") || !strings.Contains(e.tg.edits[0].Text, "<code>42</code>") {
		t.Fatalf("card should fall back to ID: %s", e.tg.edits[0].Text)
	}
	e.handle(inTopic(101, 500, "/refresh"))
	if !strings.Contains(e.tg.lastSend(), "unavailable") {
		t.Fatalf("refresh reply: %s", e.tg.lastSend())
	}
	e.handle(inGeneral(501, "/groupstats"))
	if e.tg.lastSend() != statsDown {
		t.Fatalf("stats command reply: %s", e.tg.lastSend())
	}
}

func TestStatsDisabled(t *testing.T) {
	e := newEnv(t, false)
	e.handle(dm(10, "hello"))
	if strings.Contains(e.tg.sends[0].Text, "Black Werewolf") || len(e.tg.edits) != 0 {
		t.Fatal("no stats section or refresh expected when stats are off")
	}
}

func TestStaffReplyAndReplyMapping(t *testing.T) {
	e := newEnv(t, false)
	e.handle(dm(10, "q"))
	userCopy := e.tg.copies[0]
	_ = userCopy
	topicMsgOfQ, _ := e.st.TopicMsgFor(context.Background(), ann.ID, 10)

	r := inTopic(101, 600, "answer")
	r.ReplyToMessage = &models.Message{ID: topicMsgOfQ}
	e.handle(r)
	c := e.tg.copies[1]
	if c.ChatID != ann.ID || c.ReplyParameters == nil || c.ReplyParameters.MessageID != 10 {
		t.Fatalf("staff copy: %+v", c)
	}
	_, botMsgInDM, _ := e.st.UserMsgFor(context.Background(), 600)

	u := dm(12, "thanks")
	u.ReplyToMessage = &models.Message{ID: botMsgInDM}
	e.handle(u)
	if c := e.tg.copies[2]; c.ReplyParameters == nil || c.ReplyParameters.MessageID != 600 {
		t.Fatalf("user reply should target staff message: %+v", c)
	}
}

func TestNotesAndCommandsNotRelayed(t *testing.T) {
	e := newEnv(t, false)
	e.handle(dm(10, "q"))
	e.handle(inTopic(101, 600, "// he did this last week too"))
	e.handle(inTopic(101, 601, "/unknowncmd"))
	e.handle(inTopic(101, 602, "/stats@otherbot"))
	if len(e.tg.copies) != 1 {
		t.Fatalf("notes/commands leaked to user: %d copies", len(e.tg.copies))
	}
}

func TestEditSync(t *testing.T) {
	e := newEnv(t, false)
	e.handle(dm(10, "typo"))
	target, _ := e.st.TopicMsgFor(context.Background(), ann.ID, 10)
	e.app.Handle(context.Background(), nil, &models.Update{EditedMessage: dm(10, "fixed")})
	if len(e.tg.edits) != 1 || e.tg.edits[0].MessageID != target || e.tg.edits[0].ChatID != support {
		t.Fatalf("user edit: %+v", e.tg.edits)
	}

	e.handle(inTopic(101, 600, "answr"))
	_, dmMsg, _ := e.st.UserMsgFor(context.Background(), 600)
	e.app.Handle(context.Background(), nil, &models.Update{EditedMessage: inTopic(101, 600, "answer")})
	if len(e.tg.edits) != 2 || e.tg.edits[1].ChatID != ann.ID || e.tg.edits[1].MessageID != dmMsg {
		t.Fatalf("staff edit: %+v", e.tg.edits)
	}

	cap := inTopic(101, 601, "")
	cap.Photo = []models.PhotoSize{{FileID: "x"}}
	e.handle(cap)
	cap.Caption = "new caption"
	cap.Photo = []models.PhotoSize{{FileID: "small"}, {FileID: "big"}}
	e.app.Handle(context.Background(), nil, &models.Update{EditedMessage: cap})
	ph, ok := lastMedia(e).(*models.InputMediaPhoto)
	if !ok || ph.Media != "big" || ph.Caption != "new caption" {
		t.Fatalf("photo/caption edit: %+v", e.tg.media)
	}

	voice := inTopic(101, 602, "")
	voice.Voice = &models.Voice{FileID: "v"}
	e.handle(voice)
	voice.Caption = "voice caption"
	e.app.Handle(context.Background(), nil, &models.Update{EditedMessage: voice})
	if len(e.tg.captions) != 1 || e.tg.captions[0].Caption != "voice caption" {
		t.Fatalf("caption-only edit: %+v", e.tg.captions)
	}
}

func lastMedia(e *env) models.InputMedia {
	if len(e.tg.media) == 0 {
		return nil
	}
	return e.tg.media[len(e.tg.media)-1].Media
}

func TestDeleteCommand(t *testing.T) {
	e := newEnv(t, false)
	ctx := context.Background()
	e.handle(dm(10, "q"))
	e.handle(inTopic(101, 600, "oops, wrong person"))
	_, dmMsg, _ := e.st.UserMsgFor(ctx, 600)

	del := inTopic(101, 601, "/delete")
	del.ReplyToMessage = &models.Message{ID: 600}
	e.handle(del)
	if fmt.Sprint(e.tg.deleted) != fmt.Sprint([]int{dmMsg, 600, 601}) {
		t.Fatalf("deleted: %v (want user copy %d, then 600 and 601)", e.tg.deleted, dmMsg)
	}

	e.handle(inTopic(101, 602, "/delete"))
	if !strings.Contains(e.tg.lastSend(), "Reply to the message") {
		t.Fatalf("no reply: %s", e.tg.lastSend())
	}

	e.handle(inTopic(101, 603, "too old"))
	e.tg.delErr = fmt.Errorf("%w, Bad Request: message can't be deleted", bot.ErrorBadRequest)
	e.tg.deleted = nil
	old := inTopic(101, 604, "/del")
	old.ReplyToMessage = &models.Message{ID: 603}
	e.handle(old)
	if len(e.tg.deleted) != 0 || !strings.Contains(e.tg.lastSend(), "48 hours") {
		t.Fatalf("failed user-side delete must keep the topic copy: %v %s", e.tg.deleted, e.tg.lastSend())
	}
}

func TestMakePrivate(t *testing.T) {
	e := newEnv(t, false)
	ctx := context.Background()
	e.handle(dm(10, "q"))
	e.handle(inTopic(101, 600, "meant for the team"))
	_, dmMsg, _ := e.st.UserMsgFor(ctx, 600)

	mp := inTopic(101, 601, "/makeprivate")
	mp.ReplyToMessage = &models.Message{ID: 600}
	e.handle(mp)
	if fmt.Sprint(e.tg.deleted) != fmt.Sprint([]int{dmMsg, 601}) {
		t.Fatalf("deleted: %v (want only the user's copy %d and the command)", e.tg.deleted, dmMsg)
	}
	last := e.tg.sends[len(e.tg.sends)-1]
	if !strings.Contains(last.Text, "Made private") || last.ReplyParameters == nil || last.ReplyParameters.MessageID != 600 {
		t.Fatalf("confirmation: %+v", last)
	}
	if uid, _, _ := e.st.UserMsgFor(ctx, 600); uid != 0 {
		t.Fatal("still linked: edits would reach the deleted message")
	}
	e.handle(mp)
	if !strings.Contains(e.tg.lastSend(), "already private") {
		t.Fatalf("second time: %s", e.tg.lastSend())
	}

	d := inTopic(101, 602, "/d")
	e.handle(d)
	if !strings.Contains(e.tg.lastSend(), "/d") || len(e.tg.copies) != 2 {
		t.Fatalf("/d must be a command, never relayed: %s, %d copies", e.tg.lastSend(), len(e.tg.copies))
	}
}

func TestBotMessagesShownInTicket(t *testing.T) {
	e := newEnv(t, true)
	e.app.set.autoReply = "We'll get back to you."
	e.handle(dm(10, "q"))
	auto, shown := e.tg.sends[len(e.tg.sends)-1], e.tg.edits[len(e.tg.edits)-1]
	if auto.ChatID != ann.ID || shown.ChatID != support || !strings.HasPrefix(shown.Text, "q\n\n🤖 Auto-reply") ||
		!strings.Contains(shown.Text, "get back to you") {
		t.Fatalf("auto-reply not shown in ticket: %+v / %+v", auto, shown)
	}

	e.handle(dm(11, "/start"))
	note := e.tg.sends[len(e.tg.sends)-1]
	if note.MessageThreadID != 101 || !strings.Contains(note.Text, "/start") {
		t.Fatalf("greeting not shown in ticket: %+v", note)
	}

	e.handle(dm(12, "/stats"))
	shown = e.tg.edits[len(e.tg.edits)-1]
	if !strings.HasPrefix(shown.Text, note.Text+"\n\n🤖 The user sent /stats") || !strings.Contains(shown.Text, "Games") {
		t.Fatalf("stats answer not shown in ticket: %+v", shown)
	}

	// staff can reply to the copy: the reply goes to the bot's message in the user's chat
	r := inTopic(101, 700, "see above")
	r.ReplyToMessage = &models.Message{ID: shown.MessageID}
	e.handle(r)
	if c := e.tg.copies[len(e.tg.copies)-1]; c.ReplyParameters == nil {
		t.Fatalf("reply to a bot message copy not mapped: %+v", c)
	}
}

func TestCloseAndReopen(t *testing.T) {
	e := newEnv(t, false)
	e.handle(dm(10, "q"))
	e.handle(inTopic(101, 600, "/close"))
	if !ticket(t, e).Closed || len(e.tg.closed) != 1 {
		t.Fatal("not closed")
	}
	e.handle(dm(11, "one more thing"))
	if ticket(t, e).Closed || len(e.tg.reopened) != 1 || len(e.tg.topics) != 1 {
		t.Fatalf("not reopened in place: reopened=%v topics=%d", e.tg.reopened, len(e.tg.topics))
	}
}

func TestClosedByHandInTelegramUI(t *testing.T) {
	e := newEnv(t, false)
	e.handle(dm(10, "q"))
	svc := inTopic(101, 600, "")
	svc.ForumTopicClosed = &models.ForumTopicClosed{}
	e.handle(svc)
	if !ticket(t, e).Closed {
		t.Fatal("service message should close the ticket")
	}
}

func TestDeletedTopicIsRecreated(t *testing.T) {
	e := newEnv(t, false)
	e.handle(dm(10, "q"))
	e.tg.copyErr = []error{fmt.Errorf("%w, Bad Request: message thread not found", bot.ErrorBadRequest)}
	e.handle(dm(11, "hello?"))
	if len(e.tg.topics) != 2 || ticket(t, e).ThreadID != 102 {
		t.Fatalf("topic not recreated: %d topics", len(e.tg.topics))
	}
	if id, _ := e.st.TopicMsgFor(context.Background(), ann.ID, 11); id == 0 {
		t.Fatal("retried message not linked")
	}
}

func TestReopenFailureCreatesNewTopic(t *testing.T) {
	e := newEnv(t, false)
	e.handle(dm(10, "q"))
	e.handle(inTopic(101, 600, "/close"))
	e.tg.reopenEr = fmt.Errorf("%w, Bad Request: TOPIC_ID_INVALID", bot.ErrorBadRequest)
	e.handle(dm(11, "back"))
	if len(e.tg.topics) != 2 || ticket(t, e).Closed {
		t.Fatal("expected a fresh topic")
	}
}

func TestBanInTopicAndByIDInGeneral(t *testing.T) {
	e := newEnv(t, false)
	e.handle(dm(10, "spam"))
	e.handle(inTopic(101, 600, "/ban spamming"))
	e.handle(dm(11, "more spam"))
	if len(e.tg.copies) != 1 {
		t.Fatal("banned user's message was relayed")
	}
	e.app.Handle(context.Background(), nil, &models.Update{EditedMessage: dm(10, "edited spam")})
	if len(e.tg.edits) != 0 {
		t.Fatal("banned user's edit was synced")
	}

	e.handle(inGeneral(601, "/unban 42"))
	if !strings.Contains(e.tg.lastSend(), "Unbanned") {
		t.Fatalf("unban reply: %s", e.tg.lastSend())
	}
	e.handle(dm(12, "sorry"))
	if len(e.tg.copies) != 2 {
		t.Fatal("unbanned user's message not relayed")
	}

	// a user who never wrote to the bot
	e.handle(inGeneral(602, "/ban 999 known troll"))
	if b, _ := e.st.GetBan(context.Background(), 999); b == nil || b.Reason != "known troll" {
		t.Fatalf("ban by id: %+v", b)
	}
	e.handle(inGeneral(603, "/unban 999"))
	if b, _ := e.st.GetBan(context.Background(), 999); b != nil {
		t.Fatal("unban by id without a ticket failed")
	}
	e.handle(inGeneral(604, "/unban 999"))
	if !strings.Contains(e.tg.lastSend(), "wasn't banned") {
		t.Fatalf("second unban: %s", e.tg.lastSend())
	}
	e.handle(inGeneral(605, "/ban"))
	if !strings.Contains(e.tg.lastSend(), "Usage") {
		t.Fatalf("ban without id in General: %s", e.tg.lastSend())
	}
}

func TestBlockedUserReported(t *testing.T) {
	e := newEnv(t, false)
	e.handle(dm(10, "q"))
	e.tg.copyErr = []error{fmt.Errorf("%w, bot was blocked by the user", bot.ErrorForbidden)}
	e.handle(inTopic(101, 600, "hi"))
	if !strings.Contains(e.tg.lastSend(), "blocked") {
		t.Fatalf("expected blocked notice, got %q", e.tg.lastSend())
	}
}

func TestStatsInTicketTopicTargetsUser(t *testing.T) {
	e := newEnv(t, true)
	e.handle(dm(10, "q"))
	e.handle(inTopic(101, 600, "/stats"))
	if !strings.Contains(e.tg.lastSend(), "Games: <b>7</b>") || !strings.Contains(e.tg.lastSend(), "Ann") {
		t.Fatalf("stats reply: %s", e.tg.lastSend())
	}
}

func TestStatsInOtherGroupUsesThatGroup(t *testing.T) {
	e := newEnv(t, true)
	m := &models.Message{ID: 5, From: ann, Chat: models.Chat{ID: -2002, Type: models.ChatTypeSupergroup}, Text: "/groupstats@helperbot"}
	e.handle(m)
	if !strings.Contains(e.tg.lastSend(), "Wolves") || !strings.Contains(e.tg.lastSend(), "Games played: <b>5</b>") {
		t.Fatalf("groupstats: %s", e.tg.lastSend())
	}
	e.handle(&models.Message{ID: 6, From: ann, Chat: models.Chat{ID: -2002, Type: models.ChatTypeSupergroup}, Text: "hello"})
	if len(e.tg.sends) != 1 {
		t.Fatal("bot must ignore normal chatter in groups")
	}
}

func TestCommandParsing(t *testing.T) {
	cases := []struct {
		in, name, args string
		ok             bool
	}{
		{"/ban 1 spam", "ban", "1 spam", true},
		{"/BAN@HelperBot", "ban", "", true},
		{"/ban@other", "", "", false},
		{"hello", "", "", false},
	}
	for _, c := range cases {
		n, a, ok := command(c.in, "helperbot")
		if n != c.name || a != c.args || ok != c.ok {
			t.Errorf("%q: got %q %q %v", c.in, n, a, ok)
		}
	}
	if !errors.Is(fmt.Errorf("%w, x", bot.ErrorForbidden), bot.ErrorForbidden) {
		t.Fatal("sanity")
	}
	if n := topicName(strings.Repeat("é", 300), 123); len([]rune(n)) > topicNameMax || !strings.HasSuffix(n, "123") {
		t.Fatalf("topic name: %d runes", len([]rune(n)))
	}
}
