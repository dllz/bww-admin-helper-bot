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
}

// Plugin implements plugin.Plugin and plugin.PrivateHandler.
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
		{Name: "topgifsnow", Description: "Invite the current top 3 now", AdminOnly: true, Handle: p.cmdNow,
			Help: "/topgifsnow: invite the current top 3 now (admins)"},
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
		inv := &Invite{Round: round, UserID: tp.Player.TelegramID, Name: tp.Player.Name, Rank: i + 1, Games: tp.Games}
		err := p.h.SendPrivate(ctx, inv.UserID, inviteText(inv, g.Name))
		inv.Reachable = err == nil
		if err != nil && !errors.Is(err, plugin.ErrCannotMessage) {
			p.h.Log().Warn("invite top player", "user", inv.UserID, "err", err)
		}
		if err := p.save(ctx, inv); err != nil {
			return err
		}
		state := "invited ✅"
		if !inv.Reachable {
			state = "hasn't started the bot ❌ (ask them to message the bot, then use /topgifsnow)"
		}
		lines = append(lines, fmt.Sprintf("#%d %s (%d games): %s", inv.Rank, mention(inv.UserID, inv.Name), inv.Games, state))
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

func inviteText(inv *Invite, group string) string {
	return fmt.Sprintf("🏆 Congratulations! You're <b>#%d</b> of this week's top players in %s with %d games.\n\n"+
		"You can choose a personal GIF that the Werewolf bot shows for you.\n\n%s\n\n"+
		"You can send a new choice until next week's top players are picked. /gif shows this again.",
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
	if inv == nil {
		return false
	}
	fields := strings.Fields(m.Text)
	switch {
	case m.Animation != nil || m.Document != nil && strings.HasPrefix(m.Document.MimeType, "video/"):
		// They sent the GIF itself: the Werewolf bot needs its hash, so explain the format first.
		_ = p.h.SendPrivate(ctx, inv.UserID, "Nice GIF! 🎉 I need its <b>hash</b> rather than the GIF itself.\n\n"+formatHelp)
		return true
	case len(fields) == 1 && (strings.EqualFold(fields[0], "/gif") || strings.HasPrefix(strings.ToLower(fields[0]), "/gif@")):
		_ = p.h.SendPrivate(ctx, inv.UserID, formatHelp)
		return true
	case len(fields) == 2 && rePurpose.MatchString(fields[0]) && reHash.MatchString(fields[1]):
		return p.accept(ctx, inv, fields[0], fields[1])
	case len(fields) == 1 && reHash.MatchString(fields[0]) && strings.HasPrefix(fields[0], "CgA"):
		_ = p.h.SendPrivate(ctx, inv.UserID, "Got the hash. Now send it again with the purpose in front, like:\n<code>StartGame "+
			html.EscapeString(fields[0])+"</code>\nThe Werewolf bot lists every purpose in its /addgif help.")
		return true
	}
	return false
}

func (p *Plugin) accept(ctx context.Context, inv *Invite, purpose, hash string) bool {
	changed := inv.Hash != ""
	inv.Purpose, inv.Hash, inv.Submitted = purpose, hash, p.h.Now()
	if err := p.save(ctx, inv); err != nil {
		p.h.Log().Error("save gif choice", "err", err)
		_ = p.h.SendPrivate(ctx, inv.UserID, "⚠️ Something went wrong, please try again.")
		return true
	}
	_ = p.h.SendPrivate(ctx, inv.UserID, fmt.Sprintf("✅ Thanks! Your GIF for <b>%s</b> was sent to the admins. "+
		"You can send a different one until next week.", html.EscapeString(purpose)))
	verb := "chose"
	if changed {
		verb = "changed their choice to"
	}
	text := fmt.Sprintf("🏆 Top #%d %s (<code>%d</code>) %s a GIF for <b>%s</b>. Paste this in the group:\n<code>/addgif %s %s %d</code>",
		inv.Rank, mention(inv.UserID, inv.Name), inv.UserID, verb, html.EscapeString(purpose),
		html.EscapeString(purpose), html.EscapeString(hash), inv.UserID)
	_ = p.h.Post(ctx, p.thread(ctx), text)
	return true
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

func (p *Plugin) cmdNow(ctx context.Context, c *plugin.Call) {
	day, hour := p.schedule(ctx)
	round := roundStart(p.h.Now(), day, hour).Format(time.RFC3339)
	if err := p.startRound(ctx, round); err != nil {
		p.h.Reply(ctx, c.Msg, "⚠️ Could not pick the top players: "+html.EscapeString(err.Error()))
	}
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
