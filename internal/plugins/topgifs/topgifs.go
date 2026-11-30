// Package topgifs is a plugin that lets each week's top players choose a personal GIF.
//
// Every week (Monday 00:00 UTC by default) the bot takes the top 3 of the Werewolf group's
// top players. It DMs each of them, if they have started the bot, explaining how to send a GIF
// choice: "<Purpose> <GifHash>". The hash comes from @blackwerewolfgifs and the purposes from the
// Werewolf bot itself (so no list here goes out of date). The admins then get a ready command:
//
//	/addgif <Purpose> <GifHash> <UserID>
package topgifs

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/go-telegram/bot/models"

	"github.com/dllz/bww-admin-helper-bot/internal/bww"
	"github.com/dllz/bww-admin-helper-bot/internal/plugin"
)

const (
	name         = "topgifs"
	keyRound     = "round"    // start time (RFC3339) of the last round that ran
	keySchedule  = "schedule" // "<weekday> <hour>" in UTC
	keyThread    = "thread"   // topic for admin requests (0 = General)
	invitePrefix = "invite:"
	topN         = 3
	gifGroup     = "@blackwerewolfgifs"
	defaultDay   = time.Monday
	defaultHour  = 0
)

var (
	reHash    = regexp.MustCompile(`^[A-Za-z0-9_-]{20,200}$`)
	rePurpose = regexp.MustCompile(`^[A-Za-z]{3,40}$`) // e.g. StartGame; the Werewolf bot checks the exact name
)

// formatHelp explains what to send. Purposes come from the Werewolf bot, so nothing here goes stale.
const formatHelp = "Send me the purpose and the GIF hash in one message, like this:\n" +
	"<code>StartGame CgADBAADXgADUTNMUuHiHcI7QL00Ag</code>\n\n" +
	"• <b>Hash:</b> join " + gifGroup + " and follow the pinned instructions to get your GIF's hash.\n" +
	"• <b>Purpose:</b> the Werewolf bot lists every purpose in its /addgif help (also in " + gifGroup + ")."

// Invite is one top player's invitation for a round, stored as JSON.
type Invite struct {
	Round     string    `json:"round"`
	UserID    int64     `json:"user_id"`
	Name      string    `json:"name"`
	Rank      int       `json:"rank"`
	Games     int       `json:"games"`
	Reachable bool      `json:"reachable"`
	Purpose   string    `json:"purpose,omitempty"`
	Hash      string    `json:"hash,omitempty"`
	Submitted time.Time `json:"submitted,omitempty"`
	Ignore    bool      `json:"ignore,omitempty"` // the player said their GIFs aren't picks this week
	Done      bool      `json:"done,omitempty"`
	DoneBy    string    `json:"done_by,omitempty"`
}

// Plugin implements plugin.Plugin, plugin.PrivateHandler and plugin.CallbackHandler.
type Plugin struct {
	h    plugin.Host
	tick time.Duration
}

// New creates the plugin.
func New() plugin.Plugin { return &Plugin{tick: 5 * time.Minute} }

func (p *Plugin) Name() string       { return name }
func (p *Plugin) Init(h plugin.Host) { p.h = h }

func (p *Plugin) Commands() []plugin.Command {
	return []plugin.Command{
		{Name: "topgifs", Description: "This week's top players and their GIF choices", Handle: p.cmdStatus,
			Help: "/topgifs: this week's top players and their GIF choices"},
		{Name: "topgifsnow", Description: "Invite the top 3 now, or one player (in their ticket / by ID)", AdminOnly: true, Handle: p.cmdNow,
			Help: "/topgifsnow [user id]: in a player's ticket or with an ID, invite just that top player; in General, the whole top 3 (admins)"},
		{Name: "settopgifs", Description: "When top players are picked: /settopgifs <day> <hour UTC>", AdminOnly: true, Handle: p.cmdSchedule,
			Help: "/settopgifs &lt;day&gt; &lt;hour UTC&gt;: when each week's top players are picked (admins)"},
		{Name: "settopgifhere", Description: "Post GIF requests in this topic", AdminOnly: true, Handle: p.cmdHere,
			Help: "/settopgifhere: post GIF requests in this topic (admins)"},
	}
}

