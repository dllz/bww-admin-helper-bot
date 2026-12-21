// Package topgifs is a plugin that lets each week's top players choose a personal GIF.
//
// Every week (Monday 00:00 UTC by default) the bot takes the top 3 of the Werewolf group's
// top players. It DMs each of them, if they have started the bot, explaining how to send a GIF
// choice: "<Purpose> <GifHash>". The hash comes from @blackwerewolfgifs and the purposes from the
// Werewolf bot itself (so no list here goes out of date). The admins then get a ready command:
//
//	/addgif <Purpose> <GifHash> <UserID>
//
// A top player may give their GIF to someone else. When a player who isn't invited sends the bot
// a GIF, the admins are asked in their ticket whether one of the top players gave it to them
// (buttons per top player); /transfergif does the same by hand. A top player can also give it away
// themselves: the invitation has a button for that, and they send the other player's @username or ID.
// A transfer edits the giver's invitation to say so and invites the new player instead.
//
// Admins can also give anyone a GIF with /givegif, whether or not they're a top player: the player
// goes through the same steps.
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
	"sync"
	"time"

	"github.com/go-telegram/bot/models"

	"github.com/dllz/bww-admin-helper-bot/internal/bww"
	"github.com/dllz/bww-admin-helper-bot/internal/extract"
	"github.com/dllz/bww-admin-helper-bot/internal/plugin"
)

const (
	name         = "topgifs"
	keyRound     = "round"    // start time (RFC3339) of the last round that ran
	keySchedule  = "schedule" // "<weekday> <hour>" in UTC
	keyThread    = "thread"   // topic for admin requests (0 = General)
	invitePrefix = "invite:"
	askedPrefix  = "asked:" // asked:<user id> = round in which the admins were asked about their GIF
	topN         = 3
	gifGroup     = "@blackwerewolfgifs"
	defaultDay   = time.Monday
	defaultHour  = 0
	giftTime     = 7 * 24 * time.Hour // how long a /givegif GIF outlives new rounds
)

var (
	reUsername = regexp.MustCompile(`^@?([A-Za-z][A-Za-z0-9_]{3,31})$`)
	reUserID   = regexp.MustCompile(`^[0-9]{1,15}$`)
	reHash     = regexp.MustCompile(`^[A-Za-z0-9_-]{20,200}$`)
	rePurpose  = regexp.MustCompile(`^[A-Za-z]{3,40}$`) // e.g. StartGame; the Werewolf bot checks the exact name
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
	Group     string    `json:"group,omitempty"`
	Msgs      []int     `json:"msgs,omitempty"`   // the bot's DMs about the GIF, edited if it's transferred
	Giving    bool      `json:"giving,omitempty"` // waiting for the @username or ID of who gets their GIF

	// A transferred GIF: the giver's invitation keeps To*, the new player's gets From*.
	ToID     int64  `json:"to_id,omitempty"`
	ToName   string `json:"to_name,omitempty"`
	FromID   int64  `json:"from_id,omitempty"`
	FromName string `json:"from_name,omitempty"`

	// A GIF from the admins (/givegif): no rank and no giver.
	Gift    bool      `json:"gift,omitempty"`
	Started time.Time `json:"started,omitempty"`

	Draft *draft `json:"draft,omitempty"` // what they sent of the purpose and hash so far
}

// topPlayer reports whether the GIF is the player's own as a top player, so they may give it away.
func (inv *Invite) topPlayer() bool { return inv.FromID == 0 && !inv.Gift }

// what is how the bot calls the GIF to the player.
func (inv *Invite) what() string {
	if inv.Gift {
		return "personal GIF"
	}
	return "top-player GIF"
}

// open reports whether the GIF can still be chosen or given away.
func (inv *Invite) open() bool { return inv.Hash == "" && inv.ToID == 0 }

// Plugin implements plugin.Plugin, plugin.PrivateHandler and plugin.CallbackHandler.
type Plugin struct {
	h      plugin.Host
	tick   time.Duration
	reader extract.Reader // reads free text; nil if it isn't set up
	users  sync.Map       // user ID -> *sync.Mutex; one message of a player at a time
}

// New creates the plugin.
func New(reader extract.Reader) plugin.Plugin { return &Plugin{tick: 5 * time.Minute, reader: reader} }

func (p *Plugin) Name() string       { return name }
func (p *Plugin) Init(h plugin.Host) { p.h = h }

