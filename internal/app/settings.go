package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"strconv"
	"strings"

	"github.com/go-telegram/bot"
	"github.com/go-telegram/bot/models"

	"github.com/dllz/bww-admin-helper-bot/internal/bww"
	"github.com/dllz/bww-admin-helper-bot/internal/plugin"
)

// Settings are stored in the database and changed by support-group members with commands.
const (
	keyWerewolfGroup = "werewolf_group_id"
	keyGreeting      = "greeting"
	keyAutoReply     = "auto_reply"
	keyAdminChats    = "admin_chats" // JSON
)

// DefaultGreeting is sent on /start until an admin sets another with /setgreeting.
const DefaultGreeting = "Hi! 👋 Send your message here and the group's admins will get back to you as soon as they can."

type settings struct {
	werewolfGroup int64
	greeting      string
	autoReply     string
	adminChats    []adminChat
}

// LoadSettings reads the stored settings. Call it once at startup.
func (a *App) LoadSettings(ctx context.Context) error {
	m, err := a.st.Settings(ctx)
	if err != nil {
		return err
	}
	s := settings{greeting: m[keyGreeting], autoReply: m[keyAutoReply]}
	if v := m[keyWerewolfGroup]; v != "" {
		if s.werewolfGroup, err = strconv.ParseInt(v, 10, 64); err != nil {
			return fmt.Errorf("stored %s %q: %w", keyWerewolfGroup, v, err)
		}
	}
	if v := m[keyAdminChats]; v != "" {
		if err := json.Unmarshal([]byte(v), &s.adminChats); err != nil {
			return fmt.Errorf("stored %s: %w", keyAdminChats, err)
		}
	}
	a.setMu.Lock()
	a.set = s
	a.setMu.Unlock()
	return nil
}

func (a *App) settings() settings {
	a.setMu.RLock()
	defer a.setMu.RUnlock()
	return a.set
}

func (a *App) werewolfGroup() int64 { return a.settings().werewolfGroup }
func (a *App) autoReply() string    { return a.settings().autoReply }

func (a *App) greeting() string {
	if g := a.settings().greeting; g != "" {
		return g
	}
	return DefaultGreeting
}

func (a *App) saveSetting(ctx context.Context, key, value string) error {
	if err := a.st.SetSetting(ctx, key, value); err != nil {
		return err
	}
	return a.LoadSettings(ctx)
}

// isAdmin reports whether the sender may do admin things: everyone in the support group and the other
// staff groups can. Players are never in those, they only talk through the bot.
func (a *App) isAdmin(ctx context.Context, m *models.Message) bool {
	if m.SenderChat != nil {
		return m.SenderChat.ID == m.Chat.ID // anonymous admin
	}
	if m.From == nil {
		return false
	}
	if a.isCommandChat(m.Chat.ID) {
		return true // they're writing in it
	}
	return a.isAdminID(ctx, m.From.ID)
}

// inStaffGroup asks Telegram whether the user is in the support group or another staff group.
func (a *App) inStaffGroup(ctx context.Context, userID int64) (bool, error) {
	in, err := a.inGroup(ctx, a.cfg.SupportChatID, userID)
	for _, id := range a.AdminChats() {
		if in {
			return true, nil
		}
		var e error
		in, e = a.inGroup(ctx, id, userID)
		err = errors.Join(err, e)
	}
	return in, err
}

func (a *App) inGroup(ctx context.Context, chatID, userID int64) (bool, error) {
	m, err := a.tg.GetChatMember(ctx, &bot.GetChatMemberParams{ChatID: chatID, UserID: userID})
	if err != nil {
		return false, err
	}
	return m.Owner != nil || m.Administrator != nil || m.Member != nil || (m.Restricted != nil && m.Restricted.IsMember), nil
}

func (a *App) isAdminID(ctx context.Context, userID int64) bool {
	in, err := a.inStaffGroup(ctx, userID)
	if err != nil {
		a.log.Warn("admin check", "err", err)
	}
	return in
}

