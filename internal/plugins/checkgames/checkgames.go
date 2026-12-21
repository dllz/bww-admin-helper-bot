// Package checkgames is a plugin that checks whether a player keeps up a weekly number of games.
//
// Example: someone is unbanned on condition they play 45 games a week. Staff run
// /checkgames in the user's ticket topic (or /checkgames <user id> in General). The bot
// records the player's total games now, and every 7 days reports how many games they played
// that week against the target, for the requested number of weeks.
//
// Those reports use the Black Werewolf API's per-player total, so games in every group count.
// /lastgames instead counts the last days' games in the group set with /setgroup.
package checkgames

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/dllz/bww-admin-helper-bot/internal/plugin"
)

const (
	name            = "checkgames"
	keyDefaultGames = "default_games"
	checkPrefix     = "check:"
	fallbackGames   = 45
	week            = 7 * 24 * time.Hour
	defaultDays     = 7
	maxDays         = 90
	minUserID       = 100000 // a smaller first number is a game count, not a user ID
)

// Check is one running games check, stored as JSON.
type Check struct {
	UserID    int64     `json:"user_id"`
	Name      string    `json:"name"`
	Target    int       `json:"target"`
	Weeks     int       `json:"weeks"`
	Started   time.Time `json:"started"`
	NextDue   time.Time `json:"next_due"`
	LastTotal int       `json:"last_total"`
	Results   []int     `json:"results"`   // games played in each finished week
	ThreadID  int       `json:"thread_id"` // where it was started, used if the user has no ticket topic
	CreatedBy int64     `json:"created_by"`
}

// Plugin implements plugin.Plugin.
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
		{Name: "checkgames", Confirm: true, Keywords: "start watch track monitor condition unban weekly count", Description: "Check weekly games: /checkgames [user id] [games] [weeks]", Handle: p.cmdCheck,
			Help: "/checkgames [user id] [games] [weeks]: report a player's games every week (in a ticket topic the id is optional)"},
		{Name: "checks", Keywords: "running active watched tracked who", Description: "List running games checks", Handle: p.cmdList,
			Help: "/checks: list running games checks"},
		{Name: "lastgames", Keywords: "count recent week days activity history played player many check", Description: "Games played in our group in the last 7 days, or more: /lastgames [user id] [days]", Handle: p.cmdLast,
			Help: "/lastgames [user id] [days]: games played in the Werewolf group in the last 7 (or any number of) days; " +
				"in General without an id, everyone being checked"},
		{Name: "stopcheckgames", Keywords: "cancel end remove cancelcheck finish", Description: "Stop a games check: /stopcheckgames [user id]", Handle: p.cmdCancel,
			Help: "/stopcheckgames [user id]: stop a games check (/cancelcheck does the same)"},
		{Name: "cancelcheck", Description: "Same as /stopcheckgames", Handle: p.cmdCancel},
		{Name: "setcheckgames", Confirm: true, Keywords: "change target number amount configure", Description: "Default weekly games for /checkgames", AdminOnly: true, Handle: p.cmdSetDefault,
			Help: "/setcheckgames &lt;games&gt;: default weekly games for /checkgames"},
	}
}

// Run checks for due reports every few minutes.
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

func (p *Plugin) defaultGames(ctx context.Context) int {
	if v, ok, _ := p.h.Data().Get(ctx, keyDefaultGames); ok {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			return n
		}
	}
	return fallbackGames
}

func key(userID int64) string { return checkPrefix + strconv.FormatInt(userID, 10) }

func (p *Plugin) save(ctx context.Context, c *Check) error {
	b, err := json.Marshal(c)
	if err != nil {
		return err
	}
	return p.h.Data().Set(ctx, key(c.UserID), string(b))
}

func (p *Plugin) all(ctx context.Context) ([]*Check, error) {
	raw, err := p.h.Data().List(ctx, checkPrefix)
	if err != nil {
		return nil, err
	}
	out := make([]*Check, 0, len(raw))
	for k, v := range raw {
		var c Check
		if err := json.Unmarshal([]byte(v), &c); err != nil {
			p.h.Log().Warn("bad check record", "key", k, "err", err)
			continue
		}
		out = append(out, &c)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].NextDue.Before(out[j].NextDue) })
	return out, nil
}

func mention(userID int64, n string) string {
	if n == "" {
		n = strconv.FormatInt(userID, 10)
	}
	return fmt.Sprintf(`<a href="tg://user?id=%d">%s</a>`, userID, html.EscapeString(n))
}

