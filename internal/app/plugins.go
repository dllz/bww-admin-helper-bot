package app

import (
	"context"
	"errors"
	"fmt"
	"html"
	"log/slog"
	"strings"
	"time"

	"github.com/go-telegram/bot"
	"github.com/go-telegram/bot/models"

	"github.com/dllz/bww-admin-helper-bot/internal/plugin"
	"github.com/dllz/bww-admin-helper-bot/internal/store"
)

// coreCommands can't be taken by plugins.
var coreCommands = map[string]bool{
	"start": true, "help": true, "ping": true, "close": true, "ban": true, "unban": true, "banned": true,
	"tickets": true, "info": true, "refresh": true, "link": true, "scan": true, "cleanupnotes": true, "settings": true,
	"setgroup": true, "setgreeting": true, "setautoreply": true,
	"stats": true, "groupstats": true, "topplayers": true, "live": true,
}

type pluginCommand struct {
	plugin string
	cmd    plugin.Command
}

// EnablePlugins initialises plugins and registers their commands.
func (a *App) EnablePlugins(plugins ...plugin.Plugin) error {
	if a.pluginCmds == nil {
		a.pluginCmds = map[string]pluginCommand{}
	}
	for _, p := range plugins {
		for _, c := range p.Commands() {
			name := strings.ToLower(c.Name)
			if coreCommands[name] {
				return fmt.Errorf("plugin %s: /%s is a core command", p.Name(), name)
			}
			if other, ok := a.pluginCmds[name]; ok {
				return fmt.Errorf("plugin %s: /%s is already used by plugin %s", p.Name(), name, other.plugin)
			}
			a.pluginCmds[name] = pluginCommand{plugin: p.Name(), cmd: c}
		}
		p.Init(&pluginHost{app: a, name: p.Name()})
		a.plugins = append(a.plugins, p)
	}
	return nil
}

// RunPlugins starts the plugins' background work.
func (a *App) RunPlugins(ctx context.Context) {
	for _, p := range a.plugins {
		a.bgWG.Add(1)
		go func(p plugin.Plugin) {
			defer a.bgWG.Done()
			if err := p.Run(ctx); err != nil && !errors.Is(err, context.Canceled) {
				a.log.Error("plugin stopped", "plugin", p.Name(), "err", err)
			}
		}(p)
	}
}

// PluginBotCommands lists plugin commands for Telegram's command menu.
func (a *App) PluginBotCommands() []models.BotCommand {
	var out []models.BotCommand
	for _, p := range a.plugins {
		for _, c := range p.Commands() {
			out = append(out, models.BotCommand{Command: strings.ToLower(c.Name), Description: c.Description})
		}
	}
	return out
}

func (a *App) pluginHelp() string {
	var lines []string
	for _, p := range a.plugins {
		for _, c := range p.Commands() {
			if c.Help != "" {
				lines = append(lines, c.Help)
			}
		}
	}
	if len(lines) == 0 {
		return ""
	}
	return "\n\nPlugins:\n" + strings.Join(lines, "\n")
}

// pluginCommand runs a plugin command; it reports whether name was one.
func (a *App) pluginCommand(ctx context.Context, m *models.Message, t *store.Ticket, name, args string) bool {
	pc, ok := a.pluginCmds[name]
	if !ok {
		return false
	}
	if pc.cmd.AdminOnly && !a.isAdmin(ctx, m) {
		a.reply(ctx, m, "Only admins of this group can use /"+name+".", false)
		return true
	}
	call := &plugin.Call{Msg: m, Args: args}
	if t != nil {
		call.Ticket = &plugin.Ticket{UserID: t.UserID, ThreadID: t.ThreadID, Name: t.FullName}
	}
	pc.cmd.Handle(ctx, call)
	return true
}

// pluginHost implements plugin.Host for one plugin.
type pluginHost struct {
	app  *App
	name string
}

func (h *pluginHost) Reply(ctx context.Context, m *models.Message, text string) {
	h.app.reply(ctx, m, text, true)
}

