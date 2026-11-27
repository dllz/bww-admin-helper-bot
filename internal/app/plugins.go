package app

import (
	"context"
	"errors"
	"fmt"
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

func (h *pluginHost) Post(ctx context.Context, threadID int, text string) error {
	if h.app.send(ctx, h.app.cfg.SupportChatID, threadID, text, true) == nil {
		return errors.New("send failed")
	}
	return nil
}

func (h *pluginHost) SendPrivate(ctx context.Context, userID int64, text string) error {
	_, err := withRetry(ctx, func() (*models.Message, error) {
		return h.app.tg.SendMessage(ctx, &bot.SendMessageParams{
			ChatID: userID, Text: text, ParseMode: models.ParseModeHTML,
			LinkPreviewOptions: &models.LinkPreviewOptions{IsDisabled: bot.True()},
		})
	})
	if errors.Is(err, bot.ErrorForbidden) || errContains(err, "chat not found") {
		return plugin.ErrCannotMessage
	}
	return err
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