func plural(n int, one, many string) string {
	if n == 1 {
		return one
	}
	return many
}

// parseArgs reads "[user id] [games] [weeks]".
func parseArgs(args string, defaultGames int) (userID int64, games, weeks int, err error) {
	games, weeks = defaultGames, 1
	var nums []int64
	for _, f := range strings.Fields(args) {
		n, perr := strconv.ParseInt(f, 10, 64)
		if perr != nil || n <= 0 {
			return 0, 0, 0, fmt.Errorf("%q is not a positive number", f)
		}
		nums = append(nums, n)
	}
	if len(nums) > 0 && nums[0] >= minUserID {
		userID, nums = nums[0], nums[1:]
	}
	if len(nums) > 2 {
		return 0, 0, 0, errors.New("too many numbers")
	}
	if len(nums) >= 1 {
		games = int(nums[0])
	}
	if len(nums) == 2 {
		weeks = int(nums[1])
	}
	if games > 10000 || weeks > 52 {
		return 0, 0, 0, errors.New("games must be at most 10000 and weeks at most 52")
	}
	return userID, games, weeks, nil
}

const usage = "Usage: /checkgames [user id] [games] [weeks]\n" +
	"In a ticket topic the user id is optional. Games default to the /setcheckgames value, weeks to 1.\n" +
	"Example: /checkgames 45 4 (45 games a week, reported weekly for 4 weeks)"

func (p *Plugin) cmdCheck(ctx context.Context, c *plugin.Call) {
	userID, games, weeks, err := parseArgs(c.Args, p.defaultGames(ctx))
	if err != nil {
		p.h.Reply(ctx, c.Msg, html.EscapeString(err.Error()+"\n\n"+usage))
		return
	}
	who := ""
	if userID == 0 && c.Ticket != nil {
		userID, who = c.Ticket.UserID, c.Ticket.Name
	}
	if userID == 0 {
		p.h.Reply(ctx, c.Msg, html.EscapeString(usage))
		return
	}
	stats := p.h.Stats()
	if stats == nil {
		p.h.Reply(ctx, c.Msg, "Games checks need the Black Werewolf stats API (BWW_API_URL).")
		return
	}
	st, err := stats.PlayerStats(ctx, userID)
	if err != nil {
		p.h.Reply(ctx, c.Msg, "⚠️ The stats API is unavailable right now, so I can't record the starting point. Try again in a bit.")
		return
	}
	total := 0
	if st != nil {
		total = st.GamesPlayed
	}
	if who == "" {
		who = p.playerName(ctx, userID)
	}
	_, existed, _ := p.h.Data().Get(ctx, key(userID))
	now := p.h.Now()
	thread := c.Msg.MessageThreadID
	if c.Elsewhere() {
		thread = 0 // reports go to the support group
	}
	check := &Check{
		UserID: userID, Name: who, Target: games, Weeks: weeks, Started: now, NextDue: now.Add(week),
		LastTotal: total, ThreadID: thread, CreatedBy: senderID(c),
	}
	if err := p.save(ctx, check); err != nil {
		p.h.Log().Error("save check", "err", err)
		p.h.Reply(ctx, c.Msg, "⚠️ Could not save the check.")
		return
	}
	text := fmt.Sprintf("🎮 Games check started for %s: <b>%d games a week</b> for %d %s.\n"+
		"Starting total: %d games. First report on %s.",
		mention(userID, who), games, weeks, plural(weeks, "week", "weeks"), total, check.NextDue.UTC().Format("Mon 2 Jan 15:04 UTC"))
	if existed {
		text += "\n(This replaces the check that was already running for them.)"
	}
	p.h.Reply(ctx, c.Msg, text)
}

func senderID(c *plugin.Call) int64 {
	if c.Msg.From != nil {
		return c.Msg.From.ID
	}
	return 0
}

func (p *Plugin) cmdList(ctx context.Context, c *plugin.Call) {
	checks, err := p.all(ctx)
	if err != nil {
		p.h.Reply(ctx, c.Msg, "⚠️ Could not read the checks.")
		return
	}
	if len(checks) == 0 {
		p.h.Reply(ctx, c.Msg, "No games checks are running.")
		return
	}
	lines := []string{"🎮 <b>Games checks</b>"}
	for _, ch := range checks {
		lines = append(lines, fmt.Sprintf("• %s (<code>%d</code>): %d/week, week %d of %d, next report %s",
			mention(ch.UserID, ch.Name), ch.UserID, ch.Target, len(ch.Results)+1, ch.Weeks,
			ch.NextDue.UTC().Format("Mon 2 Jan 15:04 UTC")))
	}
	p.h.Reply(ctx, c.Msg, strings.Join(lines, "\n"))
}