func (p *Plugin) Commands() []plugin.Command {
	return []plugin.Command{
		{Name: "topgifs", Keywords: "status list choices winners", Description: "This week's top players and their GIF choices", Handle: p.cmdStatus,
			Help: "/topgifs: this week's top players and their GIF choices"},
		{Name: "topgifsnow", Confirm: true, Keywords: "start round resend nudge", Description: "Invite the top 3 now, or one player (in their ticket / by ID)", AdminOnly: true, Handle: p.cmdNow,
			Help: "/topgifsnow [user id]: in a player's ticket or with an ID, invite just that top player; in General, the whole top 3"},
		{Name: "settopgifs", Confirm: true, Keywords: "schedule time change configure", Description: "When top players are picked: /settopgifs <day> <hour UTC>", AdminOnly: true, Handle: p.cmdSchedule,
			Help: "/settopgifs &lt;day&gt; &lt;hour UTC&gt;: when each week's top players are picked"},
		{Name: "settopgifhere", Confirm: true, SupportOnly: true, Keywords: "requests location move", Description: "Post GIF requests in this topic", AdminOnly: true, Handle: p.cmdHere,
			Help: "/settopgifhere: post GIF requests in this topic"},
		{Name: "transfergif", Confirm: true, Keywords: "give move swap share", Description: "A top player gave their GIF to someone: /transfergif [from] [to]", AdminOnly: true, Handle: p.cmdTransfer,
			Help: "/transfergif [from id] [to id]: a top player gave their GIF to someone else. In the new player's ticket, " +
				"no IDs shows a button per top player"},
		{Name: "givegif", Confirm: true, Keywords: "start flow anyone someone transfer gift grant add invite", Description: "Let anyone choose a GIF: /givegif [user id or @username]", AdminOnly: true, Handle: p.cmdGive,
			Help: "/givegif [user id or @username]: let anyone choose a personal GIF, top player or not; " +
				"in their ticket no id is needed"},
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
	for _, prefix := range []string{invitePrefix, askedPrefix} { // forget last round's invitations
		old, err := p.h.Data().List(ctx, prefix)
		if err != nil {
			return err
		}
		for k, v := range old {
			if prefix == invitePrefix && p.keepGift(v) {
				continue
			}
			_ = p.h.Data().Delete(ctx, k)
		}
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

// keepGift reports whether a saved invitation is a recent /givegif GIF that isn't finished yet.
// Those have nothing to do with the weekly top players, so a new round leaves them alone.
func (p *Plugin) keepGift(v string) bool {
	var inv Invite
	return json.Unmarshal([]byte(v), &inv) == nil && inv.Gift && !inv.Done && p.h.Now().Sub(inv.Started) < giftTime
}

// inviteOne DMs one top player and saves their invitation.
func (p *Plugin) inviteOne(ctx context.Context, round string, rank int, tp bww.TopPlayer, group string) (*Invite, error) {
	inv := &Invite{Round: round, UserID: tp.Player.TelegramID, Name: tp.Player.Name, Rank: rank, Games: tp.Games, Group: group}
	return inv, p.sendInvite(ctx, inv)
}

// sendInvite DMs the invitation (the giver's or the new player's) and saves it.
func (p *Plugin) sendInvite(ctx context.Context, inv *Invite) error {
	id, err := p.h.SendPrivate(ctx, inv.UserID, inviteText(inv), inviteButtons(inv)...)
	inv.Reachable, inv.Msgs = err == nil, nil
	if err == nil {
		inv.Msgs = []int{id}
	} else if !errors.Is(err, plugin.ErrCannotMessage) {
		p.h.Log().Warn("invite top player", "user", inv.UserID, "err", err)
	}
	return p.save(ctx, inv)
}

// inviteButtons lets a top player give their GIF away (not one who was given it).
func inviteButtons(inv *Invite) []plugin.Button {
	if !inv.topPlayer() {
		return nil
	}
	return []plugin.Button{{Text: "🎁 Give my GIF to someone else", Style: plugin.Blue, Data: "give"}}
}

func inviteLine(inv *Invite) string {
	state := "invited ✅"
	if !inv.Reachable && inv.Gift {
		state = "hasn't started the bot ❌ (ask them to message the bot; they get the instructions as soon as they do)"
	} else if !inv.Reachable {
		state = "hasn't started the bot ❌ (ask them to message the bot, then use /topgifsnow in their ticket)"
	}
	return who(inv) + ": " + state
}

// who is "#rank Name (N games)", or "#rank Name (from Giver)" for a transferred GIF.
func who(inv *Invite) string {
	if inv.Gift {
		return "🎁 " + mention(inv.UserID, inv.Name) + " (GIF from the admins)"
	}
	if inv.FromID != 0 {
		return fmt.Sprintf("#%d %s (from %s)", inv.Rank, mention(inv.UserID, inv.Name), mention(inv.FromID, inv.FromName))
	}
	return fmt.Sprintf("#%d %s (%d games)", inv.Rank, mention(inv.UserID, inv.Name), inv.Games)
}

func groupName(inv *Invite) string {
	if inv.Group == "" {
		return "the group"
	}
	return html.EscapeString(inv.Group)
}

func inviteText(inv *Invite) string {
	head := fmt.Sprintf("🏆 Congratulations! You're <b>#%d</b> of this week's top players in %s with %d games.",
		inv.Rank, groupName(inv), inv.Games)
	if inv.FromID != 0 {
		head = fmt.Sprintf("🎁 Good news! %s, <b>#%d</b> of this week's top players in %s, gave you their top-player GIF.",
			html.EscapeString(displayName(inv.FromID, inv.FromName)), inv.Rank, groupName(inv))
	}
	if inv.Gift {
		head = "🎁 Good news! The admins of " + groupName(inv) + " are giving you a personal GIF."
	}
	return head + "\n\nYou can choose a personal GIF that the Werewolf bot shows for you.\n\n" + formatHelp + "\n\n/gif shows this again."
}

func displayName(userID int64, n string) string {
	if n == "" {
		return strconv.FormatInt(userID, 10)
	}
	return n
}

func mention(userID int64, n string) string {
	return fmt.Sprintf(`<a href="tg://user?id=%d">%s</a>`, userID, html.EscapeString(displayName(userID, n)))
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
	defer p.lock(m.From.ID)()
	inv := p.invite(ctx, m.From.ID)
	if inv == nil {
		return isGIF(m) && p.askTransfer(ctx, m)
	}
	if !inv.open() {
		return false // they've claimed their GIF or given it away: an ordinary message
	}
	if !inv.Reachable { // they couldn't be invited before; now they've started the bot
		if p.sendInvite(ctx, inv) == nil && inv.Reachable && inv.FromID != 0 {
			_, _ = p.h.SendPrivate(ctx, inv.FromID, "✅ <b>"+html.EscapeString(displayName(inv.UserID, inv.Name))+
				"</b> has started me and got the instructions for your GIF.")
		}
	}
	fields := strings.Fields(m.Text)
	if inv.Giving && len(fields) == 1 && (reUsername.MatchString(fields[0]) || reUserID.MatchString(fields[0])) &&
		!strings.HasPrefix(fields[0], "/") {
		p.h.Relay(ctx, m)
		p.pickRecipient(ctx, inv, m, fields[0])
		return true
	}
	if !isGIF(m) {
		return p.readChoice(ctx, inv, m)
	}
	if inv.Ignore {
		return false
	}
	// Staff see the GIF in the ticket as usual. The Werewolf bot needs the hash, so the bot
	// answers the GIF with the format, and the player can say it wasn't meant as their pick.
	p.h.Relay(ctx, m)
	why := fmt.Sprintf("since you're #%d this week", inv.Rank)
	if inv.FromID != 0 {
		why = "since " + html.EscapeString(displayName(inv.FromID, inv.FromName)) + " gave you theirs"
	} else if inv.Gift {
		why = "since the admins gave you one"
	}
	id, err := p.h.ReplyPrivate(ctx, m, fmt.Sprintf("🏆 I assume this is for your %s, %s! "+
		"The Werewolf bot needs the GIF's <b>hash</b> rather than the GIF itself.\n\n%s", inv.what(), why, formatHelp),
		plugin.Button{Text: "🙈 Not for my " + inv.what() + ", ignore", Data: "ignore"})
	if err == nil {
		inv.Msgs = append(inv.Msgs, id)
		_ = p.save(ctx, inv)
	}
	return true
}

func isGIF(m *models.Message) bool {
	return m.Animation != nil || m.Document != nil && strings.HasPrefix(m.Document.MimeType, "video/")
}

// accept takes the player's choice.
func (p *Plugin) accept(ctx context.Context, inv *Invite, purpose, hash string) bool {
	inv.Purpose, inv.Hash, inv.Draft = purpose, hash, nil
	if !p.submit(ctx, inv) {
		return false
	}
	_, _ = p.h.SendPrivate(ctx, inv.UserID, fmt.Sprintf("✅ Thanks! Your GIF for <b>%s</b> was sent to the admins. "+
		"I'll let you know when it's added.", html.EscapeString(purpose)))
	return true
}

// submit saves a new choice and posts it for the admins with a "Mark done" button.
func (p *Plugin) submit(ctx context.Context, inv *Invite) bool {
	inv.Submitted, inv.Done, inv.DoneBy = p.h.Now(), false, ""
	if err := p.save(ctx, inv); err != nil {
		p.h.Log().Error("save gif choice", "err", err)
		_, _ = p.h.SendPrivate(ctx, inv.UserID, "⚠️ Something went wrong, please try again.")
		return false
	}
	// The command goes in the player's ticket; General (or /settopgifhere) only if there's no ticket.
	_ = p.h.Post(ctx, p.ticketThread(ctx, inv.UserID), requestText(inv), doneButton(inv))
	return true
}

// ticketThread is the user's ticket topic, or the GIF requests topic if they have none.
func (p *Plugin) ticketThread(ctx context.Context, userID int64) int {
	if t, err := p.h.TicketByUser(ctx, userID); err == nil && t != nil && t.ThreadID != 0 {
		return t.ThreadID
	}
	return p.thread(ctx)
}

func doneButton(inv *Invite) plugin.Button {
	return plugin.Button{Text: "✅ Mark done", Style: plugin.Green, Data: fmt.Sprintf("done:%d", inv.UserID)}
}

// requestText is the ready /addgif command for one choice.
func requestText(inv *Invite) string {
	from := ""
	if inv.FromID != 0 {
		from = ", given " + mention(inv.FromID, inv.FromName) + "'s GIF,"
	}
	label := fmt.Sprintf("🏆 Top #%d", inv.Rank)
	if inv.Gift {
		label = "🎁"
	}
	s := fmt.Sprintf("%s %s (<code>%d</code>)%s chose a GIF for <b>%s</b>:\n<code>/addgif %s %s %d</code>",
		label, mention(inv.UserID, inv.Name), inv.UserID, from, html.EscapeString(inv.Purpose),
		html.EscapeString(inv.Purpose), html.EscapeString(inv.Hash), inv.UserID)
	if inv.Done {
		s += "\n\n✅ Done by " + html.EscapeString(inv.DoneBy)
	}
	return s
}

// HandleCallback handles the player's "ignore" and the admins' "Mark done".
func (p *Plugin) HandleCallback(ctx context.Context, c *plugin.Callback) string {
	action, arg, _ := strings.Cut(c.Data, ":")
	if c.Private {
		defer p.lock(c.UserID)()
	}
	switch {
	case (action == "gifok" || action == "gifchange" || action == "gifhelp") && c.Private:
		return p.formPressed(ctx, c, action)
	case action == "ignore" && c.Private:
		return p.ignore(ctx, c)
	case (action == "give" || action == "givecancel" || action == "giveto") && c.Private:
		return p.givePressed(ctx, c, action, arg)
	case action == "done" && c.InSupportGroup:
		return p.markDone(ctx, c, arg)
	case (action == "xfer" || action == "xno") && c.InSupportGroup:
		return p.transferPressed(ctx, c, action, arg)
	}
	return ""
}

func (p *Plugin) ignore(ctx context.Context, c *plugin.Callback) string {
	inv := p.invite(ctx, c.UserID)
	if inv != nil && inv.ToID != 0 {
		return "You gave your GIF to someone else this week."
	}
	if inv != nil && !inv.Ignore {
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
		return "Only members of this group can mark this done."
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
	_, _ = p.h.SendPrivate(ctx, inv.UserID, "✅ The admins have added your GIF. Enjoy! 🎉")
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
	sort.Slice(invs, func(i, j int) bool { // by rank, the giver before whoever they gave it to, /givegif last
		if invs[i].Gift != invs[j].Gift {
			return invs[j].Gift
		}
		if invs[i].Rank != invs[j].Rank {
			return invs[i].Rank < invs[j].Rank
		}
		return invs[i].FromID == 0 && invs[j].FromID != 0
	})
	lines := []string{"🏆 <b>Top player GIFs</b>"}
	for _, inv := range invs {
		state := "waiting for their choice"
		switch {
		case inv.ToID != 0:
			state = "🎁 gave their GIF to " + mention(inv.ToID, inv.ToName)
		case inv.Done:
			state = "✅ GIF added by " + html.EscapeString(inv.DoneBy)
		case inv.Hash != "":
			state = fmt.Sprintf("chose <b>%s</b>: <code>/addgif %s %s %d</code>", html.EscapeString(inv.Purpose),
				html.EscapeString(inv.Purpose), html.EscapeString(inv.Hash), inv.UserID)
		case !inv.Reachable:
			state = "hasn't started the bot"
		}
		name := mention(inv.UserID, inv.Name)
		if inv.FromID != 0 {
			name += " (from " + mention(inv.FromID, inv.FromName) + ")"
		}
		label := fmt.Sprintf("#%d", inv.Rank)
		if inv.Gift {
			label = "🎁 From the admins:"
		}
		lines = append(lines, fmt.Sprintf("%s %s: %s", label, name, state))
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
	if old := p.invite(ctx, userID); old != nil {
		switch {
		case old.ToID != 0:
			return fmt.Sprintf("%s gave their GIF to %s this week.", mention(userID, old.Name), mention(old.ToID, old.ToName))
		case old.FromID != 0 && old.Hash != "":
			return fmt.Sprintf("%s already chose their GIF this week (%s).", mention(userID, old.Name), html.EscapeString(old.Purpose))
		case old.FromID != 0, old.Gift && old.Hash == "": // given a GIF: send the invitation again
			if err := p.sendInvite(ctx, old); err != nil {
				p.h.Log().Error("save invite", "err", err)
				return "⚠️ Could not save the invitation."
			}
			return inviteLine(old)
		}
	}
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

// --- transfers -------------------------------------------------------------------

// givers are this week's top players whose GIF is still open, by rank.
func (p *Plugin) givers(ctx context.Context) []Invite {
	raw, err := p.h.Data().List(ctx, invitePrefix)
	if err != nil {
		return nil
	}
	var out []Invite
	for _, v := range raw {
		var inv Invite
		if json.Unmarshal([]byte(v), &inv) == nil && inv.topPlayer() && inv.open() {
			out = append(out, inv)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Rank < out[j].Rank })
	return out
}

// askTransfer handles a GIF from a player who isn't invited: it goes to their ticket as usual and,
// while a top player's GIF is still open, the admins are asked (once a round) whether one of them
// gave it away. It reports whether it took the message.
func (p *Plugin) askTransfer(ctx context.Context, m *models.Message) bool {
	round, ok, err := p.h.Data().Get(ctx, keyRound)
	if err != nil || !ok {
		return false
	}
	givers := p.givers(ctx)
	if len(givers) == 0 {
		return false
	}
	k := askedPrefix + strconv.FormatInt(m.From.ID, 10)
	if v, _, _ := p.h.Data().Get(ctx, k); v == round && !plugin.Reprocessing(ctx) {
		return false
	}
	if err := p.h.Data().Set(ctx, k, round); err != nil {
		return false
	}
	p.h.Relay(ctx, m)
	name := strings.TrimSpace(m.From.FirstName + " " + m.From.LastName)
	_ = p.h.Post(ctx, p.ticketThread(ctx, m.From.ID), askText(m.From.ID, name), transferButtons(givers, m.From.ID)...)
	return true
}

func askText(userID int64, n string) string {
	return "🎁 " + mention(userID, n) + " sent a GIF but isn't one of this week's top players. " +
		"Did a top player give them their GIF? Pick who, and they'll be taken through choosing it."
}

func transferButtons(givers []Invite, to int64) []plugin.Button {
	bs := make([]plugin.Button, 0, len(givers)+1)
	for _, g := range givers {
		bs = append(bs, plugin.Button{Text: fmt.Sprintf("🎁 #%d %s", g.Rank, short(displayName(g.UserID, g.Name), 14)),
			Data: fmt.Sprintf("xfer:%d:%d", g.UserID, to)})
	}
	return append(bs, plugin.Button{Text: "✖️ No", Data: fmt.Sprintf("xno:%d", to)})
}

func short(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n-1]) + "…"
}

// transferPressed handles the admins' answer to askText.
func (p *Plugin) transferPressed(ctx context.Context, c *plugin.Callback, action, arg string) string {
	if !p.h.IsAdmin(ctx, c.UserID) {
		return "Only members of this group can transfer GIFs."
	}
	if action == "xno" {
		_ = p.h.Edit(ctx, c.ChatID, c.MessageID, "🎞 Not a transferred top-player GIF ("+html.EscapeString(c.UserName)+").")
		return "OK"
	}
	a, b, _ := strings.Cut(arg, ":")
	from, err1 := strconv.ParseInt(a, 10, 64)
	to, err2 := strconv.ParseInt(b, 10, 64)
	if err1 != nil || err2 != nil {
		return ""
	}
	inv, err := p.transfer(ctx, from, to, "")
	if err != nil {
		return err.Error()
	}
	_ = p.h.Edit(ctx, c.ChatID, c.MessageID, "🎁 GIF transferred by "+html.EscapeString(c.UserName)+":\n"+inviteLine(inv))
	return "Transferred"
}

// transfer gives top player from's GIF to player to: the giver's invitation is edited to say so
// and the new player is invited. Errors are plain text for the admins.
func (p *Plugin) transfer(ctx context.Context, fromID, toID int64, name string) (*Invite, error) {
	if fromID == toID {
		return nil, errors.New("a player can't give their GIF to themselves")
	}
	from := p.invite(ctx, fromID)
	if from == nil || !from.topPlayer() {
		return nil, fmt.Errorf("%d isn't one of this week's top players", fromID)
	}
	giver := displayName(fromID, from.Name)
	switch {
	case from.ToID != 0:
		return nil, fmt.Errorf("%s already gave their GIF to %s", giver, displayName(from.ToID, from.ToName))
	case from.Hash != "":
		return nil, fmt.Errorf("%s already chose their GIF this week", giver)
	}
	if old := p.invite(ctx, toID); old != nil {
		return nil, fmt.Errorf("%s already has a top-player GIF this week", displayName(toID, old.Name))
	}
	if t, err := p.h.TicketByUser(ctx, toID); err == nil && t != nil && t.Name != "" {
		name = t.Name
	}
	from.ToID, from.ToName, from.Giving = toID, name, false
	if err := p.save(ctx, from); err != nil {
		p.h.Log().Error("save transfer", "err", err)
		return nil, errors.New("could not save, please try again")
	}
	note := fmt.Sprintf("🎁 Your top-player GIF this week was transferred to <b>%s</b>, so this no longer applies. Thanks for sharing!",
		html.EscapeString(displayName(toID, name)))
	for _, id := range from.Msgs {
		_ = p.h.Edit(ctx, fromID, id, note)
	}
	inv := &Invite{Round: from.Round, UserID: toID, Name: name, Rank: from.Rank, Group: from.Group, FromID: fromID, FromName: from.Name}
	if err := p.sendInvite(ctx, inv); err != nil {
		p.h.Log().Error("save transferred invite", "err", err)
		return nil, errors.New("could not save the new invitation, please try again")
	}
	return inv, nil
}

// cmdTransfer: /transfergif <from> <to>; in the new player's ticket /transfergif <from>, or no
// arguments for a button per top player.
func (p *Plugin) cmdTransfer(ctx context.Context, c *plugin.Call) {
	const usage = "Usage: /transfergif &lt;from user id&gt; &lt;to user id&gt;, or in the new player's ticket " +
		"/transfergif [from user id]."
	f := strings.Fields(c.Args)
	ids := make([]int64, len(f))
	for i, s := range f {
		id, err := strconv.ParseInt(s, 10, 64)
		if err != nil {
			p.h.Reply(ctx, c.Msg, usage)
			return
		}
		ids[i] = id
	}
	var from, to int64
	switch {
	case len(ids) == 2:
		from, to = ids[0], ids[1]
	case len(ids) == 1 && c.Ticket != nil:
		from, to = ids[0], c.Ticket.UserID
	case len(ids) == 0 && c.Ticket != nil:
		givers := p.givers(ctx)
		if len(givers) == 0 {
			p.h.Reply(ctx, c.Msg, "No top player has a GIF left to give this week.")
			return
		}
		_ = p.h.Post(ctx, c.Ticket.ThreadID, askText(c.Ticket.UserID, c.Ticket.Name), transferButtons(givers, c.Ticket.UserID)...)
		return
	default:
		p.h.Reply(ctx, c.Msg, usage)
		return
	}
	inv, err := p.transfer(ctx, from, to, "")
	if err != nil {
		p.h.Reply(ctx, c.Msg, "⚠️ "+html.EscapeString(err.Error())+".")
		return
	}
	p.h.Reply(ctx, c.Msg, "🎁 GIF transferred:\n"+inviteLine(inv))
}

// cmdGive starts the GIF steps for anyone: in their ticket, or by ID or @username.
func (p *Plugin) cmdGive(ctx context.Context, c *plugin.Call) {
	const usage = "Usage: /givegif in the player's ticket, or /givegif &lt;user id or @username&gt;."
	f := strings.Fields(c.Args)
	var userID int64
	var name string
	switch {
	case len(f) == 1 && (reUserID.MatchString(f[0]) || reUsername.MatchString(f[0])):
		var msg string
		if userID, name, msg = p.resolvePlayer(ctx, f[0]); userID == 0 {
			p.h.Reply(ctx, c.Msg, msg)
			return
		}
	case len(f) == 0 && c.Ticket != nil:
		userID, name = c.Ticket.UserID, c.Ticket.Name
	default:
		p.h.Reply(ctx, c.Msg, usage)
		return
	}
	p.h.Reply(ctx, c.Msg, p.giveGIF(ctx, userID, name))
}

// giveGIF invites a player to choose a GIF from the admins. If they already have one to choose,
// that invitation is sent again instead.
func (p *Plugin) giveGIF(ctx context.Context, userID int64, name string) string {
	inv := p.invite(ctx, userID)
	switch {
	case inv != nil && inv.Hash != "" && !inv.Done:
		return fmt.Sprintf("%s already chose a GIF (%s) that's waiting for an admin. Add it and press <b>Mark done</b> first.",
			mention(userID, inv.Name), html.EscapeString(inv.Purpose))
	case inv != nil && inv.open():
		inv.Ignore = false // they may have said earlier GIFs weren't picks
	default:
		inv = &Invite{UserID: userID, Name: name, Gift: true, Started: p.h.Now()}
		if stats, gid := p.h.Stats(), p.h.WerewolfGroup(); stats != nil && gid != 0 {
			if g, err := stats.Group(ctx, gid); err == nil && g != nil { // only for the group's name
				inv.Group = g.Name
			}
		}
	}
	if err := p.sendInvite(ctx, inv); err != nil {
		p.h.Log().Error("save given gif", "err", err)
		return "⚠️ Could not save the invitation."
	}
	return inviteLine(inv)
}

// --- a top player gives their GIF away themselves ------------------------------------

// givePressed handles the player's buttons: start giving, cancel, and confirm a recipient.
func (p *Plugin) givePressed(ctx context.Context, c *plugin.Callback, action, arg string) string {
	inv := p.invite(ctx, c.UserID)
	switch {
	case inv == nil:
		_ = p.h.Edit(ctx, c.ChatID, c.MessageID, "This top-player GIF is from an earlier week.")
		return "That's from an earlier week."
	case inv.ToID != 0:
		return "You already gave your GIF to " + displayName(inv.ToID, inv.ToName) + "."
	case inv.Hash != "":
		return "You already chose your GIF this week."
	case !inv.topPlayer():
		return "A GIF you were given can't be passed on."
	}
	switch action {
	case "give":
		inv.Giving = true
		if err := p.save(ctx, inv); err != nil {
			return "⚠️ Could not save, please try again."
		}
		_, _ = p.h.SendPrivate(ctx, inv.UserID, "🎁 Who should get your top-player GIF? Send me their <b>@username</b> "+
			"or <b>Telegram ID</b>. They should be a player in "+groupName(inv)+", and they need to have messaged me "+
			"at least once so I can reach them.", cancelButton())
		return "OK"
	case "givecancel":
		inv.Giving = false
		_ = p.save(ctx, inv)
		_ = p.h.Edit(ctx, c.ChatID, c.MessageID, "👍 OK, your GIF stays yours.")
		return "Cancelled"
	}
	to, err := strconv.ParseInt(arg, 10, 64) // giveto:<id>
	if err != nil {
		return ""
	}
	name := ""
	if t, err := p.h.TicketByUser(ctx, to); err == nil && t != nil {
		name = t.Name
	}
	got, err := p.transfer(ctx, inv.UserID, to, name)
	if err != nil {
		return "⚠️ " + err.Error()
	}
	if !got.Reachable {
		_ = p.h.Edit(ctx, c.ChatID, c.MessageID, fmt.Sprintf("🎁 Your GIF now goes to <b>%s</b>.", html.EscapeString(displayName(to, got.Name))))
		_, _ = p.h.SendPrivate(ctx, inv.UserID, fmt.Sprintf("⚠️ <b>%s</b> hasn't started me yet, so I can't send them the "+
			"instructions. Please tell them to open %s and press <b>Start</b>. As soon as they do, I'll take them "+
			"through choosing the GIF and let you know.", html.EscapeString(displayName(to, got.Name)), p.botLink()))
	} else {
		_ = p.h.Edit(ctx, c.ChatID, c.MessageID, fmt.Sprintf("🎁 Done! <b>%s</b> gets your top-player GIF; I've sent them "+
			"the instructions. Thanks for sharing!", html.EscapeString(displayName(to, got.Name))))
	}
	_ = p.h.Post(ctx, p.ticketThread(ctx, inv.UserID), "🎁 "+mention(inv.UserID, inv.Name)+
		" gave their top-player GIF away themselves:\n"+inviteLine(got))
	return "Transferred"
}

// botLink is "@username" of this bot, or "the bot" if it isn't known.
func (p *Plugin) botLink() string {
	if u := p.h.BotUsername(); u != "" {
		return "@" + html.EscapeString(u)
	}
	return "the bot"
}

func cancelButton() plugin.Button {
	return plugin.Button{Text: "✖️ Cancel", Style: plugin.Red, Data: "givecancel"}
}

// pickRecipient resolves the @username or ID a giving player sent and asks them to confirm.
func (p *Plugin) pickRecipient(ctx context.Context, inv *Invite, m *models.Message, who string) {
	to, name, msg := p.resolvePlayer(ctx, who)
	if to == 0 {
		_, _ = p.h.ReplyPrivate(ctx, m, msg, cancelButton())
		return
	}
	if to == inv.UserID {
		_, _ = p.h.ReplyPrivate(ctx, m, "That's you! Send the @username or ID of the player who should get your GIF.", cancelButton())
		return
	}
	if old := p.invite(ctx, to); old != nil {
		_, _ = p.h.ReplyPrivate(ctx, m, html.EscapeString(displayName(to, name))+
			" already has a top-player GIF this week. Pick someone else, or cancel.", cancelButton())
		return
	}
	_, _ = p.h.ReplyPrivate(ctx, m, fmt.Sprintf("Give your top-player GIF to %s (<code>%d</code>)? You can't undo this.",
		mention(to, name), to),
		plugin.Button{Text: "✅ Yes, give it", Style: plugin.Green, Data: fmt.Sprintf("giveto:%d", to)}, cancelButton())
}

// resolvePlayer turns "@username" or an ID into a Black Werewolf player. On failure the ID is 0
// and msg says why (HTML).
func (p *Plugin) resolvePlayer(ctx context.Context, who string) (id int64, name, msg string) {
	stats := p.h.Stats()
	if reUserID.MatchString(who) {
		id, _ = strconv.ParseInt(who, 10, 64)
		if t, err := p.h.TicketByUser(ctx, id); err == nil && t != nil {
			name = t.Name
		}
	} else {
		u := reUsername.FindStringSubmatch(who)[1]
		if t, err := p.h.UserByUsername(ctx, u); err == nil && t != nil {
			id, name = t.UserID, t.Name
		} else if stats != nil && p.h.WerewolfGroup() != 0 { // the group's top list has usernames too
			if g, err := stats.Group(ctx, p.h.WerewolfGroup()); err == nil && g != nil {
				for _, tp := range g.TopPlayers {
					if strings.EqualFold(tp.Player.Username, u) {
						id, name = tp.Player.TelegramID, tp.Player.Name
					}
				}
			}
		}
		if id == 0 {
			return 0, "", "I don't know @" + html.EscapeString(u) + " yet: they haven't started me. Tell them to open " +
				p.botLink() + " and press <b>Start</b>, then send their username again (or send their Telegram ID now)."
		}
	}
	if stats != nil {
		pl, err := stats.Player(ctx, id)
		if err != nil {
			return 0, "", "⚠️ I couldn't check that player right now, please try again in a bit."
		}
		if pl == nil {
			return 0, "", "<code>" + strconv.FormatInt(id, 10) + "</code> isn't a Black Werewolf player I can find. " +
				"Check the username or ID and send it again."
		}
		if name == "" {
			name = pl.Name
		}
	}
	return id, name, ""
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
	if c.Elsewhere() {
		p.h.Reply(ctx, c.Msg, "GIF requests are always posted in the group with the tickets. Use this in one of its topics.")
		return
	}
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
