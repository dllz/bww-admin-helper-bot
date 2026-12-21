package app

import (
	"context"
	"html"
	"slices"
	"sort"
	"strings"
	"time"
	"unicode"

	"github.com/go-telegram/bot"
	"github.com/go-telegram/bot/models"
)

// commandInfo describes one staff command. The "/" menu, /help and the command search all use it.
type commandInfo struct {
	Name     string
	Args     string // e.g. "[reason]"
	Desc     string
	Keywords string // other words people may search for
	Section  string // heading in /help ("" = not listed there)
	// Confirm: picking it in the inline search posts what it does instead of running it at once,
	// because it needs arguments or isn't something to do by accident.
	Confirm bool
	// supportOnly: it only works in the support group. Ticket commands are too, without this.
	supportOnly bool
	help        string // plugins write their own /help line (HTML)
}

const (
	secTicket   = "In a ticket topic"
	secAnywhere = "Anywhere in this group"
	secStats    = "Black Werewolf stats"
	secSettings = "Settings"
	secPlugins  = "Plugins"
)

// coreList is every core command staff can use, in the order of the menu and /help.
var coreList = []commandInfo{
	{Name: "find", Args: "<words>", Desc: "Find a command by what it does, e.g. /find stop", Section: secAnywhere, Confirm: true,
		Keywords: "search lookup discover commands"},
	{Name: "help", Args: "[words]", Desc: "All staff commands, or the ones matching your words", Section: secAnywhere,
		Keywords: "commands list usage how menu"},
	{Name: "close", Desc: "Close this ticket (it reopens when the user writes)", Section: secTicket, Confirm: true,
		Keywords: "finish end resolve done archive stop"},
	{Name: "ban", Args: "[id] [reason]", Desc: "Ignore this user from now on; with an ID it works anywhere in the group", Section: secTicket, Confirm: true,
		Keywords: "block mute spam"},
	{Name: "unban", Args: "[id]", Desc: "Accept their messages again; with an ID it works anywhere in the group", Section: secTicket, Confirm: true,
		Keywords: "unblock unmute allow forgive"},
	{Name: "refresh", Desc: "Reload the player card", Section: secTicket, Keywords: "update stats pinned"},
	{Name: "info", Desc: "Who this ticket belongs to", Section: secTicket, Keywords: "user username id name whois"},
	{Name: "link", Args: "[user id]", Desc: "Link this topic to a user (for topics made by Livegram)", Section: secTicket, Confirm: true,
		Keywords: "connect attach assign old"},
	{Name: "delete", Desc: "Reply to a message: delete it here and for the user (also /d)", Section: secTicket, Confirm: true,
		Keywords: "remove undo unsend erase del"},
	{Name: "makeprivate", Desc: "Reply to your message: remove it for the user, keep it here as a note", Section: secTicket, Confirm: true,
		Keywords: "hide internal undo unsend take back"},
	{Name: "process", Desc: "Reply to an older message: check it again for a special, name, GIF or contest picture", Section: secAnywhere, Confirm: true,
		Keywords: "reprocess retry rerun again old missed form request book"},
	{Name: "banned", Desc: "List banned users", Section: secAnywhere, Keywords: "bans blocked"},
	{Name: "tickets", Desc: "Ticket counts", Section: secAnywhere, Keywords: "open total number many"},
	{Name: "ping", Desc: "Check the bot is running", Section: secAnywhere, Keywords: "alive online status uptime working"},
	{Name: "settings", Desc: "Show settings", Section: secSettings, Keywords: "config options"},
	{Name: "setadminchat", supportOnly: true, Args: "[group]", Desc: "Pick another staff group where commands work", Section: secSettings,
		Keywords: "add trust configure other team chat"},
	{Name: "setgroup", Args: "[group]", Desc: "Pick your Werewolf group (top players, stats)", Section: secSettings,
		Keywords: "assign change configure"},
	{Name: "setgreeting", Args: "<text>", Desc: "Set the /start message", Section: secSettings, Confirm: true,
		Keywords: "welcome hello change configure"},
	{Name: "setautoreply", Args: "<text> | off", Desc: "Set the reply sent when a new ticket opens", Section: secSettings, Confirm: true,
		Keywords: "automatic answer change configure"},
	{Name: "scan", supportOnly: true, Desc: "Look for old (Livegram) ticket topics again", Section: secSettings, Confirm: true,
		Keywords: "import migrate search"},
	{Name: "cleanupnotes", supportOnly: true, Desc: "Remove the notes an earlier scan left in old topics", Section: secSettings, Confirm: true,
		Keywords: "delete clean livegram"},
}