func (p *Plugin) cmdCancel(ctx context.Context, c *plugin.Call) {
	var userID int64
	if f := strings.Fields(c.Args); len(f) > 0 {
		userID, _ = strconv.ParseInt(f[0], 10, 64)
	} else if c.Ticket != nil {
		userID = c.Ticket.UserID
	}
	if userID <= 0 {
		p.h.Reply(ctx, c.Msg, "Usage: /stopcheckgames &lt;user id&gt;, or /stopcheckgames in the user's ticket topic.")
		return
	}
	if _, ok, _ := p.h.Data().Get(ctx, key(userID)); !ok {
		p.h.Reply(ctx, c.Msg, fmt.Sprintf("No games check is running for <code>%d</code>.", userID))
		return
	}
	if err := p.h.Data().Delete(ctx, key(userID)); err != nil {
		p.h.Reply(ctx, c.Msg, "⚠️ Could not stop the check.")
		return
	}
	p.h.Reply(ctx, c.Msg, fmt.Sprintf("🛑 Games check for <code>%d</code> stopped.", userID))
}

// parseLastArgs reads "[user id] [days]".
func parseLastArgs(args string) (userID int64, days int, err error) {
	days = defaultDays
	f := strings.Fields(args)
	nums := make([]int64, len(f))
	for i, s := range f {
		n, perr := strconv.ParseInt(s, 10, 64)
		if perr != nil || n <= 0 {
			return 0, 0, fmt.Errorf("%q is not a positive number", s)
		}
		nums[i] = n
	}
	if len(nums) > 0 && nums[0] >= minUserID {
		userID, nums = nums[0], nums[1:]
	}
	if len(nums) > 1 {
		return 0, 0, errors.New("too many numbers")
	}
	if len(nums) == 1 {
		if nums[0] > maxDays {
			return 0, 0, fmt.Errorf("days must be at most %d", maxDays)
		}
		days = int(nums[0])
	}
	return userID, days, nil
}

const lastUsage = "Usage: /lastgames [user id] [days]\n" +
	"In a ticket topic the user id is optional. In General without one, it shows everyone being checked. Days default to 7.\n" +
	"Example: /lastgames 14 (the last 14 days)"

// cmdLast shows how many games a player, or everyone being checked, played in the Werewolf group lately.
func (p *Plugin) cmdLast(ctx context.Context, c *plugin.Call) {
	userID, days, err := parseLastArgs(c.Args)
	if err != nil {
		p.h.Reply(ctx, c.Msg, html.EscapeString(err.Error()+"\n\n"+lastUsage))
		return
	}
	if userID == 0 && c.Ticket != nil {
		userID = c.Ticket.UserID
	}
	stats, gid := p.h.Stats(), p.h.WerewolfGroup()
	if stats == nil {
		p.h.Reply(ctx, c.Msg, "Counting games needs the Black Werewolf stats API (BWW_API_URL).")
		return
	}
	if gid == 0 {
		p.h.Reply(ctx, c.Msg, "Set your Werewolf group first with /setgroup.")
		return
	}
	checks, err := p.all(ctx)
	if err != nil {
		p.h.Reply(ctx, c.Msg, "⚠️ Could not read the checks.")
		return
	}
	players := checks
	if userID != 0 {
		players = []*Check{p.playerFor(ctx, checks, userID)}
	}
	if len(players) == 0 {
		p.h.Reply(ctx, c.Msg, "No games checks are running.\n\n"+html.EscapeString(lastUsage))
		return
	}
	if days > defaultDays {
		p.h.Reply(ctx, c.Msg, fmt.Sprintf("⏳ Counting the last %d days, this can take a few minutes…", days))
	}
	games, err := stats.GamesSince(ctx, gid, p.h.Now().Add(-time.Duration(days)*24*time.Hour))
	if err != nil {
		p.h.Log().Warn("count group games", "group", gid, "days", days, "err", err)
		p.h.Reply(ctx, c.Msg, "⚠️ The stats API is unavailable right now. Try again in a bit.")
		return
	}
	group := "the group"
	if g, err := stats.Group(ctx, gid); err == nil && g != nil && g.Name != "" {
		group = g.Name
	}
	lines := []string{fmt.Sprintf("🎮 <b>Last %d %s</b> in %s (%d games in total)", days, plural(days, "day", "days"),
		html.EscapeString(group), games.Total)}
	for _, pl := range players {
		n := games.ByPlayer[pl.UserID]
		line := fmt.Sprintf("• %s (<code>%d</code>): <b>%d</b> %s", mention(pl.UserID, pl.Name), pl.UserID, n, plural(n, "game", "games"))
		if pl.Target > 0 {
			line += fmt.Sprintf(", target %d a week", pl.Target)
		}
		lines = append(lines, line)
	}
	p.h.Reply(ctx, c.Msg, strings.Join(lines, "\n"))
}

