package app

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/go-telegram/bot"
	"github.com/go-telegram/bot/models"

	"github.com/dllz/bww-admin-helper-bot/internal/plugins/events"
	"github.com/dllz/bww-admin-helper-bot/internal/plugins/piccontest"
	"github.com/dllz/bww-admin-helper-bot/internal/plugins/topgifs"
)

const gifHash = "CgADBAADXgADUTNMUuHiHcI7QL00Ag"

// processEnv has Ann's ticket in topic 101 with an old message (10) from before the plugins were there.
func processEnv(t *testing.T, old *models.Message) (e *env, inTicket *models.Message) {
	t.Helper()
	e = newEnv(t, false)
	e.app.now = func() time.Time { return time.Date(2026, 12, 21, 10, 0, 0, 0, time.UTC) }
	e.handle(old)
	if err := e.app.EnablePlugins(topgifs.New(nil), piccontest.New(), events.New(nil)); err != nil {
		t.Fatal(err)
	}
	return e, asCopy(t, e, old)
}

// asCopy is a player's message as it is in their ticket: sent by the bot.
func asCopy(t *testing.T, e *env, m *models.Message) *models.Message {
	t.Helper()
	id, err := e.st.TopicMsgFor(context.Background(), ann.ID, m.ID)
	if err != nil || id == 0 {
		t.Fatalf("not relayed: %v", err)
	}
	c := *m
	c.ID, c.Chat, c.From = id, models.Chat{ID: support, Type: models.ChatTypeSupergroup}, &models.User{ID: 1, IsBot: true}
	c.IsTopicMessage, c.MessageThreadID = true, 101
	return &c
}

// process sends /process as a reply and returns what staff see: copies of what the player got, and the answer.
func (e *env) process(m, to *models.Message) string {
	m.ReplyToMessage = to
	n, edits := len(e.tg.sends), len(e.tg.edits)
	e.handle(m)
	var texts []string
	for _, ed := range e.tg.edits[edits:] {
		if ed.ChatID == support {
			texts = append(texts, ed.Text)
		}
	}
	for _, s := range e.tg.sends[n:] {
		if s.ChatID != ann.ID {
			texts = append(texts, s.Text)
		}
	}
	return strings.Join(texts, "\n")
}

// toAnn are the messages Ann got.
func (e *env) toAnn() (out []*bot.SendMessageParams) {
	for _, s := range e.tg.sends {
		if s.ChatID == ann.ID {
			out = append(out, s)
		}
	}
	return out
}

func wantText(t *testing.T, text string, parts ...string) {
	t.Helper()
	for _, p := range parts {
		if !strings.Contains(text, p) {
			t.Fatalf("no %q in:\n%s", p, text)
		}
	}
}

func (e *env) storeSpecial(t *testing.T) {
	t.Helper()
	b, err := json.Marshal(events.Special{N: 1, State: "approved", Details: events.Details{Title: "Villains", Date: "2026-12-24",
		Clock: "12:00", Zone: "GMT", List: []string{"Robin", "Joker", "Bane"}}})
	if err == nil {
		err = e.st.PluginSet(context.Background(), "events", "special:1", string(b))
	}
	if err != nil {
		t.Fatal(err)
	}
}

func TestProcessBooksName(t *testing.T) {
	e, old := processEnv(t, dm(10, "I book Robin for me"))
	e.storeSpecial(t)
	copies := len(e.tg.copies)
	got := e.process(inTopic(101, 600, "/process"), old)
	wantText(t, got, "<b>events</b> picked it up", "Robin</b> is yours", "[✏️ Change my name]")
	last := e.tg.sends[len(e.tg.sends)-1]
	if last.ChatID != support || last.MessageThreadID != 101 || last.ReplyParameters.MessageID != 600 {
		t.Fatalf("%+v", last)
	}
	raw, _, _ := e.st.PluginGet(context.Background(), "events", "special:1")
	wantText(t, raw, `"user_id":42,"player":"Ann","name":"Robin"`)
	if to := e.toAnn(); len(to) != 1 || to[0].ReplyParameters == nil || to[0].ReplyParameters.MessageID != 10 {
		t.Fatalf("the player should get one answer to their old message: %+v", to)
	}
	if len(e.tg.copies) != copies || len(e.tg.topics) != 1 {
		t.Fatal("relayed again")
	}
}

