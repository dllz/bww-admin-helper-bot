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
	"slices"
	"syscall"
	"time"

	"github.com/go-telegram/bot"
	"github.com/go-telegram/bot/models"

	"github.com/dllz/bww-admin-helper-bot/internal/aicheck"
	"github.com/dllz/bww-admin-helper-bot/internal/app"
	"github.com/dllz/bww-admin-helper-bot/internal/bww"
	"github.com/dllz/bww-admin-helper-bot/internal/config"
	"github.com/dllz/bww-admin-helper-bot/internal/extract"
	"github.com/dllz/bww-admin-helper-bot/internal/plugin"
	"github.com/dllz/bww-admin-helper-bot/internal/plugins/checkgames"
	"github.com/dllz/bww-admin-helper-bot/internal/plugins/events"
	"github.com/dllz/bww-admin-helper-bot/internal/plugins/piccontest"
	"github.com/dllz/bww-admin-helper-bot/internal/plugins/pinner"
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
		bot.WithAllowedUpdates(bot.AllowedUpdates{models.AllowedUpdateMessage, models.AllowedUpdateEditedMessage, models.AllowedUpdateCallbackQuery, models.AllowedUpdateInlineQuery,
			models.AllowedUpdateMyChatMember, models.AllowedUpdateChannelPost}),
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
	a.SetInline(me.SupportsInlineQueries)
	if !me.SupportsInlineQueries {
		log.Info("inline command search is off; to turn it on, send /setinline to @BotFather and restart the bot (/find works either way)")
	}
	if err := enablePlugins(a, cfg); err != nil {
		return err
	}
	a.StartTopicScan(ctx)
	a.RunPlugins(ctx)
	setCommands(ctx, b, cfg, a, log)
	a.AnnounceChanges(ctx)

	headerNames := make([]string, 0, len(cfg.BWWHeaders))
	for name := range cfg.BWWHeaders {
		headerNames = append(headerNames, name) // names only, never values
	}
	log.Info("started", "bot", me.Username, "support_chat", cfg.SupportChatID, "admin_chats", a.AdminChats(), "stats", cfg.StatsEnabled(),
		"stats_auth_headers", headerNames, "plugins", pluginNames(cfg.Plugins))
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

// newPlugin makes a plugin. reader reads free text in its forms and may be nil.
type newPlugin func(cfg config.Config, reader extract.Reader) (plugin.Plugin, error)

type namedPlugin struct {
	name string
	new  newPlugin
}

// available lists the optional plugins this build knows. Enable them with PLUGINS=name,other, or all of them,
// also ones added later, with PLUGINS=all. The order counts: a player's message goes to the first that wants it.
var available = []namedPlugin{
	{"checkgames", func(config.Config, extract.Reader) (plugin.Plugin, error) { return checkgames.New(), nil }},
	{"topgifs", func(_ config.Config, r extract.Reader) (plugin.Plugin, error) { return topgifs.New(r), nil }},
	{"piccontest", newPicContest},
	{"events", func(_ config.Config, r extract.Reader) (plugin.Plugin, error) { return events.New(r), nil }},
	{"pinner", func(config.Config, extract.Reader) (plugin.Plugin, error) { return pinner.New(), nil }},
}

const allPlugins = "all"

// pluginNames is what PLUGINS stands for: the names in it, or every plugin if one of them is "all".
func pluginNames(names []string) []string {
	if !slices.Contains(names, allPlugins) {
		return names
	}
	var out []string
	for _, p := range available {
		out = append(out, p.name)
	}
	return out
}

// newReader sets up reading free text with Groq, or returns nil if there's no key.
func newReader(cfg config.Config) extract.Reader {
	if cfg.GroqKey == "" {
		return nil
	}
	return extract.NewGroq(cfg.GroqKey, cfg.GroqModel, slog.Default())
}

