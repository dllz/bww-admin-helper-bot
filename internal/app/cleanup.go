package app

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/go-telegram/bot"
	"github.com/go-telegram/bot/models"
)

// Cleaning up the notes the first version of the topic scan left in every old topic.
//
// The bot didn't record their IDs, so it walks the message IDs posted since the newest old
// topic. Telegram only lets a bot edit its own messages, and a successful edit returns the
// message. So for each ID the bot briefly adds a button: if that works, the returned text shows
// whether it's a scan note (deleted) or another bot message (button removed again at once).
// Messages from people, and forwards, can't be edited, so they're never touched.

const notePrefix = "🔄 This ticket is now handled by @"

var cleanupPace = 40 * time.Millisecond

func (a *App) cleanupNotes(ctx context.Context, m *models.Message) {
	if !a.isAdmin(ctx, m) {
		a.reply(ctx, m, "Only members of this group can do this.", false)
		return
	}
	if a.scanning.Load() {
		a.reply(ctx, m, "The topic scan is still running. Try again when it has finished.", false)
		return
	}
	if !a.cleaning.CompareAndSwap(false, true) {
		a.reply(ctx, m, "A cleanup is already running.", false)
		return
	}
	from, err := a.st.MaxOldTopicID(ctx)
	if err != nil || from == 0 {
		a.cleaning.Store(false)
		a.reply(ctx, m, "Nothing to clean up.", false)
		return
	}
	status := a.send(ctx, m.Chat.ID, 0, "🧹 Removing the scan's notes from old topics…", false)
	a.bgWG.Add(1)
	go func() {
		defer a.bgWG.Done()
		defer a.cleaning.Store(false)
		n, err := a.removeNotes(a.lifetime, from+1, m.ID-1)
		text := fmt.Sprintf("🧹 Done: removed %d notes.", n)
		if err != nil {
			text = fmt.Sprintf("🧹 Stopped after removing %d notes: %v", n, err)
		}
		if status != nil {
			a.editStatus(context.Background(), status.ID, text)
		}
	}()
}

func (a *App) removeNotes(ctx context.Context, from, to int) (int, error) {
	probe := &models.InlineKeyboardMarkup{InlineKeyboard: [][]models.InlineKeyboardButton{{{Text: "…", CallbackData: "noop"}}}}
	none := &models.InlineKeyboardMarkup{InlineKeyboard: [][]models.InlineKeyboardButton{}}
	removed := 0
	for id := from; id <= to; id++ {
		if err := ctx.Err(); err != nil {
			return removed, err
		}
		if known, _ := a.st.IsKnownBotMessage(ctx, id); known {
			continue
		}
		time.Sleep(cleanupPace)
		msg, err := waitFlood(ctx, func() (*models.Message, error) {
			return a.tg.EditMessageReplyMarkup(ctx, &bot.EditMessageReplyMarkupParams{
				ChatID: a.cfg.SupportChatID, MessageID: id, ReplyMarkup: probe,
			})
		})
		if err != nil {
			if errors.Is(err, context.Canceled) {
				return removed, err
			}
			continue // not ours, a forward, or gone
		}
		if strings.HasPrefix(msg.Text, notePrefix) {
			a.deleteQuietly(ctx, id)
			removed++
			continue
		}
		if _, err := waitFlood(ctx, func() (*models.Message, error) {
			return a.tg.EditMessageReplyMarkup(ctx, &bot.EditMessageReplyMarkupParams{
				ChatID: a.cfg.SupportChatID, MessageID: id, ReplyMarkup: none,
			})
		}); err != nil && !notModified(err) {
			a.log.Warn("cleanup: could not remove probe button", "msg", id, "err", err)
		}
	}
	return removed, nil
}