// settingsCommand handles /settings, /setgroup, /setgreeting and /setautoreply.
func (a *App) settingsCommand(ctx context.Context, m *models.Message, name, args string) {
	if name != "settings" && !a.isAdmin(ctx, m) {
		a.reply(ctx, m, "Only members of this group can change settings.", false)
		return
	}
	off := strings.EqualFold(args, "off") || strings.EqualFold(args, "reset")
	var err error
	switch name {
	case "settings":
		a.reply(ctx, m, a.settingsText(ctx), true)
		return
	case "setgroup":
		a.setGroup(ctx, m, args, off)
		return
	case "setgreeting":
		if args == "" {
			a.reply(ctx, m, "Usage: /setgreeting <text>, or /setgreeting off for the default.", false)
			return
		}
		if off {
			args = ""
		}
		err = a.saveSetting(ctx, keyGreeting, args)
	case "setautoreply":
		if args == "" {
			a.reply(ctx, m, "Usage: /setautoreply <text>, or /setautoreply off.", false)
			return
		}
		if off {
			args = ""
		}
		err = a.saveSetting(ctx, keyAutoReply, args)
	}
	if err != nil {
		a.log.Error("save setting", "err", err)
		a.reply(ctx, m, "⚠️ Could not save the setting.", false)
		return
	}
	a.reply(ctx, m, "✅ Saved.\n\n"+a.settingsText(ctx), true)
}

func (a *App) setGroup(ctx context.Context, m *models.Message, args string, off bool) {
	if off {
		if err := a.saveSetting(ctx, keyWerewolfGroup, ""); err != nil {
			a.reply(ctx, m, "⚠️ Could not save the setting.", false)
			return
		}
		a.reply(ctx, m, "✅ Werewolf group cleared.", false)
		return
	}
	if args == "" {
		text, markup := a.groupMenu(ctx)
		if m.Chat.ID != a.cfg.SupportChatID {
			markup = nil // the buttons only work in the support group
		}
		a.replyWith(ctx, m, text, true, markup)
		return
	}
	ref, err := plugin.ChatRef(args)
	if err != nil {
		a.reply(ctx, m, "⚠️ "+err.Error()+". (/setgroup off clears it.)", false)
		return
	}
	id, err := strconv.ParseInt(ref, 10, 64) // an ID works without the bot being in the group
	if err != nil {
		c, err := a.tg.GetChat(ctx, &bot.GetChatParams{ChatID: ref})
		if err != nil || !isGroup(c.Type) {
			a.reply(ctx, m, "⚠️ I can't find a group with that name.", false)
			return
		}
		id = c.ID
	}
	a.reply(ctx, m, a.saveGroup(ctx, id), true)
}

// saveGroup stores the Werewolf group and says how that went (HTML).
func (a *App) saveGroup(ctx context.Context, id int64) string {
	if err := a.saveSetting(ctx, keyWerewolfGroup, strconv.FormatInt(id, 10)); err != nil {
		a.log.Error("save setting", "err", err)
		return "⚠️ Could not save the setting."
	}
	text := fmt.Sprintf("✅ Werewolf group set to <code>%d</code>.", id)
	if a.stats != nil {
		g, err := a.stats.Group(ctx, id)
		switch {
		case err != nil && errors.Is(err, bww.ErrUnavailable):
			text += "\n⚠️ Couldn't check it against the stats API right now."
		case g == nil:
			text += "\n⚠️ The stats API doesn't know this group (yet). Check the ID."
		default:
			text += "\nFound: <b>" + html.EscapeString(g.Name) + "</b>"
		}
	}
	return text
}

func (a *App) settingsText(ctx context.Context) string {
	s := a.settings()
	var b strings.Builder
	b.WriteString("⚙️ <b>Settings</b>\n")
	if s.werewolfGroup == 0 {
		b.WriteString("🐺 Werewolf group: <i>not set</i> (/setgroup)\n")
	} else {
		fmt.Fprintf(&b, "🐺 Werewolf group: <code>%d</code>\n", s.werewolfGroup)
	}
	admin := a.adminChatTitles()
	if admin == "" {
		admin = "<i>none</i>"
	}
	b.WriteString("🛡 Admin chats: " + admin + " (/setadminchat)\n")
	if a.stats == nil {
		b.WriteString("📊 Stats: off (BWW_API_URL is not set)\n")
	} else {
		b.WriteString("📊 Stats: on\n")
	}
	fmt.Fprintf(&b, "👋 Greeting: %s\n", html.EscapeString(a.greeting()))
	if s.autoReply == "" {
		b.WriteString("↩️ Auto-reply: <i>off</i>")
	} else {
		b.WriteString("↩️ Auto-reply: " + html.EscapeString(s.autoReply))
	}
	return b.String()
}