// statsList is the stats commands: staff and public, when the stats API is configured.
var statsList = []commandInfo{
	{Name: "stats", Args: "[id]", Desc: "Black Werewolf stats: yours, the ticket's user, or reply to someone", Section: secStats,
		Keywords: "player games wins rank"},
	{Name: "groupstats", Desc: "Games played and top players in the group", Section: secStats, Keywords: "total count"},
	{Name: "topplayers", Desc: "Most active players in the last 7 days", Section: secStats, Keywords: "ranking leaderboard best week"},
	{Name: "live", Desc: "The game running right now", Section: secStats, Keywords: "current playing alive now"},
}

// aliases are core commands that aren't listed.
var aliases = []string{"start", "del", "d"}

// coreCommands can't be taken by plugins.
var coreCommands = func() map[string]bool {
	out := map[string]bool{}
	for _, n := range aliases {
		out[n] = true
	}
	for _, list := range [][]commandInfo{coreList, statsList} {
		for _, c := range list {
			out[c.Name] = true
		}
	}
	return out
}()

// helpLine is "/name args: what it does" (HTML).
func (c commandInfo) helpLine() string {
	if c.help != "" {
		return c.help
	}
	s := "/" + c.Name
	if c.Args != "" {
		s += " " + c.Args
	}
	return html.EscapeString(s + ": " + c.Desc)
}

// commandList is every command this bot has right now.
func (a *App) commandList() []commandInfo {
	out := append([]commandInfo(nil), coreList...)
	for _, p := range a.plugins {
		for _, c := range p.Commands() {
			ci := commandInfo{Name: strings.ToLower(c.Name), Desc: c.Description, Keywords: c.Keywords,
				Confirm: c.Confirm, supportOnly: c.SupportOnly, help: c.Help}
			if c.Help != "" {
				ci.Section = secPlugins
			}
			out = append(out, ci)
		}
	}
	if a.stats != nil {
		out = append(out, statsList...)
	}
	return out
}

func botCommands(list []commandInfo) []models.BotCommand {
	out := make([]models.BotCommand, len(list))
	for i, c := range list {
		out[i] = models.BotCommand{Command: c.Name, Description: c.Desc}
	}
	return out
}

// StaffBotCommands is the "/" menu of the support group.
func (a *App) StaffBotCommands() []models.BotCommand { return botCommands(a.commandList()) }

// AdminChatBotCommands is the "/" menu of the other staff groups: what works outside the support group.
func (a *App) AdminChatBotCommands() []models.BotCommand {
	return botCommands(slices.DeleteFunc(a.commandList(), func(c commandInfo) bool {
		needsTicket := c.Section == secTicket && c.Name != "ban" && c.Name != "unban" // those take an ID
		return needsTicket || c.supportOnly
	}))
}

// PublicBotCommands is the "/" menu in players' groups, or in their private chat with the bot.
func (a *App) PublicBotCommands(private bool) []models.BotCommand {
	out := []models.BotCommand{} // not nil: an empty list clears an older menu
	for _, c := range a.publicCommands(!private) {
		out = append(out, models.BotCommand{Command: strings.ToLower(c.Name), Description: c.Description})
	}
	if a.stats != nil {
		out = append(out, botCommands(statsList)...)
	}
	return out
}