// Run starts a round whenever the schedule says one is due.
func (p *Plugin) Run(ctx context.Context) error {
	t := time.NewTicker(p.tick)
	defer t.Stop()
	for {
		p.RunDue(ctx)
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-t.C:
		}
	}
}

// --- schedule ----------------------------------------------------------------

func (p *Plugin) schedule(ctx context.Context) (time.Weekday, int) {
	v, ok, _ := p.h.Data().Get(ctx, keySchedule)
	if ok {
		var d, h int
		if _, err := fmt.Sscanf(v, "%d %d", &d, &h); err == nil && d >= 0 && d <= 6 && h >= 0 && h <= 23 {
			return time.Weekday(d), h
		}
	}
	return defaultDay, defaultHour
}

// roundStart is the most recent scheduled time at or before now.
func roundStart(now time.Time, day time.Weekday, hour int) time.Time {
	now = now.UTC()
	t := time.Date(now.Year(), now.Month(), now.Day(), hour, 0, 0, 0, time.UTC)
	for t.Weekday() != day || t.After(now) {
		t = t.AddDate(0, 0, -1)
	}
	return t
}

// RunDue starts a new round if one is due. The first time the plugin runs it only records
// the current round, so installing it mid-week doesn't invite anyone straight away.
func (p *Plugin) RunDue(ctx context.Context) {
	day, hour := p.schedule(ctx)
	start := roundStart(p.h.Now(), day, hour).Format(time.RFC3339)
	last, ok, err := p.h.Data().Get(ctx, keyRound)
	if err != nil {
		p.h.Log().Error("read round", "err", err)
		return
	}
	if !ok {
		_ = p.h.Data().Set(ctx, keyRound, start)
		return
	}
	if last == start {
		return
	}
	if err := p.startRound(ctx, start); err != nil {
		p.h.Log().Warn("top gifs round postponed", "err", err)
	}
}

func (p *Plugin) thread(ctx context.Context) int {
	v, _, _ := p.h.Data().Get(ctx, keyThread)
	n, _ := strconv.Atoi(v)
	return n
}

// startRound picks the top players and invites them. It returns an error (and records nothing)
// if the group or the stats API isn't available, so the round is retried later.
func (p *Plugin) startRound(ctx context.Context, round string) error {
	stats, gid := p.h.Stats(), p.h.WerewolfGroup()
	if stats == nil || gid == 0 {
		return errors.New("needs the stats API and /setgroup")
	}
	g, err := stats.Group(ctx, gid)
	if err != nil {
		return err
	}
	if g == nil {
		return errors.New("the stats API doesn't know the Werewolf group")
	}
	old, err := p.h.Data().List(ctx, invitePrefix) // forget last round's invitations
	if err != nil {
		return err
	}
	for k := range old {
		_ = p.h.Data().Delete(ctx, k)
	}

	top := g.SortedTop()
	if len(top) > topN {
		top = top[:topN]
	}
	lines := []string{"🏆 <b>Top players this week</b> in " + html.EscapeString(g.Name) + ": they may choose a GIF."}
	for i, tp := range top {
		inv, err := p.inviteOne(ctx, round, i+1, tp, g.Name)
		if err != nil {
			return err
		}
		lines = append(lines, inviteLine(inv))
	}
	if len(top) == 0 {
		lines = append(lines, "No top players this week.")
	}
	if err := p.h.Data().Set(ctx, keyRound, round); err != nil {
		return err
	}
	_ = p.h.Post(ctx, p.thread(ctx), strings.Join(lines, "\n"))
	return nil
}