// markup turns plugin buttons into one row of inline buttons; their data starts with the plugin's name.
func (h *pluginHost) markup(buttons []plugin.Button) models.ReplyMarkup {
	if len(buttons) == 0 {
		return nil
	}
	row := make([]models.InlineKeyboardButton, len(buttons))
	for i, b := range buttons {
		row[i] = models.InlineKeyboardButton{Text: b.Text, CallbackData: h.name + ":" + b.Data}
	}
	return &models.InlineKeyboardMarkup{InlineKeyboard: [][]models.InlineKeyboardButton{row}}
}

func (h *pluginHost) sendHTML(ctx context.Context, chatID int64, threadID int, text string, buttons []plugin.Button) error {
	return h.sendReply(ctx, chatID, threadID, 0, text, buttons)
}

// sendReply sends an HTML message, as a reply to replyTo when it isn't 0.
func (h *pluginHost) sendReply(ctx context.Context, chatID int64, threadID, replyTo int, text string, buttons []plugin.Button) error {
	p := &bot.SendMessageParams{
		ChatID: chatID, MessageThreadID: threadID, Text: text, ParseMode: models.ParseModeHTML,
		LinkPreviewOptions: &models.LinkPreviewOptions{IsDisabled: bot.True()}, ReplyMarkup: h.markup(buttons),
	}
	if replyTo != 0 {
		p.ReplyParameters = &models.ReplyParameters{MessageID: replyTo, AllowSendingWithoutReply: true}
	}
	_, err := withRetry(ctx, func() (*models.Message, error) { return h.app.tg.SendMessage(ctx, p) })
	return err
}

func (h *pluginHost) Post(ctx context.Context, threadID int, text string, buttons ...plugin.Button) error {
	err := h.sendHTML(ctx, h.app.cfg.SupportChatID, threadID, text, buttons)
	if err != nil {
		h.Log().Warn("post failed", "thread", threadID, "err", err)
	}
	return err
}

func (h *pluginHost) SendPrivate(ctx context.Context, userID int64, text string, buttons ...plugin.Button) error {
	err := h.sendHTML(ctx, userID, 0, text, buttons)
	if errors.Is(err, bot.ErrorForbidden) || errContains(err, "chat not found") {
		return plugin.ErrCannotMessage
	}
	if err != nil {
		return err
	}
	h.mirror(ctx, userID, 0, text, buttons)
	return nil
}

func (h *pluginHost) ReplyPrivate(ctx context.Context, m *models.Message, text string, buttons ...plugin.Button) error {
	err := h.sendReply(ctx, m.Chat.ID, 0, m.ID, text, buttons)
	if errors.Is(err, bot.ErrorForbidden) || errContains(err, "chat not found") {
		return plugin.ErrCannotMessage
	}
	if err != nil {
		return err
	}
	topicMsg, _ := h.app.st.TopicMsgFor(ctx, m.Chat.ID, m.ID)
	h.mirror(ctx, m.Chat.ID, topicMsg, text, buttons)
	return nil
}

// mirror shows a plugin's private message in the user's ticket, so staff can follow the conversation.
func (h *pluginHost) mirror(ctx context.Context, userID int64, replyTo int, text string, buttons []plugin.Button) {
	t, err := h.app.st.TicketByUser(ctx, userID)
	if err != nil || t == nil || t.ThreadID == 0 {
		return
	}
	note := "🤖 <i>The bot sent the user:</i>\n\n" + text
	if len(buttons) > 0 {
		names := make([]string, len(buttons))
		for i, b := range buttons {
			names[i] = "[" + html.EscapeString(b.Text) + "]"
		}
		note += "\n" + strings.Join(names, " ")
	}
	if err := h.sendReply(ctx, h.app.cfg.SupportChatID, t.ThreadID, replyTo, note, nil); err != nil {
		h.Log().Info("show private message in ticket", "user", userID, "err", err)
	}
}

func (h *pluginHost) Edit(ctx context.Context, chatID int64, messageID int, text string, buttons ...plugin.Button) error {
	_, err := h.app.tg.EditMessageText(ctx, &bot.EditMessageTextParams{
		ChatID: chatID, MessageID: messageID, Text: text, ParseMode: models.ParseModeHTML,
		LinkPreviewOptions: &models.LinkPreviewOptions{IsDisabled: bot.True()}, ReplyMarkup: h.markup(buttons),
	})
	if notModified(err) {
		return nil
	}
	return err
}