// newPicContest sets up the AI checks there are credentials for.
func newPicContest(cfg config.Config, _ extract.Reader) (plugin.Plugin, error) {
	var checkers []aicheck.Checker
	if cfg.OpenAIKey != "" {
		checkers = append(checkers, aicheck.NewOpenAI(cfg.OpenAIKey))
	}
	if cfg.GoogleCredentialsFile != "" {
		key, err := os.ReadFile(cfg.GoogleCredentialsFile)
		if err != nil {
			return nil, fmt.Errorf("GOOGLE_APPLICATION_CREDENTIALS: %w", err)
		}
		g, err := aicheck.NewGoogle(key, cfg.GoogleProject)
		if err != nil {
			return nil, fmt.Errorf("GOOGLE_APPLICATION_CREDENTIALS: %w", err)
		}
		checkers = append(checkers, g)
	}
	if cfg.SightengineUser != "" {
		checkers = append(checkers, aicheck.NewSightengine(cfg.SightengineUser, cfg.SightengineSecret))
	}
	return piccontest.New(checkers...), nil
}

func enablePlugins(a *app.App, cfg config.Config) error {
	var ps []plugin.Plugin
	reader := newReader(cfg) // shared: Groq's limits count for all plugins together
	for _, n := range pluginNames(cfg.Plugins) {
		i := slices.IndexFunc(available, func(p namedPlugin) bool { return p.name == n })
		if i < 0 {
			return fmt.Errorf("PLUGINS: unknown plugin %q", n)
		}
		p, err := available[i].new(cfg, reader)
		if err != nil {
			return fmt.Errorf("plugin %s: %w", n, err)
		}
		ps = append(ps, p)
	}
	linkPlugins(ps)
	return a.EnablePlugins(ps...)
}

func setCommands(ctx context.Context, b *bot.Bot, cfg config.Config, a *app.App, log *slog.Logger) {
	type menu struct {
		who      string
		commands []models.BotCommand
		scope    models.BotCommandScope
	}
	menus := []menu{
		{"public", a.PublicBotCommands(false), &models.BotCommandScopeDefault{}},
		{"groups", a.PublicBotCommands(false), &models.BotCommandScopeAllGroupChats{}},
		{"private", a.PublicBotCommands(true), &models.BotCommandScopeAllPrivateChats{}},
		{"staff", a.StaffBotCommands(), &models.BotCommandScopeChat{ChatID: cfg.SupportChatID}},
	}
	for _, id := range a.AdminChats() {
		a.SetStaffMenu(ctx, id)
	}
	for _, menu := range menus {
		if _, err := b.SetMyCommands(ctx, &bot.SetMyCommandsParams{Commands: menu.commands, Scope: menu.scope}); err != nil {
			log.Warn("set commands", "menu", menu.who, "err", err)
		}
	}
	// A menu an earlier service set for group admins would hide the one for groups.
	if _, err := b.DeleteMyCommands(ctx, &bot.DeleteMyCommandsParams{Scope: &models.BotCommandScopeAllChatAdministrators{}}); err != nil {
		log.Warn("remove old commands", "err", err)
	}
}

// linkPlugins connects the plugins that are on: a picture contest can end when a special starts, a pin with
// either of them, and the reminders of specials are pinned by the pinner.
func linkPlugins(ps []plugin.Plugin) {
	var contests *piccontest.Plugin
	var specials *events.Plugin
	var pins *pinner.Plugin
	for _, p := range ps {
		switch p := p.(type) {
		case *piccontest.Plugin:
			contests = p
		case *events.Plugin:
			specials = p
		case *pinner.Plugin:
			pins = p
		}
	}
	if contests != nil && specials != nil {
		contests.FollowSpecials(specials.Start)
	}
	if pins != nil && specials != nil {
		pins.FollowSpecials(specials)
		specials.PinWith(pins)
	}
	if pins != nil && contests != nil {
		pins.FollowContest(contests.Running)
	}
}