// inviteOne DMs one top player and saves their invitation.
func (p *Plugin) inviteOne(ctx context.Context, round string, rank int, tp bww.TopPlayer, group string) (*Invite, error) {
	inv := &Invite{Round: round, UserID: tp.Player.TelegramID, Name: tp.Player.Name, Rank: rank, Games: tp.Games}
	err := p.h.SendPrivate(ctx, inv.UserID, inviteText(inv, group))
	inv.Reachable = err == nil
	if err != nil && !errors.Is(err, plugin.ErrCannotMessage) {
		p.h.Log().Warn("invite top player", "user", inv.UserID, "err", err)
	}
	return inv, p.save(ctx, inv)
}

func inviteLine(inv *Invite) string {
	state := "invited ✅"
	if !inv.Reachable {
		state = "hasn't started the bot ❌ (ask them to message the bot, then use /topgifsnow in their ticket)"
	}
	return fmt.Sprintf("#%d %s (%d games): %s", inv.Rank, mention(inv.UserID, inv.Name), inv.Games, state)
}

func inviteText(inv *Invite, group string) string {
	return fmt.Sprintf("🏆 Congratulations! You're <b>#%d</b> of this week's top players in %s with %d games.\n\n"+
		"You can choose a personal GIF that the Werewolf bot shows for you.\n\n%s\n\n"+
		"/gif shows this again.",
		inv.Rank, html.EscapeString(group), inv.Games, formatHelp)
}

func mention(userID int64, n string) string {
	if n == "" {
		n = strconv.FormatInt(userID, 10)
	}
	return fmt.Sprintf(`<a href="tg://user?id=%d">%s</a>`, userID, html.EscapeString(n))
}

func key(userID int64) string { return invitePrefix + strconv.FormatInt(userID, 10) }

func (p *Plugin) save(ctx context.Context, inv *Invite) error {
	b, err := json.Marshal(inv)
	if err != nil {
		return err
	}
	return p.h.Data().Set(ctx, key(inv.UserID), string(b))
}

func (p *Plugin) invite(ctx context.Context, userID int64) *Invite {
	v, ok, err := p.h.Data().Get(ctx, key(userID))
	if err != nil || !ok {
		return nil
	}
	var inv Invite
	if json.Unmarshal([]byte(v), &inv) != nil {
		return nil
	}
	return &inv
}

// --- private messages -----------------------------------------------------------

// HandlePrivate takes GIF choices from invited players. Anything else goes to their ticket as usual.
func (p *Plugin) HandlePrivate(ctx context.Context, m *models.Message) bool {
	if m.From == nil {
		return false
	}
	inv := p.invite(ctx, m.From.ID)
	if inv == nil || inv.Hash != "" {
		return false // not a top player, or they've already claimed their GIF: an ordinary message
	}
	fields := strings.Fields(m.Text)
	switch {
	case isGIF(m) && !inv.Ignore:
		// Staff see the GIF in the ticket as usual. The Werewolf bot needs the hash, so the bot
		// answers the GIF with the format, and the player can say it wasn't meant as their pick.
		p.h.Relay(ctx, m)
		_ = p.h.ReplyPrivate(ctx, m, fmt.Sprintf("🏆 I assume this is for your top-player GIF, since you're #%d this week! "+
			"The Werewolf bot needs the GIF's <b>hash</b> rather than the GIF itself.\n\n%s", inv.Rank, formatHelp),
			plugin.Button{Text: "🙈 Not for my top-player GIF, ignore", Data: "ignore"})
		return true
	case len(fields) == 1 && (strings.EqualFold(fields[0], "/gif") || strings.HasPrefix(strings.ToLower(fields[0]), "/gif@")):
		_ = p.h.SendPrivate(ctx, inv.UserID, formatHelp)
		return true
	case len(fields) == 2 && rePurpose.MatchString(fields[0]) && reHash.MatchString(fields[1]):
		return p.accept(ctx, inv, m, fields[0], fields[1])
	case len(fields) == 1 && reHash.MatchString(fields[0]) && strings.HasPrefix(fields[0], "CgA"):
		_ = p.h.SendPrivate(ctx, inv.UserID, "Got the hash. Now send it again with the purpose in front, like:\n<code>StartGame "+
			html.EscapeString(fields[0])+"</code>\nThe Werewolf bot lists every purpose in its /addgif help.")
		return true
	}
	return false
}

