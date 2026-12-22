// Package app routes Telegram updates: the ticket relay, staff commands and stats commands.
package app

import (
	"context"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"

	"github.com/go-telegram/bot"
	"github.com/go-telegram/bot/models"

	"github.com/dllz/bww-admin-helper-bot/internal/bww"
	"github.com/dllz/bww-admin-helper-bot/internal/config"
	"github.com/dllz/bww-admin-helper-bot/internal/plugin"
	"github.com/dllz/bww-admin-helper-bot/internal/store"
)

// Stats is what the app needs from the Black Werewolf API (nil when stats are off).
type Stats interface {
	PlayerSummary(ctx context.Context, userID, groupID int64) (*bww.Summary, error)
	PlayerStats(ctx context.Context, userID int64) (*bww.PlayerStats, error)
	Player(ctx context.Context, userID int64) (*bww.Player, error)
	Group(ctx context.Context, chatID int64) (*bww.Group, error)
	GamesPlayed(ctx context.Context, chatID int64) (int64, bool, error)
	LiveGame(ctx context.Context, chatID int64) (*bww.LiveGame, error)
	GamesSince(ctx context.Context, chatID int64, since time.Time) (*bww.GroupGames, error)
}

// App holds the bot's dependencies.
type App struct {
	tg          Telegram
	st          *store.Store
	stats       Stats
	cfg         config.Config
	botUsername string
	log         *slog.Logger
	now         func() time.Time

	locks  sync.Map // user id -> *sync.Mutex; serialises topic creation per user
	gates  sync.Map // user id -> *sync.Mutex; serialises the captcha per user
	hinted sync.Map // thread id -> true once the "topic not linked" hint was posted

	showing   sync.Map // user id -> *sync.Mutex; serialises what is shown in their ticket
	exchanges sync.Map // user id -> *exchange, the last message of their ticket if it's one

	setMu sync.RWMutex
	set   settings

	chats   sync.Map   // chat id -> knownChat, as stored
	chatsMu sync.Mutex // held while the admin chats are changed

	startedAt time.Time
	inline    bool     // inline mode is on in @BotFather
	members   sync.Map // user id -> until when they count as a support group member

	plugins    []plugin.Plugin
	pluginCmds map[string]pluginCommand
	scanning   atomic.Bool
	cleaning   atomic.Bool
	lifetime   context.Context // cancelled on shutdown; used by background work started from commands

	// background runs work that must not hold up the relay (card refreshes).
	// Tests replace it to run inline.
	background func(func())
	bgWG       sync.WaitGroup
}

// New wires an App. stats may be nil.
func New(tg Telegram, st *store.Store, stats Stats, cfg config.Config, botUsername string, log *slog.Logger) *App {
	a := &App{tg: tg, st: st, stats: stats, cfg: cfg, botUsername: botUsername, log: log, now: time.Now,
		startedAt: time.Now(), lifetime: context.Background()}
	a.background = func(f func()) {
		a.bgWG.Add(1)
		go func() { defer a.bgWG.Done(); f() }()
	}
	return a
}

// SetLifetime gives the app a context that is cancelled on shutdown.
func (a *App) SetLifetime(ctx context.Context) { a.lifetime = ctx }

// Wait blocks until background work has finished (used on shutdown).
func (a *App) Wait() { a.bgWG.Wait() }

func (a *App) lock(userID int64) func() { return lockIn(&a.locks, userID) }

func lockIn(locks *sync.Map, userID int64) func() {
	m, _ := locks.LoadOrStore(userID, &sync.Mutex{})
	mu := m.(*sync.Mutex)
	mu.Lock()
	return mu.Unlock
}

// Handle is the bot.HandlerFunc for every update.
func (a *App) Handle(ctx context.Context, _ *bot.Bot, u *models.Update) {
	defer func() {
		if r := recover(); r != nil {
			a.log.Error("panic handling update", "update", u.ID, "panic", r)
		}
	}()
	switch {
	case u.Message != nil:
		a.onMessage(ctx, u.Message)
	case u.EditedMessage != nil:
		a.onEdit(ctx, u.EditedMessage)
	case u.CallbackQuery != nil:
		a.onCallback(ctx, u.CallbackQuery)
	case u.MyChatMember != nil:
		a.onMembership(ctx, u.MyChatMember)
	case u.ChannelPost != nil:
		a.seeChat(ctx, u.ChannelPost.Chat)
	case u.InlineQuery != nil:
		a.onInline(ctx, u.InlineQuery)
	}
}

