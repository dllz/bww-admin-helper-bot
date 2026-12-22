package app

import (
	"context"
	"errors"
	"strconv"

	"github.com/go-telegram/bot"
	"github.com/go-telegram/bot/models"

	"github.com/dllz/bww-admin-helper-bot/internal/plugin"
)

// messageGone reports whether Telegram rejected a call because the message was deleted.
func messageGone(err error) bool {
	return errContains(err, "message to pin not found", "message to unpin not found", "message not found", "message_id_invalid")
}

func (h *pluginHost) Pin(ctx context.Context, chatID int64, messageID int, quiet bool) error {
	return pinned(withRetry(ctx, func() (bool, error) {
		return h.app.tg.PinChatMessage(ctx, &bot.PinChatMessageParams{ChatID: chatID, MessageID: messageID, DisableNotification: quiet})
	}))
}

func (h *pluginHost) Unpin(ctx context.Context, chatID int64, messageID int) error {
	return pinned(withRetry(ctx, func() (bool, error) {
		return h.app.tg.UnpinChatMessage(ctx, &bot.UnpinChatMessageParams{ChatID: chatID, MessageID: messageID})
	}))
}

// pinned is the error of a call that pins or unpins. That it was so already isn't one.
func pinned(_ bool, err error) error {
	switch {
	case errContains(err, "chat_not_modified", "not modified"):
		return nil
	case messageGone(err):
		return plugin.ErrMessageGone
	}
	return err
}

func (h *pluginHost) PinnedMessage(ctx context.Context, chatID int64) (*models.Message, error) {
	c, err := h.app.tg.GetChat(ctx, &bot.GetChatParams{ChatID: chatID})
	if err != nil {
		return nil, err
	}
	return c.PinnedMessage, nil
}

func (h *pluginHost) AdminChats() []int64 { return h.app.AdminChats() }

func (h *pluginHost) Admins(ctx context.Context, chatID int64) []models.User {
	if chatID == 0 {
		chatID = h.app.cfg.SupportChatID
	}
	var out []models.User
	seen := map[int64]bool{}
	for _, id := range []int64{chatID, h.app.werewolfGroup()} {
		if id == 0 {
			continue
		}
		members, err := h.app.tg.GetChatAdministrators(ctx, &bot.GetChatAdministratorsParams{ChatID: id})
		if err != nil {
			h.Log().Warn("list admins", "chat", id, "err", err)
			continue
		}
		for _, m := range members {
			var u models.User
			switch {
			case m.Owner != nil && m.Owner.User != nil:
				u = *m.Owner.User
			case m.Administrator != nil:
				u = m.Administrator.User
			}
			if u.ID == 0 || u.IsBot || seen[u.ID] {
				continue
			}
			seen[u.ID] = true
			if id != chatID {
				if in, err := h.app.inGroup(ctx, chatID, u.ID); err != nil || !in {
					continue
				}
			}
			out = append(out, u)
		}
	}
	return out
}

func (h *pluginHost) ChatID(ctx context.Context, ref string) (int64, error) {
	if id, err := strconv.ParseInt(ref, 10, 64); err == nil {
		return id, nil
	}
	c, err := h.app.tg.GetChat(ctx, &bot.GetChatParams{ChatID: ref})
	if err != nil {
		h.Log().Info("get chat", "err", err)
		return 0, errors.New("I can't find that chat")
	}
	return c.ID, nil
}

// pluginPinned tells plugins that someone pinned a message in a group.
func (a *App) pluginPinned(ctx context.Context, m *models.Message) {
	if m.Chat.ID == a.cfg.SupportChatID || m.From != nil && m.From.ID == a.tg.ID() {
		return
	}
	msg := m.PinnedMessage.Message
	if old := m.PinnedMessage.InaccessibleMessage; msg == nil && old != nil {
		msg = &models.Message{ID: old.MessageID, Chat: old.Chat}
	}
	if msg == nil {
		return
	}
	for _, p := range a.plugins {
		if ph, ok := p.(plugin.PinHandler); ok {
			ph.HandlePinned(ctx, m.Chat.ID, msg)
		}
	}
}

// gameGroupCommand runs a staff command that also works in the Werewolf group; it reports whether name is one.
// Others get no answer: it's the players' chat.
func (a *App) gameGroupCommand(ctx context.Context, m *models.Message, name, args string) bool {
	pc, ok := a.pluginCmds[name]
	if !ok || !pc.cmd.GameGroup || m.Chat.ID != a.werewolfGroup() {
		return false
	}
	if a.isStaff(m) && a.isAdmin(ctx, m) {
		a.pluginCommand(ctx, m, nil, name, args)
	}
	return true
}

// inGameGroup reports whether a plugin's buttons work in the Werewolf group.
func (a *App) inGameGroup(chatID int64, pluginName string) bool {
	if chatID == 0 || chatID != a.werewolfGroup() {
		return false
	}
	for _, pc := range a.pluginCmds {
		if pc.plugin == pluginName && pc.cmd.GameGroup {
			return true
		}
	}
	return false
}