func TestProcessSpecialWithPremiumEmojis(t *testing.T) {
	m := dm(10, "🎄 Mode : Mighty\nTitle : Xmas\nDate : 25 December\nTime : 10pm IST")
	m.Entities = []models.MessageEntity{{Type: models.MessageEntityTypeCustomEmoji, Offset: 0, Length: 2, CustomEmojiID: "777"}}
	e, old := processEnv(t, m)
	copies := len(e.tg.copies)
	for i := range 2 { // also when they were asked before
		got := e.process(inTopic(101, 600+i, "/process"), old)
		wantText(t, got, "<b>events</b> picked it up", "Do you want to request a special?")
	}
	raw, _, _ := e.st.PluginGet(context.Background(), "events", "offer:42")
	wantText(t, raw, "🎄 Mode : Mighty", `"id":"777"`)
	if strings.Count(raw, "Mighty") != 1 || len(e.tg.copies) != copies {
		t.Fatalf("copies %d, offer %s", len(e.tg.copies)-copies, raw)
	}
	kb := e.toAnn()[0].ReplyMarkup.(*models.InlineKeyboardMarkup)
	if kb.InlineKeyboard[0][0].CallbackData != "events:begin" {
		t.Fatalf("%+v", kb)
	}
}

func TestProcessListAfterTemplate(t *testing.T) {
	list := dm(11, "1. Robin\n2. Joker\n3. Bane")
	e, old := processEnv(t, dm(10, "Title: Xmas\nMode: chaos\nLanguage: regular"))
	e.handle(list)
	names := asCopy(t, e, list)
	e.process(inTopic(101, 600, "/process"), old)
	wantText(t, e.process(inTopic(101, 601, "/process"), names), "<b>events</b> picked it up", "no message")
	raw, _, _ := e.st.PluginGet(context.Background(), "events", "offer:42")
	wantText(t, raw, "Mode: chaos", "2. Joker")
}

func TestProcessAsksAgainAboutSpecials(t *testing.T) {
	e, old := processEnv(t, dm(10, "can we have an event"))
	for i := range 2 { // an ordinary message is only offered once a day, but staff asked for it
		wantText(t, e.process(inTopic(101, 600+i, "/process"), old), "Do you want to request a special?")
	}
}

func TestProcessGIF(t *testing.T) {
	for text, want := range map[string]string{
		"StartMighty " + gifHash:         "/addgif StartMighty " + gifHash + " 42",
		"/addgif StartMighty " + gifHash: "Is this right?",
	} {
		e, old := processEnv(t, dm(10, text))
		wantText(t, e.process(inTopic(101, 600, "/process"), old), "found nothing", "no message")
		e.handle(inTopic(101, 601, "/givegif"))
		copies, sends := len(e.tg.copies), len(e.tg.sends)
		wantText(t, e.process(inTopic(101, 602, "/process"), old), "<b>topgifs</b> picked it up", "shown above")
		all := ""
		for _, s := range e.tg.sends[sends:] {
			all += s.Text + "\n"
		}
		wantText(t, all, want)
		if len(e.tg.copies) != copies {
			t.Fatal("relayed again")
		}
	}
}