func (h *pluginHost) Relay(ctx context.Context, m *models.Message) {
	if m.From != nil && copyable(m) {
		h.app.userMessage(ctx, m)
	}
}

func (h *pluginHost) IsAdmin(ctx context.Context, userID int64) bool {
	return h.app.isAdminID(ctx, userID)
}

func (h *pluginHost) WerewolfGroup() int64 { return h.app.werewolfGroup() }

// pluginPrivate offers a private message to plugins; true means one of them handled it.
func (a *App) pluginPrivate(ctx context.Context, m *models.Message) bool {
	for _, p := range a.plugins {
		if ph, ok := p.(plugin.PrivateHandler); ok && ph.HandlePrivate(ctx, m) {
			return true
		}
	}
	return false
}

// onCallback passes a button press to the plugin whose name the button's data starts with.
// The press is always answered, so the button stops spinning.
func (a *App) onCallback(ctx context.Context, q *models.CallbackQuery) {
	notice := ""
	defer func() {
		if _, err := a.tg.AnswerCallbackQuery(ctx, &bot.AnswerCallbackQueryParams{CallbackQueryID: q.ID, Text: notice}); err != nil {
			a.log.Info("answer callback", "err", err)
		}
	}()
	name, data, ok := strings.Cut(q.Data, ":")
	if !ok {
		return
	}
	var chatID int64
	var msgID int
	switch {
	case q.Message.Message != nil:
		chatID, msgID = q.Message.Message.Chat.ID, q.Message.Message.ID
	case q.Message.InaccessibleMessage != nil:
		chatID, msgID = q.Message.InaccessibleMessage.Chat.ID, q.Message.InaccessibleMessage.MessageID
	default:
		return
	}
	private := chatID == q.From.ID
	if private {
		if ban, _ := a.st.GetBan(ctx, q.From.ID); ban != nil {
			return
		}
	} else if chatID != a.cfg.SupportChatID {
		return
	}
	for _, p := range a.plugins {
		ch, ok := p.(plugin.CallbackHandler)
		if !ok || p.Name() != name {
			continue
		}
		notice = ch.HandleCallback(ctx, &plugin.Callback{
			Data: data, UserID: q.From.ID, UserName: fullName(&q.From), ChatID: chatID, MessageID: msgID,
			Private: private, InSupportGroup: chatID == a.cfg.SupportChatID,
		})
		return
	}
}

func ticketView(t *store.Ticket, err error) (*plugin.Ticket, error) {
	if err != nil || t == nil {
		return nil, err
	}
	return &plugin.Ticket{UserID: t.UserID, ThreadID: t.ThreadID, Name: t.FullName}, nil
}

func (h *pluginHost) TicketByThread(ctx context.Context, threadID int) (*plugin.Ticket, error) {
	return ticketView(h.app.st.TicketByThread(ctx, threadID))
}

func (h *pluginHost) TicketByUser(ctx context.Context, userID int64) (*plugin.Ticket, error) {
	return ticketView(h.app.st.TicketByUser(ctx, userID))
}

func (h *pluginHost) Stats() plugin.Stats {
	if h.app.stats == nil {
		return nil
	}
	return h.app.stats
}

func (h *pluginHost) Data() plugin.KV   { return pluginKV{st: h.app.st, plugin: h.name} }
func (h *pluginHost) Log() *slog.Logger { return h.app.log.With("plugin", h.name) }
func (h *pluginHost) Now() time.Time    { return h.app.now() }

type pluginKV struct {
	st     *store.Store
	plugin string
}

func (k pluginKV) Get(ctx context.Context, key string) (string, bool, error) {
	return k.st.PluginGet(ctx, k.plugin, key)
}
func (k pluginKV) Set(ctx context.Context, key, value string) error {
	return k.st.PluginSet(ctx, k.plugin, key, value)
}
func (k pluginKV) Delete(ctx context.Context, key string) error {
	return k.st.PluginDelete(ctx, k.plugin, key)
}
func (k pluginKV) List(ctx context.Context, prefix string) (map[string]string, error) {
	return k.st.PluginList(ctx, k.plugin, prefix)
}
