// Command bww-admin-helper-bot runs the support relay and stats bot.
package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"github.com/go-telegram/bot"
	"github.com/go-telegram/bot/models"

	"github.com/dllz/bww-admin-helper-bot/internal/app"
	"github.com/dllz/bww-admin-helper-bot/internal/bww"
	"github.com/dllz/bww-admin-helper-bot/internal/config"
	"github.com/dllz/bww-admin-helper-bot/internal/plugin"
	"github.com/dllz/bww-admin-helper-bot/internal/plugins/checkgames"
	"github.com/dllz/bww-admin-helper-bot/internal/plugins/topgifs"
	"github.com/dllz/bww-admin-helper-bot/internal/store"
)

func main() {
	if err := run(); err != nil {
		slog.Error("fatal", "err", err)
		os.Exit(1)
	}
}

func run() error {
	cfg, err := config.Load(os.Getenv)
	if err != nil {
		return fmt.Errorf("config: %w", err)
	}
	log := newLogger(cfg.LogLevel)
	slog.SetDefault(log)

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	if dir := filepath.Dir(cfg.DBPath); dir != "." {
		if err := os.MkdirAll(dir, 0o750); err != nil {
			return err
		}
	}
	st, err := store.Open(ctx, cfg.DBPath)
	if err != nil {
		return fmt.Errorf("open database %s: %w (if this is a permission error: the container runs as uid 65532, "+
			"so chown the mounted /data folder to 65532:65532, or run the container with --user matching the folder's owner)", cfg.DBPath, err)
	}
	defer st.Close()

	var stats app.Stats
	if cfg.StatsEnabled() {
		stats = bww.New(bww.Options{
			BaseURL: cfg.BWWAPIURL, Headers: cfg.BWWHeaders, Timeout: cfg.APITimeout, CacheTTL: cfg.StatsCacheTTL,
		})
	}

	var a *app.App
	opts := []bot.Option{
		bot.WithDefaultHandler(func(ctx context.Context, b *bot.Bot, u *models.Update) { a.Handle(ctx, b, u) }),
		bot.WithAllowedUpdates(bot.AllowedUpdates{models.AllowedUpdateMessage, models.AllowedUpdateEditedMessage, models.AllowedUpdateCallbackQuery}),
		bot.WithErrorsHandler(func(err error) { log.Warn("telegram", "err", err) }),
	}
	if cfg.TelegramAPIURL != "" {
		opts = append(opts, bot.WithServerURL(cfg.TelegramAPIURL))
	}
	b, err := bot.New(cfg.BotToken, opts...)
	if err != nil {
		return fmt.Errorf("connect to Telegram: %w", err)
	}
	me, err := b.GetMe(ctx)
	if err != nil {
		return fmt.Errorf("getMe: %w", err)
	}
	if err := checkSupportChat(ctx, b, cfg.SupportChatID, me.ID); err != nil {
		return err
	}
	// Another service (e.g. Livegram) may have set a webhook; polling doesn't work while one is set.
	// Pending updates are kept so messages sent during the switch aren't lost.
	if info, err := b.GetWebhookInfo(ctx); err == nil && info.URL != "" {
		log.Info("removing existing webhook so this bot can poll", "pending_updates", info.PendingUpdateCount)
		if _, err := b.DeleteWebhook(ctx, &bot.DeleteWebhookParams{}); err != nil {
			return fmt.Errorf("delete webhook: %w", err)
		}
	}
	a = app.New(b, st, stats, cfg, me.Username, log)
	if err := a.LoadSettings(ctx); err != nil {
		return fmt.Errorf("load settings: %w", err)
	}
	a.SetLifetime(ctx)
	if err := enablePlugins(a, cfg.Plugins); err != nil {
		return err
	}
	a.StartTopicScan(ctx)
	a.RunPlugins(ctx)
	setCommands(ctx, b, cfg, a.PluginBotCommands(), log)

	headerNames := make([]string, 0, len(cfg.BWWHeaders))
	for name := range cfg.BWWHeaders {
		headerNames = append(headerNames, name) // names only, never values
	}
	log.Info("started", "bot", me.Username, "support_chat", cfg.SupportChatID, "stats", cfg.StatsEnabled(),
		"stats_auth_headers", headerNames, "plugins", cfg.Plugins)
	if cfg.StatsEnabled() && len(headerNames) == 0 {
		log.Warn("BWW_API_URL is set but BWW_API_HEADERS is empty; the API will likely reject requests (Missing Header)")
	}
	b.Start(ctx) // blocks until SIGINT/SIGTERM
	a.Wait()
	log.Info("stopped")
	return nil
}