func isGIF(m *models.Message) bool {
	return m.Animation != nil || m.Document != nil && strings.HasPrefix(m.Document.MimeType, "video/")
}

// accept takes a "<Purpose> <hash>" choice.
func (p *Plugin) accept(ctx context.Context, inv *Invite, m *models.Message, purpose, hash string) bool {
	p.h.Relay(ctx, m) // show their message in the ticket, as with a GIF
	inv.Purpose, inv.Hash = purpose, hash
	if !p.submit(ctx, inv) {
		return true
	}
	_ = p.h.SendPrivate(ctx, inv.UserID, fmt.Sprintf("✅ Thanks! Your GIF for <b>%s</b> was sent to the admins. "+
		"I'll let you know when it's added.", html.EscapeString(purpose)))
	return true
}

// submit saves a new choice and posts it for the admins with a "Mark done" button.
func (p *Plugin) submit(ctx context.Context, inv *Invite) bool {
	inv.Submitted, inv.Done, inv.DoneBy = p.h.Now(), false, ""
	if err := p.save(ctx, inv); err != nil {
		p.h.Log().Error("save gif choice", "err", err)
		_ = p.h.SendPrivate(ctx, inv.UserID, "⚠️ Something went wrong, please try again.")
		return false
	}
	// The command goes in the player's ticket; General (or /settopgifhere) only if there's no ticket.
	thread := p.thread(ctx)
	if t, err := p.h.TicketByUser(ctx, inv.UserID); err == nil && t != nil && t.ThreadID != 0 {
		thread = t.ThreadID
	}
	_ = p.h.Post(ctx, thread, requestText(inv), doneButton(inv))
	return true
}

func doneButton(inv *Invite) plugin.Button {
	return plugin.Button{Text: "✅ Mark done", Data: fmt.Sprintf("done:%d", inv.UserID)}
}

// requestText is the ready /addgif command for one choice.
func requestText(inv *Invite) string {
	s := fmt.Sprintf("🏆 Top #%d %s (<code>%d</code>) chose a GIF for <b>%s</b>:\n<code>/addgif %s %s %d</code>",
		inv.Rank, mention(inv.UserID, inv.Name), inv.UserID, html.EscapeString(inv.Purpose),
		html.EscapeString(inv.Purpose), html.EscapeString(inv.Hash), inv.UserID)
	if inv.Done {
		s += "\n\n✅ Done by " + html.EscapeString(inv.DoneBy)
	}
	return s
}

// HandleCallback handles the player's "ignore" and the admins' "Mark done".
func (p *Plugin) HandleCallback(ctx context.Context, c *plugin.Callback) string {
	action, arg, _ := strings.Cut(c.Data, ":")
	switch {
	case action == "ignore" && c.Private:
		return p.ignore(ctx, c)
	case action == "done" && c.InSupportGroup:
		return p.markDone(ctx, c, arg)
	}
	return ""
}

func (p *Plugin) ignore(ctx context.Context, c *plugin.Callback) string {
	if inv := p.invite(ctx, c.UserID); inv != nil && !inv.Ignore {
		inv.Ignore = true
		if err := p.save(ctx, inv); err != nil {
			p.h.Log().Error("save ignore", "err", err)
			return "⚠️ Could not save, please try again."
		}
	}
	_ = p.h.Edit(ctx, c.ChatID, c.MessageID, "👍 Got it, I'll leave your GIFs alone this week. "+
		"If you do want to choose one, send the purpose and hash, like <code>StartGame CgAD…</code>.")
	return "OK"
}

