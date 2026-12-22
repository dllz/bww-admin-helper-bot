package app

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/go-telegram/bot"
	"github.com/go-telegram/bot/models"

	"github.com/dllz/bww-admin-helper-bot/internal/plugin"
	"github.com/dllz/bww-admin-helper-bot/internal/store"
)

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
		if pc, ok := p.(plugin.PublicCommander); ok {
			for _, c := range pc.PublicCommands() {
				if coreCommands[strings.ToLower(c.Name)] {
					return fmt.Errorf("plugin %s: /%s is a core command", p.Name(), c.Name)
				}
			}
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

// pluginCommand runs a plugin command; it reports whether name was one.
func (a *App) pluginCommand(ctx context.Context, m *models.Message, t *store.Ticket, name, args string) bool {
	pc, ok := a.pluginCmds[name]
	if !ok {
		return false
	}
	if pc.cmd.AdminOnly && !a.isAdmin(ctx, m) {
		a.reply(ctx, m, "Only members of this group can use /"+name+".", false)
		return true
	}
	call := &plugin.Call{Msg: m, Args: args, SupportChat: a.cfg.SupportChatID}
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

// markup turns plugin buttons into inline buttons; their data starts with the plugin's name.
func (h *pluginHost) markup(buttons []plugin.Button) models.ReplyMarkup {
	if len(buttons) == 0 {
		return nil
	}
	rows := [][]models.InlineKeyboardButton{nil}
	for i, b := range buttons {
		if b.NewRow && i > 0 {
			rows = append(rows, nil)
		}
		last := len(rows) - 1
		button := models.InlineKeyboardButton{Text: b.Text, URL: b.URL, Style: string(b.Style)}
		if b.URL == "" {
			button.CallbackData = h.name + ":" + b.Data
		}
		rows[last] = append(rows[last], button)
	}
	return &models.InlineKeyboardMarkup{InlineKeyboard: rows}
}

func (h *pluginHost) sendHTML(ctx context.Context, chatID int64, threadID int, text string, buttons []plugin.Button) (*models.Message, error) {
	return h.sendReply(ctx, chatID, threadID, 0, text, buttons)
}

// sendReply sends an HTML message, as a reply to replyTo when it isn't 0.
func (h *pluginHost) sendReply(ctx context.Context, chatID int64, threadID, replyTo int, text string, buttons []plugin.Button) (msg *models.Message, err error) {
	defer func() { noteSent(ctx, chatID, err) }()
	if r := rerunOf(ctx); r != nil && r.user == chatID && r.total == 0 && replyTo == 0 {
		replyTo = r.replyTo // so the player sees which old message this is about
	}
	p := &bot.SendMessageParams{
		ChatID: chatID, MessageThreadID: threadID, Text: text, ParseMode: models.ParseModeHTML,
		LinkPreviewOptions: &models.LinkPreviewOptions{IsDisabled: bot.True()}, ReplyMarkup: h.markup(buttons),
	}
	if replyTo != 0 {
		p.ReplyParameters = &models.ReplyParameters{MessageID: replyTo, AllowSendingWithoutReply: true}
	}
	return h.app.sendFormatted(ctx, p)
}

// sendFormatted sends an HTML message, without the times or custom emojis in it if Telegram refuses those.
func (a *App) sendFormatted(ctx context.Context, p *bot.SendMessageParams) (*models.Message, error) {
	send := func() (*models.Message, error) { return a.tg.SendMessage(ctx, p) }
	msg, err := withRetry(ctx, send)
	if oldServer(err) {
		p.Text = reTime.ReplaceAllString(p.Text, "")
		msg, err = withRetry(ctx, send)
	}
	if refusedEmojis(err, p.Text) {
		p.Text = reEmoji.ReplaceAllString(p.Text, "")
		return withRetry(ctx, send)
	}
	return msg, err
}

// reEmoji matches the tags around custom emojis, which leaves the ordinary ones in them.
var reEmoji = regexp.MustCompile(`</?tg-emoji[^>]*>`)

// refusedEmojis reports whether a message may have been refused for its custom emojis, which only some
// bots can use.
func refusedEmojis(err error, text string) bool {
	return errors.Is(err, bot.ErrorBadRequest) && !topicGone(err) && !notModified(err) && reEmoji.MatchString(text)
}

// lostEmojis reports whether Telegram left the custom emojis out of a message.
func lostEmojis(text string, m *models.Message) bool {
	return reEmoji.MatchString(text) && (m == nil || !slices.ContainsFunc(m.Entities, func(e models.MessageEntity) bool {
		return e.Type == models.MessageEntityTypeCustomEmoji
	}))
}

func (h *pluginHost) SendRich(ctx context.Context, chatID int64, threadID, messageID int, text string, buttons ...plugin.Button) (int, bool, error) {
	if chatID == 0 {
		chatID = h.app.cfg.SupportChatID
	}
	if messageID != 0 {
		msg, err := h.editHTML(ctx, chatID, messageID, text, buttons)
		return messageID, err == nil && lostEmojis(text, msg), err
	}
	msg, err := h.sendHTML(ctx, chatID, threadID, text, buttons)
	if topicGone(err) {
		return 0, false, plugin.ErrTopicGone
	}
	if err != nil {
		return 0, false, err
	}
	return msg.ID, lostEmojis(text, msg), nil
}

// reTime matches the tags that show a time in the reader's own time zone.
var reTime = regexp.MustCompile(`</?tg-time[^>]*>`)

// oldServer reports whether a self-hosted Bot API server is too old to know <tg-time>.
func oldServer(err error) bool { return errContains(err, "tg-time") }

func (h *pluginHost) Send(ctx context.Context, chatID int64, threadID int, text string, buttons ...plugin.Button) (int, error) {
	if chatID == 0 {
		chatID = h.app.cfg.SupportChatID
	}
	msg, err := h.sendHTML(ctx, chatID, threadID, text, buttons)
	if topicGone(err) {
		return 0, plugin.ErrTopicGone
	}
	if err != nil {
		return 0, err
	}
	if chatID > 0 { // a private chat: staff see in the ticket what the user sees
		h.app.mirrorPrivate(ctx, chatID, msg, 0, mirrorLabel, buttonNames(buttons))
	}
	return msg.ID, nil
}

func (h *pluginHost) Channel(ctx context.Context, ref string) (int64, string, error) {
	chat, err := h.app.tg.GetChat(ctx, &bot.GetChatParams{ChatID: ref})
	if err != nil {
		h.Log().Info("get channel", "err", err)
		return 0, "", errors.New("I can't find that channel. Check the name, and that I'm an admin there")
	}
	if chat.Type != models.ChatTypeChannel {
		return 0, "", errors.New("that's not a channel")
	}
	m, err := h.app.tg.GetChatMember(ctx, &bot.GetChatMemberParams{ChatID: chat.ID, UserID: h.app.tg.ID()})
	if err != nil {
		h.Log().Info("channel rights", "err", err)
		return 0, "", errors.New("I can't read my rights in that channel. Make me an admin there")
	}
	if m.Administrator == nil || !m.Administrator.CanPostMessages {
		return 0, "", errors.New("I need to be an admin of that channel with the right to post messages")
	}
	return chat.ID, chat.Title, nil
}

func (h *pluginHost) Post(ctx context.Context, threadID int, text string, buttons ...plugin.Button) error {
	_, err := h.sendHTML(ctx, h.app.cfg.SupportChatID, threadID, text, buttons)
	if err != nil {
		h.Log().Warn("post failed", "thread", threadID, "err", err)
	}
	return err
}

func (h *pluginHost) SendPrivate(ctx context.Context, userID int64, text string, buttons ...plugin.Button) (int, error) {
	msg, err := h.sendHTML(ctx, userID, 0, text, buttons)
	if errors.Is(err, bot.ErrorForbidden) || errContains(err, "chat not found") {
		return 0, plugin.ErrCannotMessage
	}
	if err != nil {
		return 0, err
	}
	h.app.mirrorPrivate(ctx, userID, msg, 0, mirrorLabel, buttonNames(buttons))
	return msg.ID, nil
}

func (h *pluginHost) ReplyPrivate(ctx context.Context, m *models.Message, text string, buttons ...plugin.Button) (int, error) {
	msg, err := h.sendReply(ctx, m.Chat.ID, 0, m.ID, text, buttons)
	if errors.Is(err, bot.ErrorForbidden) || errContains(err, "chat not found") {
		return 0, plugin.ErrCannotMessage
	}
	if err != nil {
		return 0, err
	}
	h.app.mirrorPrivate(ctx, m.Chat.ID, msg, m.ID, mirrorLabel, buttonNames(buttons))
	return msg.ID, nil
}

func buttonNames(buttons []plugin.Button) []string {
	names := make([]string, len(buttons))
	for i, b := range buttons {
		names[i] = b.Text
	}
	return names
}

func (h *pluginHost) Edit(ctx context.Context, chatID int64, messageID int, text string, buttons ...plugin.Button) error {
	_, err := h.editHTML(ctx, chatID, messageID, text, buttons)
	return err
}

// editHTML replaces a message. It returns nil for the message if that already had this text.
func (h *pluginHost) editHTML(ctx context.Context, chatID int64, messageID int, text string, buttons []plugin.Button) (*models.Message, error) {
	if chatID == 0 {
		chatID = h.app.cfg.SupportChatID
	}
	p := &bot.EditMessageTextParams{
		ChatID: chatID, MessageID: messageID, Text: text, ParseMode: models.ParseModeHTML,
		LinkPreviewOptions: &models.LinkPreviewOptions{IsDisabled: bot.True()}, ReplyMarkup: h.markup(buttons),
	}
	msg, err := h.app.tg.EditMessageText(ctx, p)
	if oldServer(err) {
		p.Text = reTime.ReplaceAllString(text, "")
		msg, err = h.app.tg.EditMessageText(ctx, p)
	}
	if refusedEmojis(err, p.Text) {
		p.Text = reEmoji.ReplaceAllString(p.Text, "")
		msg, err = h.app.tg.EditMessageText(ctx, p)
	}
	if notModified(err) {
		return nil, nil
	}
	if err == nil && msg != nil && chatID > 0 { // a private chat: keep the ticket's copy in step
		h.app.mirrorEdit(ctx, chatID, msg, messageID, buttonNames(buttons))
	}
	return msg, err
}

func (h *pluginHost) RelayToTeam(ctx context.Context, m *models.Message) {
	if h.relayable(ctx, m) {
		h.app.userMessage(ctx, m, false)
	}
}

func (h *pluginHost) Relay(ctx context.Context, m *models.Message) {
	if h.relayable(ctx, m) {
		h.app.userMessage(ctx, m, true)
	}
}

func (h *pluginHost) Show(ctx context.Context, m *models.Message) {
	if h.relayable(ctx, m) {
		h.app.showInTicket(ctx, m)
	}
}

// relayable reports whether a private message can be copied to the ticket and isn't there yet.
func (h *pluginHost) relayable(ctx context.Context, m *models.Message) bool {
	if m.From == nil || !copyable(m) {
		return false
	}
	// A message that /process runs again is in the ticket already, also when it's only passed on later,
	// such as a picture that turns out not to be for the contest. Without an ID it came from another bot.
	if m.ID == 0 {
		return false
	}
	there, err := h.app.st.TopicMsgFor(ctx, m.From.ID, m.ID)
	return err != nil || there == 0
}

func (h *pluginHost) IsAdmin(ctx context.Context, userID int64) bool {
	return h.app.isAdminID(ctx, userID)
}

func (h *pluginHost) WerewolfGroup() int64 { return h.app.werewolfGroup() }
func (h *pluginHost) BotUsername() string  { return h.app.botUsername }

// pluginPrivate offers a private message to plugins. It returns the name of the one that handled it, or "".
func (a *App) pluginPrivate(ctx context.Context, m *models.Message) string {
	for _, p := range a.plugins {
		if ph, ok := p.(plugin.PrivateHandler); ok && ph.HandlePrivate(ctx, m) {
			return p.Name()
		}
	}
	return ""
}

// pluginGroup offers a staff message outside ticket topics to plugins; true means one of them handled it.
func (a *App) pluginGroup(ctx context.Context, m *models.Message) bool {
	for _, p := range a.plugins {
		if gh, ok := p.(plugin.GroupHandler); ok && gh.HandleGroup(ctx, m) {
			return true
		}
	}
	return false
}

// publicCommands is the plugins' commands for players: all of them, or the ones that work in groups.
func (a *App) publicCommands(inGroups bool) []plugin.PublicCommand {
	var out []plugin.PublicCommand
	for _, p := range a.plugins {
		if pc, ok := p.(plugin.PublicCommander); ok {
			for _, c := range pc.PublicCommands() {
				if !inGroups || c.InGroups != nil {
					out = append(out, c)
				}
			}
		}
	}
	return out
}

// publicCommand answers a plugin's player command in a group; it reports whether name was one.
func (a *App) publicCommand(ctx context.Context, m *models.Message, name, args string) bool {
	for _, c := range a.publicCommands(true) {
		if strings.EqualFold(c.Name, name) {
			c.InGroups(ctx, &plugin.Call{Msg: m, Args: args})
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
	private, players := chatID == q.From.ID, false
	if private {
		if ban, _ := a.st.GetBan(ctx, q.From.ID); ban != nil {
			return
		}
	} else if chatID != a.cfg.SupportChatID && !a.isCommandChat(chatID) {
		if players = a.inGameGroup(chatID, name); !players {
			return
		}
	}
	if private && name == captchaName {
		notice = a.captchaPressed(ctx, q.From.ID, msgID, data)
		return
	}
	if chatID == a.cfg.SupportChatID && name == chatsName {
		notice = a.chatsPressed(ctx, q.From.ID, msgID, data)
		return
	}
	for _, p := range a.plugins {
		ch, ok := p.(plugin.CallbackHandler)
		if !ok || p.Name() != name {
			continue
		}
		notice = ch.HandleCallback(ctx, &plugin.Callback{
			Data: data, UserID: q.From.ID, UserName: fullName(&q.From), ChatID: chatID, MessageID: msgID,
			Private: private, InSupportGroup: !private && !players, Elsewhere: a.isCommandChat(chatID),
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

func (h *pluginHost) UserByUsername(ctx context.Context, username string) (*plugin.Ticket, error) {
	return ticketView(h.app.st.TicketByUsername(ctx, username))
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
