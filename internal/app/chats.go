package app

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"slices"
	"strconv"
	"strings"

	"github.com/go-telegram/bot"
	"github.com/go-telegram/bot/models"

	"github.com/dllz/bww-admin-helper-bot/internal/plugin"
)

// Telegram has no list of the chats a bot is in, so the bot remembers the ones it sees. Staff pick from
// those instead of looking up IDs.

const (
	coreData   = "core"  // the core's own space in the plugins' key/value table
	chatPrefix = "chat:" // chat:<id>
	chatsName  = "chats" // prefix of the buttons' data
	maxOffered = 20      // buttons
)

type knownChat struct {
	ID       int64           `json:"id"`
	Title    string          `json:"title"`
	Username string          `json:"username,omitempty"`
	Type     models.ChatType `json:"type"`
}

func isGroup(t models.ChatType) bool {
	return t == models.ChatTypeGroup || t == models.ChatTypeSupergroup
}

func chatKey(id int64) string { return chatPrefix + strconv.FormatInt(id, 10) }

// seeChat remembers a group or channel the bot is in.
func (a *App) seeChat(ctx context.Context, c models.Chat) {
	if c.ID == a.cfg.SupportChatID || !isGroup(c.Type) && c.Type != models.ChatTypeChannel {
		return
	}
	k := knownChat{ID: c.ID, Title: c.Title, Username: c.Username, Type: c.Type}
	if old, ok := a.chats.Load(c.ID); ok && old == k {
		return
	}
	b, err := json.Marshal(k)
	if err == nil {
		err = a.st.PluginSet(ctx, coreData, chatKey(c.ID), string(b))
	}
	if err != nil {
		a.log.Error("remember chat", "err", err)
		return
	}
	a.chats.Store(c.ID, k)
}

// onMembership handles the bot being added to a chat, removed from one, or getting other rights.
func (a *App) onMembership(ctx context.Context, u *models.ChatMemberUpdated) {
	if t := u.NewChatMember.Type; t != models.ChatMemberTypeLeft && t != models.ChatMemberTypeBanned {
		a.seeChat(ctx, u.Chat)
		return
	}
	a.chats.Delete(u.Chat.ID)
	if err := a.st.PluginDelete(ctx, coreData, chatKey(u.Chat.ID)); err != nil {
		a.log.Error("forget chat", "err", err)
	}
}

// knownChats lists the chats the bot is in, by title.
func (a *App) knownChats(ctx context.Context, keep func(knownChat) bool) []knownChat {
	m, err := a.st.PluginList(ctx, coreData, chatPrefix)
	if err != nil {
		a.log.Error("known chats", "err", err)
	}
	var out []knownChat
	for _, raw := range m {
		var k knownChat
		if json.Unmarshal([]byte(raw), &k) == nil && keep(k) {
			out = append(out, k)
		}
	}
	slices.SortFunc(out, func(x, y knownChat) int {
		return cmp.Or(cmp.Compare(strings.ToLower(x.Title), strings.ToLower(y.Title)), cmp.Compare(x.ID, y.ID))
	})
	return out[:min(len(out), maxOffered)]
}

func (h *pluginHost) Channels(ctx context.Context) []plugin.Chat {
	var out []plugin.Chat
	for _, k := range h.app.knownChats(ctx, func(k knownChat) bool { return k.Type == models.ChatTypeChannel }) {
		out = append(out, plugin.Chat{ID: k.ID, Title: k.Title})
	}
	return out
}

func chatButton(text string, style plugin.Style, action string, id int64) []models.InlineKeyboardButton {
	r := []rune(text)
	if len(r) > 50 {
		text = string(r[:49]) + "…"
	}
	return []models.InlineKeyboardButton{{Text: text, Style: string(style), CallbackData: fmt.Sprintf("%s:%s:%d", chatsName, action, id)}}
}

const notListed = "\n\nNot listed? Add me to the chat, or write something there if I'm already in it, and try again."

// --- admin chats ---------------------------------------------------------------------

// adminChat is another staff group: commands work there and everyone in it is staff.
type adminChat struct {
	ID    int64  `json:"id"`
	Title string `json:"title"`
}

// AdminChats returns the IDs of the other staff groups.
func (a *App) AdminChats() []int64 {
	var ids []int64
	for _, c := range a.settings().adminChats {
		ids = append(ids, c.ID)
	}
	return ids
}

