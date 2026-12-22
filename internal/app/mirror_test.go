package app

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/go-telegram/bot"
	"github.com/go-telegram/bot/models"

	"github.com/dllz/bww-admin-helper-bot/internal/plugin"
	"github.com/dllz/bww-admin-helper-bot/internal/plugins/events"
)

// inTicket are the messages the bot wrote in the support group.
func (e *env) inTicket() (out []*bot.SendMessageParams) {
	for _, s := range e.tg.sends {
		if s.ChatID == support {
			out = append(out, s)
		}
	}
	return out
}

func TestTicketShowsTheChatWithTheBotQuietly(t *testing.T) {
	e, _ := processEnv(t, dm(10, "hi"))
	e.storeSpecial(t)
	if e.tg.copies[0].DisableNotification {
		t.Fatal("a message for the team must notify")
	}

	for i, step := range []struct{ text, answer string }{
		{"I book Robin", "Robin</b> is yours"},
		{"/names", "Taken:"},
		{"/special", "title"},
		{"Winter games", "date"}, // an answer in the form
		{"/booked", "Robin"},
		{"/cancel", "Cancelled"},
	} {
		copies, sends, edits := len(e.tg.copies), len(e.inTicket()), len(e.tg.edits)
		e.handle(dm(20+i, step.text))
		if i == 0 {
			if len(e.tg.copies) != copies+1 || !e.tg.copies[copies].DisableNotification {
				t.Fatal("the first message to the bot should come without a sound")
			}
		} else if len(e.tg.copies) != copies {
			t.Fatalf("%s: the player's turn should be an edit", step.text)
		}
		if len(e.inTicket()) != sends || len(e.tg.edits) == edits {
			t.Fatalf("%s: the answer should be an edit", step.text)
		}
		last := e.lastEdit().Text
		at := strings.LastIndex(last, step.text+"\n\n🤖 The bot sent the user:")
		if at < 0 || !strings.HasPrefix(last, "I book Robin\n\n") {
			t.Fatalf("%s: %s", step.text, last)
		}
		wantText(t, last[at:], step.answer)
	}

	e.handle(dm(40, "thanks, one more question"))
	if e.tg.copies[len(e.tg.copies)-1].DisableNotification {
		t.Fatal("a message for the team must notify")
	}
	copies := len(e.tg.copies)
	e.handle(dm(41, "/names"))
	if len(e.tg.copies) != copies+1 || !strings.HasPrefix(e.lastEdit().Text, "/names\n\n") {
		t.Fatal("a chat with the bot must not be added to a message for the team")
	}
}

func TestBotCommandOpensNoTicket(t *testing.T) {
	e := newEnv(t, false)
	if err := e.app.EnablePlugins(events.New(nil)); err != nil {
		t.Fatal(err)
	}
	e.handle(dm(10, "/specials"))
	if len(e.tg.topics) != 0 || len(e.tg.copies) != 0 || !strings.Contains(e.tg.lastSend(), "No specials") {
		t.Fatalf("topics %d, copies %d, %s", len(e.tg.topics), len(e.tg.copies), e.tg.lastSend())
	}
}

func TestTicketCopyWithTimesOnOldServer(t *testing.T) {
	e, _ := processEnv(t, dm(10, "hi"))
	e.storeSpecial(t)
	e.tg.oldServer = true
	e.handle(dm(11, "/specials"))
	wantText(t, e.tg.edits[len(e.tg.edits)-1].Text, "/specials", "The bot sent the user", "Villains")
}

// chatPlugin answers every private message in all the ways a plugin can.
type chatPlugin struct{ testPlugin }

func (p *chatPlugin) HandlePrivate(ctx context.Context, m *models.Message) bool {
	if m.Text == "for the team" {
		p.h.RelayToTeam(ctx, m)
		return true
	}
	p.h.Relay(ctx, m)
	_, _ = p.h.Send(ctx, m.From.ID, 0, "one")
	_, _ = p.h.SendPrivate(ctx, m.From.ID, "two", plugin.Button{Text: "Yes", Data: "y"})
	_, _ = p.h.ReplyPrivate(ctx, m, "three")
	return true
}