func TestProcessPictureStaysOutOfTheTicket(t *testing.T) {
	m := dm(10, "")
	m.Photo = []models.PhotoSize{{FileID: "p"}}
	e, old := processEnv(t, m)
	e.handle(inGeneral(599, "/startcontest Winter"))
	copies := len(e.tg.copies)
	wantText(t, e.process(inTopic(101, 600, "/process"), old), "<b>piccontest</b> picked it up")
	to := e.toAnn()
	kb := to[len(to)-1].ReplyMarkup.(*models.InlineKeyboardMarkup)
	no := kb.InlineKeyboard[0][1].CallbackData
	e.app.Handle(context.Background(), nil, &models.Update{CallbackQuery: &models.CallbackQuery{ID: "q", From: *ann, Data: no,
		Message: models.MaybeInaccessibleMessage{Message: &models.Message{ID: 7, Chat: models.Chat{ID: ann.ID}}}}})
	if len(e.tg.edits) == 0 || len(e.tg.copies) != copies {
		t.Fatal("a picture that isn't for the contest is in the ticket already")
	}
}

func TestProcessRefuses(t *testing.T) {
	e, old := processEnv(t, dm(10, "I book Robin for me"))
	e.storeSpecial(t)
	e.handle(inTopic(101, 500, "I book Robin for me"))
	byBot := func(id int, text string) *models.Message {
		m := *old
		m.ID, m.Text = id, text
		return &m
	}
	mirror := byBot(900, "🤖 The bot sent the user:\n\nI book Robin")
	if err := e.st.Link(context.Background(), ann.ID, 55, 900); err != nil {
		t.Fatal(err)
	}
	if err := e.st.Link(context.Background(), 43, 56, 901); err != nil {
		t.Fatal(err)
	}
	to := len(e.toAnn())
	for name, c := range map[string]struct {
		msg  *models.Message
		want string
	}{
		"staff":     {inTopic(101, 500, "I book Robin for me"), "from the team"},
		"note":      {inTopic(101, 501, "// I book Robin for me"), "internal note"},
		"card":      {byBot(ticket(t, e).CardMsgID, "I book Robin"), "player card"},
		"mirror":    {mirror, "I sent the player"},
		"other":     {byBot(901, "I book Robin"), "someone else"},
		"unknown":   {byBot(902, "I book Robin"), "no longer know"},
		"no reply":  {nil, "Reply to an older message"},
		"the topic": {&models.Message{ID: 101, From: staffer, ForumTopicCreated: &models.ForumTopicCreated{}}, "Reply to an older message"},
	} {
		if got := e.process(inTopic(101, 600, "/process"), c.msg); !strings.Contains(got, c.want) {
			t.Errorf("%s: %s", name, got)
		}
	}
	if len(e.toAnn()) != to {
		t.Fatal("the player got something")
	}
	e.handle(inTopic(101, 610, "/ban"))
	wantText(t, e.process(inTopic(101, 611, "/process"), old), "is banned")
}

func TestProcessNothingFoundAndStaffCommands(t *testing.T) {
	for _, text := range []string{"why was I kicked", "/ban 42", "/close", "/newspecial Title: x", "/setgreeting hi"} {
		e, old := processEnv(t, dm(10, text))
		to := len(e.toAnn())
		wantText(t, e.process(inTopic(101, 600, "/process"), old), "found nothing", "no message")
		if b, _ := e.st.GetBan(context.Background(), ann.ID); b != nil || len(e.tg.closed) != 0 || len(e.toAnn()) != to {
			t.Fatalf("%s did something", text)
		}
	}
}

func TestProcessPlayerCommandAndOpenForm(t *testing.T) {
	e, old := processEnv(t, dm(10, "/special Title: Xmas"))
	wantText(t, e.process(inTopic(101, 600, "/process"), old), "<b>events</b> picked it up", "Which <b>date</b>")
	n := len(e.toAnn())
	wantText(t, e.process(inTopic(101, 601, "/process"), old), "still busy with the form for a special")
	if len(e.toAnn()) != n {
		t.Fatal("the message went into the open form")
	}
}

// blockedTG is Telegram for a player who blocked the bot.
type blockedTG struct{ *fakeTG }

func (b blockedTG) SendChatAction(context.Context, *bot.SendChatActionParams) (bool, error) {
	return false, fmt.Errorf("%w, Forbidden: bot was blocked by the user", bot.ErrorForbidden)
}