func (a *App) isCommandChat(id int64) bool {
	return slices.ContainsFunc(a.settings().adminChats, func(c adminChat) bool { return c.ID == id })
}

// changeAdminChats stores the list change returns.
func (a *App) changeAdminChats(ctx context.Context, change func([]adminChat) []adminChat) error {
	a.chatsMu.Lock()
	defer a.chatsMu.Unlock()
	list := change(slices.Clone(a.settings().adminChats))
	b, err := json.Marshal(list)
	if err == nil {
		err = a.saveSetting(ctx, keyAdminChats, string(b))
	}
	if err != nil {
		a.log.Error("save admin chats", "err", err)
	}
	a.members.Clear() // who counts as staff has changed
	return err
}

func without(list []adminChat, id int64) []adminChat {
	return slices.DeleteFunc(list, func(c adminChat) bool { return c.ID == id })
}

func (a *App) adminChatTitles() string {
	var out []string
	for _, c := range a.settings().adminChats {
		out = append(out, "<b>"+html.EscapeString(c.Title)+"</b>")
	}
	return strings.Join(out, ", ")
}

// adminChatMenu shows the admin chats, with buttons to add and remove them.
func (a *App) adminChatMenu(ctx context.Context) (string, models.ReplyMarkup) {
	text := "🛡 <b>Admin chats</b>\nMy commands work there too, and everyone in them counts as staff. Tickets and notifications stay here.\n\nNow: "
	if t := a.adminChatTitles(); t != "" {
		text += t
	} else {
		text += "<i>none</i>"
	}
	var rows [][]models.InlineKeyboardButton
	for _, c := range a.settings().adminChats {
		rows = append(rows, chatButton("✖️ Remove "+c.Title, plugin.Red, "del", c.ID))
	}
	add := a.knownChats(ctx, func(k knownChat) bool {
		return isGroup(k.Type) && k.Username == "" && k.ID != a.werewolfGroup() && !a.isCommandChat(k.ID)
	})
	if len(add) > 0 {
		text += "\n\nPick a group to add:"
	}
	for _, k := range add {
		rows = append(rows, chatButton("➕ "+k.Title, plugin.Blue, "add", k.ID))
	}
	text += notListed + " You can also send <code>/setadminchat</code> with the link of any message in it."
	if len(rows) == 0 {
		return text, nil
	}
	return text, &models.InlineKeyboardMarkup{InlineKeyboard: rows}
}

// checkAdminChat looks a group up and refuses ones players can be in. The error is for staff.
func (a *App) checkAdminChat(ctx context.Context, ref string) (*models.ChatFullInfo, error) {
	c, err := a.tg.GetChat(ctx, &bot.GetChatParams{ChatID: ref})
	switch {
	case err != nil:
		a.log.Info("get admin chat", "err", err)
		return nil, errors.New("I can't find that group. Add me to it first")
	case !isGroup(c.Type):
		return nil, errors.New("That's not a group")
	case c.ID == a.cfg.SupportChatID:
		return nil, errors.New("Commands already work in this group")
	case c.ID == a.werewolfGroup():
		return nil, errors.New("That's your Werewolf group. All its players would be staff")
	case c.Username != "":
		return nil, errors.New("That group is public, so anyone could join it and be staff. Only private groups can be admin chats")
	}
	return c, nil
}

// confirmAdminChat asks whether to trust a group.
func (a *App) confirmAdminChat(ctx context.Context, c *models.ChatFullInfo) (string, models.ReplyMarkup) {
	text := "🛡 Make <b>" + html.EscapeString(c.Title) + "</b> an admin chat?\n\nEveryone in it, now and later, can then use all staff commands, " +
		"such as banning players, approving specials and changing settings."
	if m, err := a.tg.GetChatMember(ctx, &bot.GetChatMemberParams{ChatID: c.ID, UserID: a.tg.ID()}); err != nil || m.Administrator == nil {
		text += "\n\n⚠️ I'm not an admin there yet. Make me one, or I can't read answers to my questions or check who presses a button."
	}
	return text, &models.InlineKeyboardMarkup{InlineKeyboard: [][]models.InlineKeyboardButton{
		chatButton("✅ Yes, everyone there is staff", plugin.Green, "yes", c.ID), chatButton("✖️ No", "", "menu", 0)}}
}