func (p *Plugin) markDone(ctx context.Context, c *plugin.Callback, arg string) string {
	if !p.h.IsAdmin(ctx, c.UserID) {
		return "Only admins can mark this done."
	}
	userID, err := strconv.ParseInt(arg, 10, 64)
	if err != nil {
		return ""
	}
	inv := p.invite(ctx, userID)
	if inv == nil {
		_ = p.h.Edit(ctx, c.ChatID, c.MessageID, "This GIF request is from an earlier week.")
		return "That request is from an earlier week."
	}
	if inv.Done {
		return "Already done by " + inv.DoneBy
	}
	inv.Done, inv.DoneBy = true, c.UserName
	if err := p.save(ctx, inv); err != nil {
		p.h.Log().Error("save done", "err", err)
		return "⚠️ Could not save, please try again."
	}
	_ = p.h.Edit(ctx, c.ChatID, c.MessageID, requestText(inv))
	_ = p.h.SendPrivate(ctx, inv.UserID, "✅ The admins have added your GIF. Enjoy! 🎉")
	return "Marked as done"
}

// --- staff commands ----------------------------------------------------------------

func (p *Plugin) cmdStatus(ctx context.Context, c *plugin.Call) {
	raw, err := p.h.Data().List(ctx, invitePrefix)
	if err != nil {
		p.h.Reply(ctx, c.Msg, "⚠️ Could not read the invitations.")
		return
	}
	day, hour := p.schedule(ctx)
	next := roundStart(p.h.Now(), day, hour).AddDate(0, 0, 7)
	if len(raw) == 0 {
		p.h.Reply(ctx, c.Msg, fmt.Sprintf("No top players invited yet. Next pick: %s. /topgifsnow invites the current top 3.",
			next.Format("Mon 2 Jan 15:04 UTC")))
		return
	}
	var invs []Invite
	for _, v := range raw {
		var inv Invite
		if json.Unmarshal([]byte(v), &inv) == nil {
			invs = append(invs, inv)
		}
	}
	sort.Slice(invs, func(i, j int) bool { return invs[i].Rank < invs[j].Rank })
	lines := []string{"🏆 <b>Top player GIFs</b>"}
	for _, inv := range invs {
		state := "waiting for their choice"
		switch {
		case inv.Done:
			state = "✅ GIF added by " + html.EscapeString(inv.DoneBy)
		case inv.Hash != "":
			state = fmt.Sprintf("chose <b>%s</b>: <code>/addgif %s %s %d</code>", html.EscapeString(inv.Purpose),
				html.EscapeString(inv.Purpose), html.EscapeString(inv.Hash), inv.UserID)
		case !inv.Reachable:
			state = "hasn't started the bot"
		}
		lines = append(lines, fmt.Sprintf("#%d %s: %s", inv.Rank, mention(inv.UserID, inv.Name), state))
	}
	lines = append(lines, "Next pick: "+next.Format("Mon 2 Jan 15:04 UTC"))
	p.h.Reply(ctx, c.Msg, strings.Join(lines, "\n"))
}

// cmdNow invites one player (in their ticket, or /topgifsnow <user id>) or, in General, runs the whole round.
func (p *Plugin) cmdNow(ctx context.Context, c *plugin.Call) {
	day, hour := p.schedule(ctx)
	round := roundStart(p.h.Now(), day, hour).Format(time.RFC3339)
	var userID int64
	if f := strings.Fields(c.Args); len(f) > 0 {
		id, err := strconv.ParseInt(f[0], 10, 64)
		if err != nil {
			p.h.Reply(ctx, c.Msg, "Usage: /topgifsnow in a player's ticket, /topgifsnow &lt;user id&gt;, or /topgifsnow in General for the whole top 3.")
			return
		}
		userID = id
	} else if c.Ticket != nil {
		userID = c.Ticket.UserID
	}
	if userID != 0 {
		p.h.Reply(ctx, c.Msg, p.inviteUser(ctx, round, userID))
		return
	}
	if err := p.startRound(ctx, round); err != nil {
		p.h.Reply(ctx, c.Msg, "⚠️ Could not pick the top players: "+html.EscapeString(err.Error()))
	}
}