func TestProcessForPlayerWhoBlockedTheBot(t *testing.T) {
	e, old := processEnv(t, dm(10, "I book Robin for me"))
	e.storeSpecial(t)
	e.app.tg = blockedTG{e.tg}
	wantText(t, e.process(inTopic(101, 600, "/process"), old), "blocked me", "did nothing")
	if raw, _, _ := e.st.PluginGet(context.Background(), "events", "special:1"); strings.Contains(raw, "booked") {
		t.Fatal("booked a name they never hear about")
	}
}

func TestProcessForwardFromAnotherBot(t *testing.T) {
	e, old := processEnv(t, dm(10, "hi"))
	e.storeSpecial(t)
	old.ID, old.Text = 77, "I book Joker for me"
	old.ForwardOrigin = &models.MessageOrigin{Type: models.MessageOriginTypeUser, MessageOriginUser: &models.MessageOriginUser{SenderUser: *ann}}
	copies := len(e.tg.copies)
	wantText(t, e.process(inTopic(101, 600, "/process"), old), "Joker</b> is yours")
	if len(e.tg.copies) != copies {
		t.Fatal("relayed again")
	}
}

func TestProcessStaffMessage(t *testing.T) {
	colleague := func(chat int64, text string) *models.Message {
		return &models.Message{ID: 300, From: &models.User{ID: 8, FirstName: "Eve"}, Chat: models.Chat{ID: chat}, Text: text}
	}
	e, _ := processEnv(t, dm(10, "hi"))
	trust(t, e, other)
	for _, send := range []func(int, string) *models.Message{inGeneral, inOther} {
		m := send(600, "/process")
		n := len(e.tg.sends)
		wantText(t, e.process(m, colleague(m.Chat.ID, "Title: Xmas\nMode: chaos")), "<b>events</b> picked it up")
		form := e.tg.sends[n+1]
		wantText(t, form.Text, "Mod", "Got the title, mode", "Which <b>date</b>")
		if form.ChatID != m.Chat.ID {
			t.Fatalf("form in %v", form.ChatID)
		}
		wantText(t, e.process(m, colleague(m.Chat.ID, "Title: Other")), "You're still busy with the form for a special")
		if err := e.st.PluginDelete(context.Background(), "events", "draft:g:7"); err != nil {
			t.Fatal(err)
		}
	}
	wantText(t, e.process(inGeneral(601, "/process"), colleague(support, "/newspecial Title: Xmas")), "picked it up")
	if err := e.st.PluginDelete(context.Background(), "events", "draft:g:7"); err != nil {
		t.Fatal(err)
	}
	for text, want := range map[string]string{"lunch?": "no special", "/ban 42": "no special", "// special idea": "internal note"} {
		wantText(t, e.process(inGeneral(602, "/process"), colleague(support, text)), want)
	}
	if b, _ := e.st.GetBan(context.Background(), ann.ID); b != nil {
		t.Fatal("ran a staff command")
	}
	mine := colleague(support, "📅 Coming specials")
	mine.From = &models.User{ID: 1, IsBot: true}
	wantText(t, e.process(inGeneral(603, "/process"), mine), "a bot's message")
	wantText(t, e.process(inGeneral(604, "/process"), nil), "Reply to an older message")
	anon := inGeneral(605, "/process")
	anon.SenderChat = &models.Chat{ID: support}
	wantText(t, e.process(anon, colleague(support, "Title: Xmas")), "anonymous")
}

func TestProcessIsListed(t *testing.T) {
	e := searchEnv(t)
	for _, q := range []string{"process", "reprocess", "old message"} {
		if got := searchCommands(e.app.commandList(), q); len(got) == 0 || got[0].Name != "process" {
			t.Errorf("%q: %+v", q, got)
		}
	}
	e.handle(inGeneral(600, "/proces"))
	wantText(t, e.tg.lastSend(), "/process")
	e.tg.outsiders = map[int64]bool{staffer.ID: true}
	e.handle(inGeneral(601, "/process"))
	wantText(t, e.tg.lastSend(), "Only members")
}