// playerFor is the player's running check or, without one, just their ID and name.
func (p *Plugin) playerFor(ctx context.Context, checks []*Check, userID int64) *Check {
	for _, ch := range checks {
		if ch.UserID == userID {
			return ch
		}
	}
	return &Check{UserID: userID, Name: p.playerName(ctx, userID)}
}

// playerName is the name on the user's ticket or else in the stats API ("" if neither knows them).
func (p *Plugin) playerName(ctx context.Context, userID int64) string {
	if t, _ := p.h.TicketByUser(ctx, userID); t != nil {
		return t.Name
	}
	if pl, _ := p.h.Stats().Player(ctx, userID); pl != nil {
		return pl.Name
	}
	return ""
}

func (p *Plugin) cmdSetDefault(ctx context.Context, c *plugin.Call) {
	n, err := strconv.Atoi(strings.TrimSpace(c.Args))
	if err != nil || n <= 0 || n > 10000 {
		p.h.Reply(ctx, c.Msg, fmt.Sprintf("Usage: /setcheckgames &lt;games&gt;. Currently %d.", p.defaultGames(ctx)))
		return
	}
	if err := p.h.Data().Set(ctx, keyDefaultGames, strconv.Itoa(n)); err != nil {
		p.h.Reply(ctx, c.Msg, "⚠️ Could not save the setting.")
		return
	}
	p.h.Reply(ctx, c.Msg, fmt.Sprintf("✅ /checkgames now defaults to %d games a week.", n))
}

// RunDue sends every report that is due. If the API is down, the report waits for the next run.
func (p *Plugin) RunDue(ctx context.Context) {
	checks, err := p.all(ctx)
	if err != nil {
		p.h.Log().Error("read checks", "err", err)
		return
	}
	stats := p.h.Stats()
	if stats == nil {
		return
	}
	now := p.h.Now()
	for _, c := range checks {
		if now.Before(c.NextDue) {
			continue
		}
		st, err := stats.PlayerStats(ctx, c.UserID)
		if err != nil {
			p.h.Log().Warn("games check postponed: stats unavailable", "user", c.UserID, "err", err)
			continue
		}
		total := c.LastTotal
		if st != nil {
			total = st.GamesPlayed
		}
		played := max(total-c.LastTotal, 0)
		c.Results = append(c.Results, played)
		c.LastTotal = total
		c.NextDue = c.NextDue.Add(week)
		finished := len(c.Results) >= c.Weeks

		thread := c.ThreadID
		if t, _ := p.h.TicketByUser(ctx, c.UserID); t != nil && t.ThreadID != 0 {
			thread = t.ThreadID
		}
		if err := p.h.Post(ctx, thread, p.report(c, played, finished)); err != nil && thread != 0 {
			_ = p.h.Post(ctx, 0, p.report(c, played, finished)) // the topic may be gone: fall back to General
		}
		if finished {
			err = p.h.Data().Delete(ctx, key(c.UserID))
		} else {
			err = p.save(ctx, c)
		}
		if err != nil {
			p.h.Log().Error("update check", "user", c.UserID, "err", err)
		}
	}
}

func (p *Plugin) report(c *Check, played int, finished bool) string {
	ok := "❌"
	if played >= c.Target {
		ok = "✅"
	}
	var b strings.Builder
	fmt.Fprintf(&b, "🎮 <b>Games check</b> for %s (<code>%d</code>): week %d of %d\n",
		mention(c.UserID, c.Name), c.UserID, len(c.Results), c.Weeks)
	fmt.Fprintf(&b, "Played this week: <b>%d</b> / %d %s", played, c.Target, ok)
	if finished && c.Weeks > 1 {
		met := 0
		for _, r := range c.Results {
			if r >= c.Target {
				met++
			}
		}
		fmt.Fprintf(&b, "\n\n🏁 Check finished: target met in %d of %d weeks.", met, c.Weeks)
	} else if !finished {
		fmt.Fprintf(&b, "\nNext report: %s", c.NextDue.UTC().Format("Mon 2 Jan 15:04 UTC"))
	}
	return b.String()
}