func TestNoPluginChatNotifies(t *testing.T) {
	e := newEnv(t, false)
	if err := e.app.EnablePlugins(&chatPlugin{}); err != nil {
		t.Fatal(err)
	}
	e.handle(dm(10, "hello bot")) // also opens the ticket
	all := ""
	for _, s := range e.inTicket() {
		if !s.DisableNotification {
			t.Fatalf("notifies: %+v", s)
		}
		all += s.Text
	}
	if strings.Contains(all, "two") {
		t.Fatal("the answers should be added to the player's message, which gives no notification")
	}
	wantText(t, e.tg.edits[len(e.tg.edits)-1].Text, "hello bot", "one", "two", "[Yes]", "three")
	if len(e.tg.copies) != 1 || !e.tg.copies[0].DisableNotification {
		t.Fatalf("%+v", e.tg.copies)
	}
	e.handle(dm(11, "for the team"))
	if len(e.tg.copies) != 2 || e.tg.copies[1].DisableNotification {
		t.Fatal("a message for the team must notify")
	}
}

func (e *env) lastEdit() *bot.EditMessageTextParams { return e.tg.edits[len(e.tg.edits)-1] }

// bookedEnv has Ann's "I book Robin" in her ticket as message copyID, with the bot's answer botMsg added to it.
func bookedEnv(t *testing.T) (e *env, copyID, botMsg int) {
	t.Helper()
	e, _ = processEnv(t, dm(10, "hi"))
	e.storeSpecial(t)
	m := dm(20, "🎄 I book Robin")
	m.Entities = []models.MessageEntity{{Type: models.MessageEntityTypeBold, Offset: 3, Length: 1}}
	e.handle(m)
	copyID = e.lastEdit().MessageID
	ids, err := e.st.UserMsgsFor(context.Background(), ann.ID, copyID)
	if err != nil || len(ids) != 2 || ids[0] != 20 {
		t.Fatal(ids, err)
	}
	return e, copyID, ids[1]
}

func TestExchangeKeepsFormatting(t *testing.T) {
	e, _, _ := bookedEnv(t)
	got := e.lastEdit()
	want := []models.MessageEntity{{Type: models.MessageEntityTypeBold, Offset: 3, Length: 1},
		{Type: models.MessageEntityTypeItalic, Offset: units("🎄 I book Robin\n\n"), Length: units(mirrorLabel)}}
	if !slices.Equal(got.Entities, want) || got.ParseMode != "" {
		t.Fatalf("%+v", got)
	}
}

func TestExchangeEdits(t *testing.T) {
	e, copyID, botMsg := bookedEnv(t)
	e.app.exchanges.Clear() // as after a restart
	h := &pluginHost{app: e.app, name: "events"}
	if err := h.Edit(context.Background(), ann.ID, botMsg, "Robin is free again."); err != nil {
		t.Fatal(err)
	}
	if got := e.lastEdit(); got.MessageID != copyID || !strings.HasPrefix(got.Text, "🎄 I book Robin\n\n") ||
		!strings.HasSuffix(got.Text, "(edited)\n\nRobin is free again.") {
		t.Fatalf("%+v", got)
	}
	e.app.Handle(context.Background(), nil, &models.Update{EditedMessage: dm(20, "never mind")})
	if got := e.lastEdit(); got.MessageID != copyID || !strings.HasPrefix(got.Text, "never mind\n\n") || !strings.HasSuffix(got.Text, "free again.") {
		t.Fatalf("the player's edit must keep the bot's answer: %+v", got)
	}
}

func TestExchangeDeleteReplyAndProcess(t *testing.T) {
	e, copyID, botMsg := bookedEnv(t)
	shown := &models.Message{ID: copyID, From: &models.User{ID: 1, IsBot: true}, Text: e.lastEdit().Text}

	r := inTopic(101, 600, "nice name")
	r.ReplyToMessage = shown
	e.handle(r)
	if c := e.tg.copies[len(e.tg.copies)-1]; c.ReplyParameters == nil || c.ReplyParameters.MessageID != 20 {
		t.Fatalf("a staff reply should answer the player's own message: %+v", c)
	}

	wantText(t, e.process(inTopic(101, 601, "/process"), shown), "picked it up", "already yours")
	if to := e.toAnn(); to[len(to)-1].ReplyParameters.MessageID != 20 {
		t.Fatalf("%+v", to[len(to)-1])
	}

	d := inTopic(101, 602, "/delete")
	d.ReplyToMessage = shown
	e.handle(d)
	if fmt.Sprint(e.tg.deleted) != fmt.Sprint([]int{20, botMsg, copyID, 602}) {
		t.Fatalf("deleted %v", e.tg.deleted)
	}
}

