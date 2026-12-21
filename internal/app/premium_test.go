package app

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/go-telegram/bot"
	"github.com/go-telegram/bot/models"
)

// refusing answers like Telegram might when a bot can't use custom emojis.
type refusing struct{ *fakeTG }

func (r refusing) SendMessage(ctx context.Context, p *bot.SendMessageParams) (*models.Message, error) {
	if strings.Contains(p.Text, "tg-emoji") {
		return nil, fmt.Errorf("%w, Bad Request: DOCUMENT_INVALID", bot.ErrorBadRequest)
	}
	return r.fakeTG.SendMessage(ctx, p)
}

func TestLostPremiumEmojis(t *testing.T) {
	const text = `<tg-emoji emoji-id="5">🎄</tg-emoji> Hi`
	e := newEnv(t, false)
	h := &pluginHost{app: e.app, name: "x"}
	if _, lost, err := h.SendRich(context.Background(), 0, 0, 0, text); err != nil || !lost {
		t.Fatal("silently dropped ones must be noticed", err)
	}
	if _, lost, err := h.SendRich(context.Background(), 0, 0, 0, "🎄 Hi"); err != nil || lost {
		t.Fatal("nothing to lose", err)
	}
	if lostEmojis(text, &models.Message{Entities: []models.MessageEntity{{Type: models.MessageEntityTypeCustomEmoji}}}) {
		t.Fatal("they're there")
	}
	e.app.tg = refusing{e.tg}
	if _, lost, err := h.SendRich(context.Background(), 0, 0, 0, text); err != nil || !lost || e.tg.lastSend() != "🎄 Hi" {
		t.Fatal(err, e.tg.lastSend())
	}
}