func (a *App) onMessage(ctx context.Context, m *models.Message) {
	if m.MigrateToChatID != 0 {
		a.chatMoved(ctx, m.Chat.ID, m.MigrateToChatID)
		return
	}
	a.seeChat(ctx, m.Chat)
	if m.PinnedMessage != nil {
		a.pluginPinned(ctx, m)
	}
	switch {
	case m.Chat.Type == models.ChatTypePrivate:
		a.onPrivate(ctx, m)
	case m.Chat.ID == a.cfg.SupportChatID:
		a.onSupport(ctx, m)
	case a.isCommandChat(m.Chat.ID):
		a.onCommandChat(ctx, m)
	case m.Chat.Type == models.ChatTypeGroup || m.Chat.Type == models.ChatTypeSupergroup:
		if name, args, ok := command(m.Text, a.botUsername); ok && !a.gameGroupCommand(ctx, m, name, args) && !a.publicCommand(ctx, m, name, args) {
			a.statsCommand(ctx, m, name, args, m.Chat.ID, 0)
		}
	}
}

func (a *App) onEdit(ctx context.Context, m *models.Message) {
	switch {
	case m.Chat.Type == models.ChatTypePrivate:
		a.userEdit(ctx, m)
	case m.Chat.ID == a.cfg.SupportChatID && m.MessageThreadID != 0 && a.isStaff(m):
		a.staffEdit(ctx, m)
	}
}

func (a *App) onPrivate(ctx context.Context, m *models.Message) {
	if m.From == nil || m.From.IsBot {
		return
	}
	if ban, err := a.st.GetBan(ctx, m.From.ID); err != nil {
		a.log.Error("ban lookup", "err", err)
		return
	} else if ban != nil {
		return
	}
	// "/start something" comes from a plugin's link, so it's delivered like any other message.
	if name, args, ok := command(m.Text, a.botUsername); ok && name == "start" && args == "" {
		a.answer(ctx, m, a.greeting(), false)
		return
	}
	if a.captchaGate(ctx, m) {
		a.deliverPrivate(ctx, m)
	}
}

// deliverPrivate handles a private message from someone who may write to the bot.
func (a *App) deliverPrivate(ctx context.Context, m *models.Message) {
	name, args, isCmd := command(m.Text, a.botUsername)
	if a.pluginPrivate(ctx, m) != "" {
		return
	}
	if isCmd {
		switch name {
		case "start":
			a.answer(ctx, m, a.greeting(), false)
			return
		case "stats", "groupstats", "topplayers", "live":
			a.statsCommand(ctx, m, name, args, a.werewolfGroup(), 0)
			return
		}
	}
	if copyable(m) {
		a.userMessage(ctx, m, false)
	}
	if isCmd { // the message still went to the ticket, in case it was meant for the team
		a.suggest(ctx, m, name, args, a.playerCommandNames())
	}
}

// isStaff accepts human members and anonymous admins posting as the group (the message is from a staff group).
func (a *App) isStaff(m *models.Message) bool {
	if m.SenderChat != nil {
		return m.SenderChat.ID == m.Chat.ID
	}
	return m.From != nil && !m.From.IsBot
}

func (a *App) senderID(m *models.Message) int64 {
	if m.From != nil {
		return m.From.ID
	}
	return 0
}

// send posts an HTML (or plain) message; errors are logged, never returned.
func (a *App) send(ctx context.Context, chatID int64, threadID int, text string, html bool) *models.Message {
	return a.sendAs(ctx, chatID, threadID, text, html, false)
}

// sendAs is send, without a sound if quiet is set.
func (a *App) sendAs(ctx context.Context, chatID int64, threadID int, text string, html, quiet bool) *models.Message {
	p := &bot.SendMessageParams{ChatID: chatID, MessageThreadID: threadID, Text: text, DisableNotification: quiet,
		LinkPreviewOptions: &models.LinkPreviewOptions{IsDisabled: bot.True()}}
	if html {
		p.ParseMode = models.ParseModeHTML
	}
	msg, err := withRetry(ctx, func() (*models.Message, error) { return a.tg.SendMessage(ctx, p) })
	if err != nil {
		a.log.Warn("send failed", "chat", chatID, "err", err)
		return nil
	}
	return msg
}

// reply answers a message in the same chat and topic.
func (a *App) reply(ctx context.Context, m *models.Message, text string, html bool) {
	a.replyWith(ctx, m, text, html, nil)
}

// replyWith is reply with buttons (nil for none).
func (a *App) replyWith(ctx context.Context, m *models.Message, text string, html bool, markup models.ReplyMarkup) {
	p := &bot.SendMessageParams{
		ChatID: m.Chat.ID, Text: text, ReplyMarkup: markup,
		ReplyParameters:    &models.ReplyParameters{MessageID: m.ID, AllowSendingWithoutReply: true},
		LinkPreviewOptions: &models.LinkPreviewOptions{IsDisabled: bot.True()},
	}
	if m.IsTopicMessage {
		p.MessageThreadID = m.MessageThreadID
	}
	if html {
		p.ParseMode = models.ParseModeHTML
	}
	if _, err := withRetry(ctx, func() (*models.Message, error) { return a.tg.SendMessage(ctx, p) }); err != nil {
		a.log.Warn("reply failed", "chat", m.Chat.ID, "err", err)
	}
}