func TestAnswerGetsItsOwnMessage(t *testing.T) {
	ctx := context.Background()
	for name, between := range map[string]func(e *env){
		"staff wrote": func(e *env) { e.handle(inTopic(101, 600, "hello")) },
		"much later":  func(e *env) { now := e.app.now().Add(2 * exchangeTime); e.app.now = func() time.Time { return now } },
		"restarted":   func(e *env) { e.app.exchanges.Clear() },
		"too long": func(e *env) {
			m := dm(30, strings.Repeat("x", maxMessage-10))
			e.handle(m)
		},
		"a picture": func(e *env) {
			m := dm(30, "")
			m.Photo = []models.PhotoSize{{FileID: "p"}}
			e.handle(m)
		},
	} {
		e, _ := processEnv(t, dm(10, "hi"))
		between(e)
		sends, edits := len(e.inTicket()), len(e.tg.edits)
		h := &pluginHost{app: e.app, name: "events"}
		for _, text := range []string{"one", "two"} {
			if _, err := h.Send(ctx, ann.ID, 0, text); err != nil {
				t.Fatal(err)
			}
		}
		in := e.inTicket()
		if len(in) != sends+1 || !in[sends].DisableNotification || !strings.HasSuffix(in[sends].Text, "one") {
			t.Fatalf("%s: %d messages", name, len(in)-sends)
		}
		if len(e.tg.edits) != edits+1 || !strings.HasSuffix(e.lastEdit().Text, "two") {
			t.Fatalf("%s: the second answer should be added to the first", name)
		}
	}
}

func TestLongAnswerIsShortened(t *testing.T) {
	e, _ := processEnv(t, dm(10, "hi"))
	h := &pluginHost{app: e.app, name: "events"}
	if _, err := h.Send(context.Background(), ann.ID, 0, strings.Repeat("🎄", maxMessage/2)); err != nil {
		t.Fatal(err)
	}
	in := e.inTicket()
	text := in[len(in)-1].Text
	if units(text) > maxMessage || !strings.HasSuffix(text, "🎄…") {
		t.Fatal(units(text))
	}
}

func TestLaterTurns(t *testing.T) {
	e, copyID, _ := bookedEnv(t)
	e.handle(dm(21, "/names"))
	e.app.exchanges.Clear()
	e.app.Handle(context.Background(), nil, &models.Update{EditedMessage: dm(21, "/names please")})
	got := e.lastEdit()
	if got.MessageID != copyID || !strings.HasPrefix(got.Text, "🎄 I book Robin\n\n") {
		t.Fatalf("%+v", got)
	}
	wantText(t, got.Text, userLabel+"\n\n/names please\n\n"+mirrorLabel, "Taken:")

	r := inTopic(101, 600, "you're welcome")
	r.ReplyToMessage = &models.Message{ID: copyID}
	e.handle(r)
	if c := e.tg.copies[len(e.tg.copies)-1]; c.ReplyParameters == nil || c.ReplyParameters.MessageID != 21 {
		t.Fatalf("a staff reply should answer the player's newest message: %+v", c)
	}
	copies := len(e.tg.copies)
	e.handle(dm(22, "/names"))
	if len(e.tg.copies) != copies+1 {
		t.Fatal("after a staff message the chat should start again below it")
	}
}

func TestTurnsStayInTheirTopic(t *testing.T) {
	e, _, _ := bookedEnv(t)
	if err := e.st.ClaimThread(context.Background(), ann.ID, 555); err != nil {
		t.Fatal(err)
	}
	e.handle(dm(21, "/names"))
	if c := e.tg.copies[len(e.tg.copies)-1]; c.MessageID != 21 || c.MessageThreadID != 555 {
		t.Fatalf("%+v", c)
	}
}
