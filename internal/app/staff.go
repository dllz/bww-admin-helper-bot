package app

import (
	"context"
	"fmt"
	"html"
	"strconv"
	"strings"
	"time"

	"github.com/go-telegram/bot"
	"github.com/go-telegram/bot/models"

	"github.com/dllz/bww-admin-helper-bot/internal/format"
	"github.com/dllz/bww-admin-helper-bot/internal/store"
)

// onSupport handles everything posted in the support group.
func (a *App) onSupport(ctx context.Context, m *models.Message) {
	a.learnTopic(ctx, m)
	var t *store.Ticket
	if m.IsTopicMessage && m.MessageThreadID != 0 {
		var err error
		if t, err = a.st.TicketByThread(ctx, m.MessageThreadID); err != nil {
			a.log.Error("ticket by thread", "err", err)
			return
		}
	}

	if t != nil {
		a.closeExchange(t.UserID)
	}
	switch {
	case m.ForumTopicClosed != nil:
		if t != nil {
			_ = a.st.SetClosed(ctx, t.UserID, true)
		}
		return
	case m.ForumTopicReopened != nil:
		if t != nil {
			_ = a.st.SetClosed(ctx, t.UserID, false)
		}
		return
	case !a.isStaff(m):
		return
	}

	if name, args, ok := command(m.Text, a.botUsername); ok {
		a.staffCommand(ctx, m, t, name, args)
		return
	}
	if strings.HasPrefix(m.Text, "/") {
		return // commands for other bots (or typos) are never relayed to the user
	}
	if !copyable(m) || a.isNote(m) || a.fromSearch(m) {
		return // a command's description picked in the inline search is for staff only
	}
	if t == nil && a.pluginGroup(ctx, m) {
		return
	}
	if t == nil && m.IsTopicMessage && m.MessageThreadID != 0 {
		t = a.unlinkedTopicMessage(ctx, m) // e.g. a topic left over from Livegram
	}
	if t != nil {
		a.staffMessage(ctx, m, t)
	}
}

// onCommandChat handles another staff group: commands work there, and answers to a form started there.
// Nothing is relayed to or from it, and the bot only writes there to answer.
func (a *App) onCommandChat(ctx context.Context, m *models.Message) {
	if !a.isStaff(m) {
		return
	}
	if name, args, ok := command(m.Text, a.botUsername); ok {
		switch name {
		case "link", "scan", "cleanupnotes", "setadminchat": // about the support group itself, or who is staff
			a.reply(ctx, m, "Use /"+name+" in the group with the tickets.", false)
		default:
			a.staffCommand(ctx, m, nil, name, args)
		}
		return
	}
	if !strings.HasPrefix(m.Text, "/") && copyable(m) && !a.isNote(m) && !a.fromSearch(m) {
		a.pluginGroup(ctx, m)
	}
}

func (a *App) staffCommand(ctx context.Context, m *models.Message, t *store.Ticket, name, args string) {
	needTicket := func() bool {
		if t == nil {
			a.reply(ctx, m, "Use this inside a ticket topic.", false)
			return false
		}
		return true
	}
	switch name {
	case "help", "start":
		if name == "help" && args != "" {
			a.findCommand(ctx, m, args)
			return
		}
		a.replyWith(ctx, m, a.helpText(), true, a.searchButton(""))
	case "find":
		a.findCommand(ctx, m, args)
	case "scan":
		a.rescan(ctx, m)
	case "cleanupnotes":
		a.cleanupNotes(ctx, m)
	case "ping":
		a.reply(ctx, m, a.pingText(), false)
	case "close":
		if needTicket() {
			a.closeTicket(ctx, m, t)
		}
	case "ban":
		a.ban(ctx, m, t, args)
	case "unban":
		a.unban(ctx, m, t, args)
	case "setadminchat":
		a.setAdminChat(ctx, m, args)
	case "settings", "setgroup", "setgreeting", "setautoreply":
		a.settingsCommand(ctx, m, name, args)
	case "link":
		a.link(ctx, m, t, args)
	case "delete", "del", "d":
		if needTicket() {
			a.deleteMessage(ctx, m, t, name)
		}
	case "process":
		a.processCommand(ctx, m, t)
	case "makeprivate":
		if needTicket() {
			a.makePrivate(ctx, m, t)
		}
	case "banned":
		a.listBans(ctx, m)
	case "tickets":
		if c, err := a.st.Counts(ctx); err == nil {
			a.reply(ctx, m, fmt.Sprintf("🎫 Tickets: %d total, %d open. 🚫 %d banned.", c.Total, c.Open, c.Banned), false)
		}
	case "info":
		if needTicket() {
			a.info(ctx, m, t)
		}
	case "refresh":
		if !needTicket() {
			return
		}
		if a.stats == nil {
			a.reply(ctx, m, "Stats are not configured (BWW_API_URL is unset).", false)
		} else if a.refreshCard(ctx, t.UserID) {
			a.reply(ctx, m, "🔄 Card updated.", false)
		} else {
			a.reply(ctx, m, "⚠️ Stats are unavailable right now. The card shows what we have.", false)
		}
	case "stats", "groupstats", "topplayers", "live":
		var target int64
		if t != nil && name == "stats" && args == "" {
			target = t.UserID
		}
		a.statsCommand(ctx, m, name, args, a.werewolfGroup(), target)
	default:
		if !a.pluginCommand(ctx, m, t, name, args) {
			a.suggest(ctx, m, name, args, a.staffCommandNames())
		}
	}
}

