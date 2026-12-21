package app

import (
	"context"
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"strconv"
	"time"

	"github.com/go-telegram/bot"
	"github.com/go-telegram/bot/models"

	"github.com/dllz/bww-admin-helper-bot/internal/store"
)

// People who never played a Black Werewolf game answer a small sum before their messages reach
// staff, which keeps advertising bots out. Their messages are held and delivered once they pass.
const (
	captchaName    = "captcha" // prefix of the buttons' data
	captchaTries   = 3
	captchaLock    = time.Hour // wait after too many wrong answers
	captchaExpiry  = time.Hour // an unanswered question is asked again after this
	captchaOptions = 6
	maxHeld        = 20 // messages kept per user
)

// captchaGate reports whether a private message may go through. If not, it's held and the
// sender is asked to prove they're human.
func (a *App) captchaGate(ctx context.Context, m *models.Message) bool {
	if a.stats == nil {
		return true // no way to tell who has played
	}
	userID := m.From.ID
	defer lockIn(&a.gates, userID)()

	c, err := a.st.Captcha(ctx, userID)
	if err != nil {
		a.log.Error("captcha lookup", "user", userID, "err", err)
		return true
	}
	if c != nil && c.Passed {
		return true
	}
	played, err := a.hasPlayed(ctx, userID)
	switch {
	case err != nil && c == nil:
		a.log.Warn("captcha skipped: stats unavailable", "user", userID, "err", err)
		return true // an API outage must not stop players from reaching staff
	case played:
		a.release(ctx, userID)
		return true
	}

	a.hold(ctx, m)
	now := a.now()
	if c != nil && (now.Before(c.LockedUntil) || (c.LockedUntil.IsZero() && now.Before(c.AskedAt.Add(captchaExpiry)))) {
		return false // already asked, or locked out
	}
	a.askCaptcha(ctx, userID)
	return false
}

func (a *App) hasPlayed(ctx context.Context, userID int64) (bool, error) {
	ctx, cancel := context.WithTimeout(ctx, 2*a.cfg.APITimeout+5*time.Second)
	defer cancel()
	s, err := a.stats.PlayerStats(ctx, userID)
	return s != nil && s.GamesPlayed > 0, err
}

func (a *App) hold(ctx context.Context, m *models.Message) {
	data, err := json.Marshal(m)
	if err == nil {
		err = a.st.HoldMessage(ctx, m.From.ID, m.ID, string(data), maxHeld)
	}
	if err != nil {
		a.log.Error("hold message", "user", m.From.ID, "err", err)
	}
}

// release delivers the held messages and remembers that the user passed.
func (a *App) release(ctx context.Context, userID int64) {
	held, err := a.st.HeldMessages(ctx, userID)
	if err != nil {
		a.log.Error("held messages", "user", userID, "err", err)
		return
	}
	for _, data := range held {
		var m models.Message
		if err := json.Unmarshal([]byte(data), &m); err != nil || m.From == nil {
			a.log.Error("read held message", "user", userID, "err", err)
			continue
		}
		a.deliverPrivate(ctx, &m)
	}
	if err := a.st.PassCaptcha(ctx, userID); err != nil {
		a.log.Error("save captcha", "user", userID, "err", err)
	}
}

// newQuestion returns a sum, its answer and the buttons to choose from.
func newQuestion() (question string, answer int, markup *models.InlineKeyboardMarkup) {
	x, y := 1+rand.IntN(9), 1+rand.IntN(9)
	answer = x + y
	options := []int{answer}
	for _, n := range rand.Perm(17) { // sums run from 2 to 18
		if len(options) == captchaOptions {
			break
		}
		if n+2 != answer {
			options = append(options, n+2)
		}
	}
	rand.Shuffle(len(options), func(i, j int) { options[i], options[j] = options[j], options[i] })
	rows := make([][]models.InlineKeyboardButton, 2)
	for i, n := range options {
		s := strconv.Itoa(n)
		row := i * len(rows) / len(options)
		rows[row] = append(rows[row], models.InlineKeyboardButton{Text: s, CallbackData: captchaName + ":" + s})
	}
	return fmt.Sprintf("%d + %d = ?", x, y), answer, &models.InlineKeyboardMarkup{InlineKeyboard: rows}
}

func (a *App) askCaptcha(ctx context.Context, userID int64) {
	question, answer, markup := newQuestion()
	msg, err := withRetry(ctx, func() (*models.Message, error) {
		return a.tg.SendMessage(ctx, &bot.SendMessageParams{ChatID: userID, ReplyMarkup: markup,
			Text: "🤖 Are you human? Tap the right answer and I'll pass your message on.\n\n" + question})
	})
	if err != nil {
		a.log.Warn("send captcha", "user", userID, "err", err)
		return
	}
	a.saveCaptcha(ctx, &store.Captcha{UserID: userID, Answer: answer, MsgID: msg.ID, AskedAt: a.now()})
}

func (a *App) saveCaptcha(ctx context.Context, c *store.Captcha) {
	if err := a.st.SaveCaptcha(ctx, c); err != nil {
		a.log.Error("save captcha", "user", c.UserID, "err", err)
	}
}

// captchaPressed handles an answer; the returned text is shown as a notice.
func (a *App) captchaPressed(ctx context.Context, userID int64, msgID int, data string) string {
	defer lockIn(&a.gates, userID)()
	c, err := a.st.Captcha(ctx, userID)
	if err != nil {
		a.log.Error("captcha lookup", "user", userID, "err", err)
		return "Something went wrong. Please try again."
	}
	switch {
	case c != nil && c.Passed:
		return "You already passed."
	case c == nil || c.MsgID != msgID || !c.LockedUntil.IsZero():
		return "This question has expired."
	}

	edit := func(text string, markup models.ReplyMarkup) error {
		_, err := a.tg.EditMessageText(ctx, &bot.EditMessageTextParams{ChatID: userID, MessageID: msgID, Text: text, ReplyMarkup: markup})
		if err != nil {
			a.log.Info("edit captcha", "user", userID, "err", err)
		}
		return err
	}
	if data == strconv.Itoa(c.Answer) {
		_ = edit("✅ Thanks! Your message was passed on.", nil)
		a.release(ctx, userID)
		return ""
	}

	c.Wrong++
	if c.Wrong >= captchaTries {
		c.LockedUntil = a.now().Add(captchaLock)
		a.saveCaptcha(ctx, c)
		_ = edit("❌ Too many wrong answers. Write again in an hour for a new question.", nil)
		return ""
	}
	question, answer, markup := newQuestion()
	// If the edit fails the old question is still on screen, so its answer stays valid.
	if edit(fmt.Sprintf("❌ Not quite. Tries left: %d\n\n%s", captchaTries-c.Wrong, question), markup) == nil {
		c.Answer = answer
	}
	a.saveCaptcha(ctx, c)
	return ""
}