// SetInline tells the app whether inline mode is on in @BotFather, which the search button needs.
func (a *App) SetInline(on bool) { a.inline = on }

func (a *App) helpText() string {
	bySection := map[string][]string{}
	for _, c := range a.commandList() {
		bySection[c.Section] = append(bySection[c.Section], c.helpLine())
	}
	parts := []string{"<b>Staff commands</b>\n" + a.searchTip()}
	for _, s := range []string{secAnywhere, secTicket, secPlugins, secStats, secSettings} {
		if len(bySection[s]) > 0 {
			parts = append(parts, "<b>"+s+"</b>\n"+strings.Join(bySection[s], "\n"))
		}
	}
	return strings.Join(parts, "\n\n")
}

func (a *App) searchTip() string {
	tip := "🔍 Looking for something? /find and a word, like <code>/find stop</code>"
	if a.inline {
		tip += ", or type <code>@" + html.EscapeString(a.botUsername) + " stop</code>"
	}
	return tip + "."
}

// searchButton opens the inline search in the current chat (nil when inline mode is off:
// Telegram refuses the button then).
func (a *App) searchButton(query string) models.ReplyMarkup {
	if !a.inline {
		return nil
	}
	return &models.InlineKeyboardMarkup{InlineKeyboard: [][]models.InlineKeyboardButton{{
		{Text: "🔍 Search commands", SwitchInlineQueryCurrentChat: &query}}}}
}

const maxFound = 8

// findCommand answers /find and /help <words>.
func (a *App) findCommand(ctx context.Context, m *models.Message, query string) {
	if len(words(query)) == 0 {
		a.replyWith(ctx, m, a.searchTip(), true, a.searchButton(""))
		return
	}
	found := searchCommands(a.commandList(), query)
	if len(found) == 0 {
		a.replyWith(ctx, m, "No command found for “"+html.EscapeString(query)+"”. Try another word, or /help for all of them.",
			true, a.searchButton(""))
		return
	}
	if len(found) > maxFound {
		found = found[:maxFound]
	}
	lines := []string{"🔍 <b>" + html.EscapeString(query) + "</b>"}
	for _, c := range found {
		lines = append(lines, c.helpLine())
	}
	a.replyWith(ctx, m, strings.Join(lines, "\n\n"), true, a.searchButton(query))
}

// --- inline search -----------------------------------------------------------------

const staffCacheTime = 5 * time.Minute

// onInline answers "@bot words" with matching commands. Anyone on Telegram can send inline
// queries, so only members of the staff groups get results.
func (a *App) onInline(ctx context.Context, q *models.InlineQuery) {
	results := []models.InlineQueryResult{}
	if q.From != nil && a.isSupportMember(ctx, q.From.ID) {
		for _, c := range searchCommands(a.commandList(), q.Query) {
			results = append(results, a.inlineResult(c))
		}
	}
	if len(results) > 50 { // Telegram's limit
		results = results[:50]
	}
	if _, err := a.tg.AnswerInlineQuery(ctx, &bot.AnswerInlineQueryParams{
		InlineQueryID: q.ID, Results: results, IsPersonal: true, CacheTime: 10,
	}); err != nil {
		a.log.Info("answer inline query", "err", err)
	}
}

func (a *App) inlineResult(c commandInfo) models.InlineQueryResult {
	title, desc := "/"+c.Name, c.Desc
	if c.Args != "" {
		title += " " + c.Args
	}
	content := &models.InputTextMessageContent{MessageText: "/" + c.Name + "@" + a.botUsername}
	if c.Confirm {
		desc = "ℹ️ " + desc
		content = &models.InputTextMessageContent{MessageText: "ℹ️ " + c.helpLine(), ParseMode: models.ParseModeHTML}
	}
	return &models.InlineQueryResultArticle{ID: c.Name, Title: title, Description: desc, InputMessageContent: content}
}