// setAdminChat handles /setadminchat [group].
func (a *App) setAdminChat(ctx context.Context, m *models.Message, args string) {
	if !a.isAdmin(ctx, m) {
		a.reply(ctx, m, "Only members of this group can change settings.", false)
		return
	}
	text, markup := "", models.ReplyMarkup(nil)
	if args == "" {
		text, markup = a.adminChatMenu(ctx)
	} else {
		ref, err := plugin.ChatRef(args)
		var c *models.ChatFullInfo
		if err == nil {
			c, err = a.checkAdminChat(ctx, ref)
		}
		if err != nil {
			a.reply(ctx, m, "⚠️ "+err.Error()+".", false)
			return
		}
		text, markup = a.confirmAdminChat(ctx, c)
	}
	a.replyWith(ctx, m, text, true, markup)
}

// chatsPressed handles the buttons for picking chats, in the support group. It returns a short notice.
func (a *App) chatsPressed(ctx context.Context, userID int64, msgID int, data string) string {
	if !a.isAdminID(ctx, userID) {
		return "Only members of this group can do that."
	}
	action, arg, _ := strings.Cut(data, ":")
	id, _ := strconv.ParseInt(arg, 10, 64)
	notice, text := "", ""
	var markup models.ReplyMarkup
	switch action {
	case "menu":
		text, markup = a.adminChatMenu(ctx)
	case "add", "yes":
		c, err := a.checkAdminChat(ctx, arg)
		if err != nil {
			return err.Error() + "."
		}
		if action == "add" {
			text, markup = a.confirmAdminChat(ctx, c)
			break
		}
		if a.changeAdminChats(ctx, func(l []adminChat) []adminChat { return append(without(l, c.ID), adminChat{c.ID, c.Title}) }) != nil {
			return "Could not save the setting."
		}
		a.SetStaffMenu(ctx, c.ID)
		notice = "Added"
		text, markup = a.adminChatMenu(ctx)
	case "del":
		if a.changeAdminChats(ctx, func(l []adminChat) []adminChat { return without(l, id) }) != nil {
			return "Could not save the setting."
		}
		if _, err := a.tg.DeleteMyCommands(ctx, &bot.DeleteMyCommandsParams{Scope: &models.BotCommandScopeChat{ChatID: id}}); err != nil {
			a.log.Info("remove command menu", "chat", id, "err", err)
		}
		notice = "Removed"
		text, markup = a.adminChatMenu(ctx)
	case "wolf":
		text = a.saveGroup(ctx, id)
	default:
		return ""
	}
	p := &bot.EditMessageTextParams{ChatID: a.cfg.SupportChatID, MessageID: msgID, Text: text, ParseMode: models.ParseModeHTML, ReplyMarkup: markup}
	if _, err := a.tg.EditMessageText(ctx, p); err != nil && !notModified(err) {
		a.log.Info("edit chat menu", "err", err)
	}
	return notice
}

// SetStaffMenu puts the staff commands in the "/" menu of another staff group.
func (a *App) SetStaffMenu(ctx context.Context, chatID int64) {
	p := &bot.SetMyCommandsParams{Commands: a.AdminChatBotCommands(), Scope: &models.BotCommandScopeChat{ChatID: chatID}}
	if _, err := a.tg.SetMyCommands(ctx, p); err != nil {
		a.log.Warn("set commands", "chat", chatID, "err", err)
	}
}

// chatMoved follows a group that got a new ID because it became a supergroup.
func (a *App) chatMoved(ctx context.Context, from, to int64) {
	if a.isCommandChat(from) {
		_ = a.changeAdminChats(ctx, func(l []adminChat) []adminChat {
			for i := range l {
				if l[i].ID == from {
					l[i].ID = to
				}
			}
			return l
		})
	}
	a.chats.Delete(from)
	_ = a.st.PluginDelete(ctx, coreData, chatKey(from))
}

// groupMenu offers the groups the bot is in as the Werewolf group.
func (a *App) groupMenu(ctx context.Context) (string, models.ReplyMarkup) {
	text := "🐺 <b>Which is your Werewolf group?</b> It's used for top players and stats."
	var rows [][]models.InlineKeyboardButton
	for _, k := range a.knownChats(ctx, func(k knownChat) bool { return isGroup(k.Type) && !a.isCommandChat(k.ID) }) {
		rows = append(rows, chatButton(k.Title, "", "wolf", k.ID))
	}
	text += notListed + " You can also send <code>/setgroup</code> with its @username, ID, or the link of any message in it."
	if len(rows) == 0 {
		return text, nil
	}
	return text, &models.InlineKeyboardMarkup{InlineKeyboard: rows}
}