// inviteUser (re)invites one player if they're in the current top players and haven't claimed their GIF.
func (p *Plugin) inviteUser(ctx context.Context, round string, userID int64) string {
	stats, gid := p.h.Stats(), p.h.WerewolfGroup()
	if stats == nil || gid == 0 {
		return "⚠️ Needs the stats API and /setgroup."
	}
	g, err := stats.Group(ctx, gid)
	if err != nil || g == nil {
		return "⚠️ Could not read the group's top players, try again later."
	}
	top := g.SortedTop()
	for i, tp := range top {
		if i >= topN {
			break
		}
		if tp.Player.TelegramID != userID {
			continue
		}
		if old := p.invite(ctx, userID); old != nil && old.Hash != "" {
			return fmt.Sprintf("%s already chose their GIF this week (%s).", mention(userID, old.Name), html.EscapeString(old.Purpose))
		}
		inv, err := p.inviteOne(ctx, round, i+1, tp, g.Name)
		if err != nil {
			p.h.Log().Error("save invite", "err", err)
			return "⚠️ Could not save the invitation."
		}
		return inviteLine(inv)
	}
	return fmt.Sprintf("<code>%d</code> isn't in this week's top %d.", userID, topN)
}

var weekdays = map[string]time.Weekday{
	"sunday": time.Sunday, "monday": time.Monday, "tuesday": time.Tuesday, "wednesday": time.Wednesday,
	"thursday": time.Thursday, "friday": time.Friday, "saturday": time.Saturday,
}

func (p *Plugin) cmdSchedule(ctx context.Context, c *plugin.Call) {
	f := strings.Fields(strings.ToLower(c.Args))
	day, hour := p.schedule(ctx)
	usage := fmt.Sprintf("Usage: /settopgifs &lt;day&gt; &lt;hour UTC&gt;, e.g. /settopgifs monday 0. Now: %s %02d:00 UTC.", day, hour)
	if len(f) != 2 {
		p.h.Reply(ctx, c.Msg, usage)
		return
	}
	d, ok := weekdays[f[0]]
	h, err := strconv.Atoi(f[1])
	if !ok || err != nil || h < 0 || h > 23 {
		p.h.Reply(ctx, c.Msg, usage)
		return
	}
	if err := p.h.Data().Set(ctx, keySchedule, fmt.Sprintf("%d %d", d, h)); err != nil {
		p.h.Reply(ctx, c.Msg, "⚠️ Could not save the setting.")
		return
	}
	// Don't fire a round just because the schedule moved.
	_ = p.h.Data().Set(ctx, keyRound, roundStart(p.h.Now(), d, h).Format(time.RFC3339))
	p.h.Reply(ctx, c.Msg, fmt.Sprintf("✅ Top players are now picked every %s at %02d:00 UTC.", d, h))
}

func (p *Plugin) cmdHere(ctx context.Context, c *plugin.Call) {
	thread := 0
	if c.Msg.IsTopicMessage {
		thread = c.Msg.MessageThreadID
	}
	if err := p.h.Data().Set(ctx, keyThread, strconv.Itoa(thread)); err != nil {
		p.h.Reply(ctx, c.Msg, "⚠️ Could not save the setting.")
		return
	}
	where := "this topic"
	if thread == 0 {
		where = "General"
	}
	p.h.Reply(ctx, c.Msg, "✅ GIF requests will be posted in "+where+".")
}