// isSupportMember reports whether the user is in the support group or another staff group. A yes is remembered for a few
// minutes, since there's a query for nearly every key press.
func (a *App) isSupportMember(ctx context.Context, userID int64) bool {
	if until, ok := a.members.Load(userID); ok && a.now().Before(until.(time.Time)) {
		return true
	}
	in, err := a.inStaffGroup(ctx, userID)
	if err != nil {
		a.log.Info("support member check", "err", err)
	}
	if !in {
		return false
	}
	a.members.Store(userID, a.now().Add(staffCacheTime))
	return true
}

// fromSearch reports whether a message was posted by picking a result of this bot's inline search.
func (a *App) fromSearch(m *models.Message) bool {
	return m.ViaBot != nil && strings.EqualFold(m.ViaBot.Username, a.botUsername)
}

// --- matching ------------------------------------------------------------------------

// fillers say nothing about which command someone wants.
var fillers = map[string]bool{"a": true, "an": true, "the": true, "to": true, "i": true, "how": true, "do": true,
	"can": true, "for": true, "of": true, "in": true, "my": true, "is": true, "command": true}

// words splits text into lower-case words, without fillers.
func words(s string) []string {
	var out []string
	for _, w := range strings.FieldsFunc(strings.ToLower(s), func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) }) {
		if !fillers[w] {
			out = append(out, w)
		}
	}
	return out
}

// searchCommands returns the commands matching the query, best first, or all of them for an empty
// query. Commands matching every word win; if none do, those matching any word are returned.
func searchCommands(list []commandInfo, query string) []commandInfo {
	type hit struct {
		c             commandInfo
		score, misses int
	}
	q := words(query)
	var hits []hit
	best := len(q)
	for _, c := range list {
		if c.Section == "" {
			continue // an alias of another command
		}
		h := hit{c: c}
		for _, w := range q {
			s := matchWord(c, w)
			if s == 0 {
				h.misses++
			}
			h.score += s
		}
		if len(q) > 0 && h.score == 0 {
			continue
		}
		best = min(best, h.misses)
		hits = append(hits, h)
	}
	var out []commandInfo
	sort.SliceStable(hits, func(i, j int) bool { return hits[i].score > hits[j].score })
	for _, h := range hits {
		if h.misses == best || best > 0 {
			out = append(out, h.c)
		}
	}
	return out
}

// matchWord scores how well one search word fits a command; 0 is no match.
func matchWord(c commandInfo, w string) int {
	switch {
	case c.Name == w:
		return 10
	case strings.HasPrefix(c.Name, w):
		return 8
	case len(w) >= 3 && strings.Contains(c.Name, w):
		return 7
	}
	score := 0
	for _, f := range []struct {
		text         string
		points, typo int
	}{{c.Name + " " + c.Keywords, 6, 2}, {c.Desc, 4, 1}} {
		for _, k := range words(f.text) {
			switch {
			case strings.HasPrefix(k, w), len(k) >= 4 && strings.HasPrefix(w, k): // "stopping" finds "stop"
				score = max(score, f.points)
			case len(w) >= 4 && oneTypo(w, k):
				score = max(score, f.typo)
			}
		}
	}
	return score
}

// oneTypo reports whether a and b differ by one wrong, missing, extra or swapped letter.
func oneTypo(a, b string) bool {
	x, y := []rune(a), []rune(b)
	if len(x) > len(y) {
		x, y = y, x
	}
	if len(y)-len(x) > 1 {
		return false
	}
	i := 0
	for i < len(x) && x[i] == y[i] {
		i++
	}
	if len(x) < len(y) {
		return string(x[i:]) == string(y[i+1:])
	}
	if i == len(x) || string(x[i+1:]) == string(y[i+1:]) {
		return true
	}
	return i+1 < len(x) && x[i] == y[i+1] && x[i+1] == y[i] && string(x[i+2:]) == string(y[i+2:])
}