func (a *App) pingText() string {
	up := a.now().Sub(a.startedAt).Round(time.Minute)
	stats := "off"
	if a.stats != nil {
		stats = "on"
		if a.werewolfGroup() == 0 {
			stats += " (no group set: /setgroup)"
		}
	}
	return fmt.Sprintf("🏓 Pong! Up %s · stats %s", formatUptime(up), stats)
}

func formatUptime(d time.Duration) string {
	days := int(d.Hours()) / 24
	h := int(d.Hours()) % 24
	m := int(d.Minutes()) % 60
	switch {
	case days > 0:
		return fmt.Sprintf("%dd %dh", days, h)
	case h > 0:
		return fmt.Sprintf("%dh %dm", h, m)
	default:
		return fmt.Sprintf("%dm", m)
	}
}

func (a *App) closeTicket(ctx context.Context, m *models.Message, t *store.Ticket) {
	if err := a.st.SetClosed(ctx, t.UserID, true); err != nil {
		a.log.Error("close", "err", err)
		return
	}
	a.reply(ctx, m, "✅ Ticket closed. It reopens when the user writes again.", false)
	if _, err := a.tg.CloseForumTopic(ctx, &bot.CloseForumTopicParams{
		ChatID: a.cfg.SupportChatID, MessageThreadID: t.ThreadID,
	}); err != nil && !notModified(err) {
		a.log.Info("close topic", "err", err)
	}
}

// targetUser resolves "<id> rest" in args, falling back to the ticket's user.
func targetUser(t *store.Ticket, args string) (userID int64, rest string, ok bool) {
	first, remainder, _ := strings.Cut(args, " ")
	if id, err := strconv.ParseInt(first, 10, 64); err == nil && id > 0 {
		return id, strings.TrimSpace(remainder), true
	}
	if t != nil {
		return t.UserID, args, true
	}
	return 0, "", false
}

func (a *App) ban(ctx context.Context, m *models.Message, t *store.Ticket, args string) {
	userID, reason, ok := targetUser(t, args)
	if !ok {
		a.reply(ctx, m, "Usage: /ban <user id> [reason], or /ban [reason] inside a ticket topic.", false)
		return
	}
	if err := a.st.Ban(ctx, userID, reason, a.senderID(m)); err != nil {
		a.log.Error("ban", "err", err)
		a.reply(ctx, m, "⚠️ Could not save the ban.", false)
		return
	}
	text := fmt.Sprintf("🚫 Banned <code>%d</code>. Their messages will be ignored.", userID)
	if reason != "" {
		text += "\nReason: " + html.EscapeString(reason)
	}
	a.reply(ctx, m, text, true)
}

func (a *App) unban(ctx context.Context, m *models.Message, t *store.Ticket, args string) {
	userID, _, ok := targetUser(t, args)
	if !ok {
		a.reply(ctx, m, "Usage: /unban <user id>, or /unban inside a ticket topic.", false)
		return
	}
	removed, err := a.st.Unban(ctx, userID)
	switch {
	case err != nil:
		a.log.Error("unban", "err", err)
		a.reply(ctx, m, "⚠️ Could not remove the ban.", false)
	case removed:
		a.reply(ctx, m, fmt.Sprintf("✅ Unbanned <code>%d</code>.", userID), true)
	default:
		a.reply(ctx, m, fmt.Sprintf("<code>%d</code> wasn't banned.", userID), true)
	}
}

func (a *App) listBans(ctx context.Context, m *models.Message) {
	bans, names, err := a.st.Bans(ctx, 50)
	if err != nil {
		a.log.Error("list bans", "err", err)
		return
	}
	if len(bans) == 0 {
		a.reply(ctx, m, "No one is banned.", false)
		return
	}
	lines := []string{"🚫 <b>Banned users</b>"}
	for i, b := range bans {
		line := fmt.Sprintf("• <code>%d</code>", b.UserID)
		if names[i] != "" {
			line += " " + html.EscapeString(names[i])
		}
		if b.Reason != "" {
			line += ": " + html.EscapeString(b.Reason)
		}
		lines = append(lines, line+" ("+b.BannedAt.Format("2006-01-02")+")")
	}
	a.reply(ctx, m, strings.Join(lines, "\n"), true)
}

func (a *App) info(ctx context.Context, m *models.Message, t *store.Ticket) {
	var b strings.Builder
	fmt.Fprintf(&b, "👤 %s\n🆔 <code>%d</code>\n", format.Mention(t.UserID, t.FullName), t.UserID)
	if t.Username != "" {
		fmt.Fprintf(&b, "🔗 @%s\n", html.EscapeString(t.Username))
	}
	status := "open"
	if t.Closed {
		status = "closed"
	}
	fmt.Fprintf(&b, "Ticket: %s", status)
	if ban, _ := a.st.GetBan(ctx, t.UserID); ban != nil {
		fmt.Fprintf(&b, "\n🚫 Banned %s", ban.BannedAt.Format("2006-01-02"))
		if ban.Reason != "" {
			b.WriteString(": " + html.EscapeString(ban.Reason))
		}
	}
	a.reply(ctx, m, b.String(), true)
}
