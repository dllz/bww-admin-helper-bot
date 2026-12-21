package app

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/go-telegram/bot/models"

	"github.com/dllz/bww-admin-helper-bot/internal/bww"
	"github.com/dllz/bww-admin-helper-bot/internal/store"
)

func question(t *testing.T, e *env) *store.Captcha {
	t.Helper()
	c, err := e.st.Captcha(context.Background(), ann.ID)
	if err != nil || c == nil {
		t.Fatalf("no captcha: %v", err)
	}
	return c
}

func pressCaptcha(e *env, msgID, answer int) {
	e.app.Handle(context.Background(), nil, &models.Update{CallbackQuery: &models.CallbackQuery{ID: "q", From: *ann,
		Data: "captcha:" + strconv.Itoa(answer), Message: models.MaybeInaccessibleMessage{Message: &models.Message{
			ID: msgID, Chat: models.Chat{ID: ann.ID, Type: models.ChatTypePrivate}}}}})
}

func TestNoGamesMustPassCaptcha(t *testing.T) {
	e := newEnv(t, true)
	e.stats.noGames = true
	p := &privatePlugin{}
	if err := e.app.EnablePlugins(p); err != nil {
		t.Fatal(err)
	}
	e.handle(dm(10, "hello"))
	photo := dm(11, "")
	photo.Photo = []models.PhotoSize{{FileID: "x"}}
	e.handle(photo)
	e.handle(dm(12, "mine"))
	if len(e.tg.topics) != 0 || len(e.tg.copies) != 0 || len(e.tg.sends) != 1 {
		t.Fatalf("want one question and nothing for staff: %d topics, %d copies, %d sends", len(e.tg.topics), len(e.tg.copies), len(e.tg.sends))
	}
	c := question(t, e)
	kb := e.tg.sends[0].ReplyMarkup.(*models.InlineKeyboardMarkup)
	if n := len(kb.InlineKeyboard[0]) + len(kb.InlineKeyboard[1]); n != captchaOptions {
		t.Fatalf("%d options", n)
	}

	pressCaptcha(e, c.MsgID+99, c.Answer)
	if len(e.tg.copies) != 0 {
		t.Fatal("an old question must not count")
	}
	pressCaptcha(e, c.MsgID, c.Answer)
	if len(e.tg.topics) != 1 || len(e.tg.copies) != 2 || e.tg.copies[0].MessageID != 10 || e.tg.copies[1].MessageID != 11 {
		t.Fatalf("held messages not delivered in order: %+v", e.tg.copies)
	}
	if !strings.Contains(fmt.Sprint(e.tg.sends[len(e.tg.sends)-2].Text), "got it") {
		t.Fatal("held message for a plugin didn't reach it")
	}
	e.handle(dm(13, "more"))
	if len(e.tg.copies) != 3 {
		t.Fatal("asked again after passing")
	}
}

func TestCaptchaLocksAfterWrongAnswers(t *testing.T) {
	e := newEnv(t, true)
	e.stats.noGames = true
	now := time.Now()
	e.app.now = func() time.Time { return now }
	e.handle(dm(10, "ads"))
	for range captchaTries {
		c := question(t, e)
		pressCaptcha(e, c.MsgID, c.Answer+100)
	}
	c := question(t, e)
	pressCaptcha(e, c.MsgID, c.Answer)
	e.handle(dm(11, "ads"))
	if len(e.tg.copies) != 0 || len(e.tg.sends) != 1 {
		t.Fatal("not locked out")
	}
	now = now.Add(captchaLock + time.Minute)
	e.handle(dm(12, "sorry"))
	c = question(t, e)
	if len(e.tg.sends) != 2 || c.Wrong != 0 {
		t.Fatal("no new question after the lock")
	}
	pressCaptcha(e, c.MsgID, c.Answer)
	if len(e.tg.copies) != 3 {
		t.Fatalf("%d copies", len(e.tg.copies))
	}
}

func TestCaptchaAndStatsOutage(t *testing.T) {
	e := newEnv(t, true)
	e.stats.noGames = true
	e.handle(dm(10, "ads"))
	e.stats.err = bww.ErrUnavailable
	e.handle(dm(11, "ads"))
	if len(e.tg.copies) != 0 {
		t.Fatal("an outage must not let someone past an open question")
	}
	// they played a game meanwhile: no question needed, nothing lost
	e.stats.err, e.stats.noGames = nil, false
	e.handle(dm(12, "hi"))
	if len(e.tg.copies) != 3 || e.tg.copies[0].MessageID != 10 {
		t.Fatalf("copies: %+v", e.tg.copies)
	}
}