func newLogger(level string) *slog.Logger {
	var l slog.Level
	if err := l.UnmarshalText([]byte(level)); err != nil {
		l = slog.LevelInfo
	}
	return slog.New(slog.NewTextHandler(os.Stdout, &slog.HandlerOptions{Level: l}))
}

// checkSupportChat fails fast with a clear message if the group or the bot's rights are wrong.
func checkSupportChat(ctx context.Context, b *bot.Bot, chatID, botID int64) error {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	chat, err := b.GetChat(ctx, &bot.GetChatParams{ChatID: chatID})
	if err != nil {
		return fmt.Errorf("SUPPORT_CHAT_ID %d: can't read the chat (is the bot a member?): %w", chatID, err)
	}
	if !chat.IsForum {
		return fmt.Errorf("SUPPORT_CHAT_ID %d is not a forum: turn on Topics in the group settings", chatID)
	}
	member, err := b.GetChatMember(ctx, &bot.GetChatMemberParams{ChatID: chatID, UserID: botID})
	if err != nil {
		return fmt.Errorf("read the bot's rights in the support group: %w", err)
	}
	if member.Administrator == nil || !member.Administrator.CanManageTopics {
		return errors.New("the bot must be an admin of the support group with the Manage topics right")
	}
	if !member.Administrator.CanPinMessages {
		slog.Warn("bot can't pin messages in the support group; player cards won't be pinned")
	}
	return nil
}

// available lists the optional plugins this build knows. Enable them with PLUGINS=name,other.
var available = map[string]func() plugin.Plugin{
	"checkgames": checkgames.New,
	"topgifs":    topgifs.New,
}

func enablePlugins(a *app.App, names []string) error {
	var ps []plugin.Plugin
	for _, n := range names {
		newPlugin, ok := available[n]
		if !ok {
			return fmt.Errorf("PLUGINS: unknown plugin %q", n)
		}
		ps = append(ps, newPlugin())
	}
	return a.EnablePlugins(ps...)
}

func setCommands(ctx context.Context, b *bot.Bot, cfg config.Config, pluginCmds []models.BotCommand, log *slog.Logger) {
	var public []models.BotCommand
	if cfg.StatsEnabled() {
		public = []models.BotCommand{
			{Command: "stats", Description: "Black Werewolf stats (yours, or reply to someone)"},
			{Command: "groupstats", Description: "Games played and top players in this group"},
			{Command: "topplayers", Description: "Most active players in the last 7 days"},
			{Command: "live", Description: "The game running right now"},
		}
	}
	staff := []models.BotCommand{
		{Command: "close", Description: "Close this ticket"},
		{Command: "ban", Description: "Ban this user, or /ban <id> [reason]"},
		{Command: "unban", Description: "Unban this user, or /unban <id>"},
		{Command: "banned", Description: "List banned users"},
		{Command: "refresh", Description: "Reload the player card"},
		{Command: "info", Description: "Who this ticket belongs to"},
		{Command: "link", Description: "Link this topic to a user: /link [id]"},
		{Command: "delete", Description: "Reply to a message: delete it here and for the user (/d)"},
		{Command: "makeprivate", Description: "Reply to a message: remove it for the user, keep it as a note"},
		{Command: "tickets", Description: "Ticket counts"},
		{Command: "settings", Description: "Show settings"},
		{Command: "setgroup", Description: "Set your Werewolf group: /setgroup <id>"},
		{Command: "setgreeting", Description: "Set the /start message"},
		{Command: "setautoreply", Description: "Set the new-ticket auto-reply, or off"},
		{Command: "ping", Description: "Check the bot is running"},
		{Command: "scan", Description: "Look for old (Livegram) ticket topics again"},
		{Command: "cleanupnotes", Description: "Remove notes an earlier scan left in old topics"},
		{Command: "help", Description: "Staff commands"},
	}
	staff = append(staff, pluginCmds...)
	staff = append(staff, public...)
	if _, err := b.SetMyCommands(ctx, &bot.SetMyCommandsParams{Commands: public, Scope: &models.BotCommandScopeDefault{}}); err != nil {
		log.Warn("set public commands", "err", err)
	}
	if _, err := b.SetMyCommands(ctx, &bot.SetMyCommandsParams{
		Commands: staff, Scope: &models.BotCommandScopeChat{ChatID: cfg.SupportChatID},
	}); err != nil {
		log.Warn("set staff commands", "err", err)
	}
}
