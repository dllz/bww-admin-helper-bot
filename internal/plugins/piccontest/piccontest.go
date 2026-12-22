// Package piccontest runs a picture contest. Players send the bot a picture and choose to enter it;
// it is checked for signs of AI and posted in one topic of the support group, where staff rate it.
package piccontest

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/go-telegram/bot/models"

	"github.com/dllz/bww-admin-helper-bot/internal/aicheck"
	"github.com/dllz/bww-admin-helper-bot/internal/plugin"
)

const (
	keyContest  = "contest" // the running or last contest
	entryPrefix = "entry:"  // entry:<contest>:<n>

	maxTitle    = 60
	maxCaption  = 200
	maxEntered  = 3        // pictures a player can enter per contest, one at a time
	maxFileSize = 20 << 20 // what bots can download

	// A picture the player says nothing about goes to their ticket after this time.
	askTimeout = 10 * time.Minute
	runEvery   = time.Minute
	checkLimit = 2 * time.Minute
)

// Contest is the running contest, or the last one once it is closed.
type Contest struct {
	ID       int
	Title    string
	ChatID   int64 // the support group, for links
	ThreadID int
	Ends     time.Time // zero: until /stopcontest
	Special  int       `json:",omitempty"` // the number of the special whose start is the end, or 0
	With     string    `json:",omitempty"` // that special's title
	Closed   bool
	Asked    int // pictures players were asked about; numbers the stored entries
	Entered  int // pictures entered; numbers them for people
}

func (c *Contest) open(now time.Time) bool {
	return c != nil && !c.Closed && (c.Ends.IsZero() || now.Before(c.Ends))
}

// The states of an entry. Entries that turn out not to be for the contest are deleted.
const (
	stateAsked     = "asked"     // waiting for the player to say it's for the contest
	stateChecking  = "checking"  // entered; not yet in the review topic
	stateIn        = "in"        // in the review topic
	stateWithdrawn = "withdrawn" // taken back by the player
	stateOut       = "out"       // eliminated by staff
)

// Entry is one picture.
type Entry struct {
	Contest int
	N       int
	No      int // the number people see
	State   string
	From    models.User
	MsgID   int // the player's message with the picture
	ReplyTo int // the message it was a reply to, or 0
	Prompt  int // the bot's answer to it
	Pic     plugin.Picture
	Caption string
	Asked   time.Time

	PostID  int // the message in the review topic
	Checks  []aicheck.Result
	Votes   map[int64]int // staff user ID -> 1 to 5
	Recheck bool          // staff asked for the AI check to be done again
	Stale   bool          // the post is out of date
	OutBy   string        `json:",omitempty"` // who eliminated it
}

func (e *Entry) key() string { return entryKey(e.Contest, e.N) }

func (e *Entry) entered() bool { return e.State == stateChecking || e.State == stateIn }

// gone reports whether it was in the contest and isn't any more.
func (e *Entry) gone() bool { return e.State == stateWithdrawn || e.State == stateOut }

func (e *Entry) data(action string) string { return fmt.Sprintf("%s:%d:%d", action, e.Contest, e.N) }

func entryKey(contest, n int) string { return fmt.Sprintf("%s%d:%d", entryPrefix, contest, n) }

// Plugin implements plugin.Plugin.
type Plugin struct {
	h        plugin.Host
	checkers []aicheck.Checker
	mu       sync.Mutex // guards the stored contest and entries; never held during network calls
	wake     chan struct{}
	specials SpecialFunc      // nil without the events plugin
	albums   map[int64]string // player -> last album they were told about; guarded by mu
}

// New returns the plugin. The checkers are the AI detection APIs there are credentials for.
func New(checkers ...aicheck.Checker) *Plugin {
	return &Plugin{checkers: checkers, wake: make(chan struct{}, 1), albums: map[int64]string{}}
}

// SpecialFunc looks up a special that is planned or waiting for approval.
type SpecialFunc func(ctx context.Context, n int) (title string, start time.Time, ok bool)

// FollowSpecials lets contests end when a special starts. Call it before Run.
func (p *Plugin) FollowSpecials(f SpecialFunc) { p.specials = f }

// FollowsSpecials reports whether contests can end with a special.
func (p *Plugin) FollowsSpecials() bool { return p.specials != nil }

// Running returns the contest that is open now. ends is zero if staff close it by hand.
func (p *Plugin) Running(ctx context.Context) (id int, title string, ends time.Time, open bool) {
	c := p.contest(ctx)
	if !c.open(p.h.Now()) {
		return 0, "", ends, false
	}
	return c.ID, c.Title, c.Ends, true
}

// Name implements plugin.Plugin.
func (p *Plugin) Name() string { return "piccontest" }

// Init implements plugin.Plugin.
func (p *Plugin) Init(h plugin.Host) { p.h = h }

// Commands implements plugin.Plugin.
func (p *Plugin) Commands() []plugin.Command {
	return []plugin.Command{
		{Name: "startcontest", Description: "Start a picture contest", AdminOnly: true, Confirm: true,
			Keywords: "photo image picture competition submissions new open",
			Help: "/startcontest [end] &lt;title&gt;: start a picture contest. The end is a number of days, or a special: " +
				"/startcontest 7d Best wolf, /startcontest #3 Best wolf", Handle: p.cmdStart},
		{Name: "contestends", Description: "Change when the picture contest ends", AdminOnly: true, Confirm: true,
			Keywords: "photo image picture competition end special until extend deadline",
			Help:     "/contestends &lt;end&gt;: change when the contest ends: 4d from now, #3 when special 3 starts, or off", Handle: p.cmdEnds},
		{Name: "stopcontest", Description: "Close the picture contest and post the results", AdminOnly: true, Confirm: true,
			Keywords: "photo image picture competition end finish close cancel",
			Help:     "/stopcontest: close the picture contest and post the results", Handle: p.cmdStop},
		{Name: "contestresults", Description: "Ranking of the picture contest",
			Keywords: "photo image picture competition ratings score winner standings status",
			Help:     "/contestresults: the picture contest's ranking so far", Handle: p.cmdResults},
		{Name: "contestentries", Description: "Go through the pictures in the contest, one by one", AdminOnly: true, Confirm: true, SupportOnly: true,
			Keywords: "photo image picture competition valid review eliminate disqualify remove restore undo gallery",
			Help: "/contestentries: go through the pictures that are in the contest, to rate or eliminate them. " +
				"/contestentries out: the eliminated ones, to put them back", Handle: p.cmdEntries},
		{Name: "checkalerts", Description: "Get a private message when the free AI checks run out", AdminOnly: true, Confirm: true,
			Keywords: "photo image picture contest notify alert quota limit sightengine tokens pay",
			Help:     "/checkalerts: I message you in private when the free AI checks run out. /checkalerts off stops that", Handle: p.cmdAlerts},
	}
}

// Run implements plugin.Plugin: it checks and posts entries, and updates ratings.
func (p *Plugin) Run(ctx context.Context) error {
	t := time.NewTicker(runEvery)
	defer t.Stop()
	for {
		p.Process(ctx)
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-t.C:
		case <-p.wake:
		}
	}
}

func (p *Plugin) wakeUp() {
	select {
	case p.wake <- struct{}{}:
	default: // already due
	}
}

// --- storage: the caller holds p.mu --------------------------------------------------

func (p *Plugin) load(ctx context.Context, key string, v any) bool {
	raw, ok, err := p.h.Data().Get(ctx, key)
	if err != nil {
		p.h.Log().Error("load", "key", key, "err", err)
		return false
	}
	return ok && json.Unmarshal([]byte(raw), v) == nil
}

func (p *Plugin) save(ctx context.Context, key string, v any) error {
	b, err := json.Marshal(v)
	if err == nil {
		err = p.h.Data().Set(ctx, key, string(b))
	}
	if err != nil {
		p.h.Log().Error("save", "key", key, "err", err)
	}
	return err
}

func (p *Plugin) loadContest(ctx context.Context) *Contest {
	c := &Contest{}
	if !p.load(ctx, keyContest, c) {
		return nil
	}
	return c
}

func (p *Plugin) loadEntries(ctx context.Context, contest int) []*Entry {
	m, err := p.h.Data().List(ctx, fmt.Sprintf("%s%d:", entryPrefix, contest))
	if err != nil {
		p.h.Log().Error("list entries", "err", err)
		return nil
	}
	es := make([]*Entry, 0, len(m))
	for _, raw := range m {
		e := &Entry{}
		if json.Unmarshal([]byte(raw), e) == nil {
			es = append(es, e)
		}
	}
	return es
}

// --- the same, locking ---------------------------------------------------------------

func (p *Plugin) contest(ctx context.Context) *Contest {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.loadContest(ctx)
}

func (p *Plugin) entries(ctx context.Context, contest int) []*Entry {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.loadEntries(ctx, contest)
}

// update changes a stored entry. It returns nil if there is none or change says no.
func (p *Plugin) update(ctx context.Context, key string, change func(e *Entry) bool) *Entry {
	p.mu.Lock()
	defer p.mu.Unlock()
	e := &Entry{}
	if !p.load(ctx, key, e) || !change(e) || p.save(ctx, key, e) != nil {
		return nil
	}
	return e
}

// --- staff commands ------------------------------------------------------------------

var (
	reDays    = regexp.MustCompile(`^(\d{1,3})d(?:\s+|$)`)
	reSpecial = regexp.MustCompile(`^#(\d{1,6})(?:\s+|$)`)
)

// readEnd takes the end off the start of a command's text: "7d" or "#3". The error is for staff.
func (p *Plugin) readEnd(ctx context.Context, c *Contest, text string) (rest string, err error) {
	if m := reDays.FindStringSubmatch(text); m != nil {
		days, _ := strconv.Atoi(m[1])
		if days == 0 {
			return "", nil
		}
		c.Ends, c.Special, c.With = p.h.Now().AddDate(0, 0, days), 0, ""
		return text[len(m[0]):], nil
	}
	m := reSpecial.FindStringSubmatch(text)
	if m == nil {
		return text, nil
	}
	if p.specials == nil {
		return "", errors.New("Contests can only end with a special if the events plugin is on.")
	}
	n, _ := strconv.Atoi(m[1])
	title, start, ok := p.specials(ctx, n)
	if !ok {
		return "", fmt.Errorf("There's no special #%d coming up. /specials shows the numbers.", n)
	}
	if !p.h.Now().Before(start) {
		return "", fmt.Errorf("Special #%d has already started.", n)
	}
	c.Ends, c.Special, c.With = start, n, title
	return text[len(m[0]):], nil
}

// endText says when the contest ends (HTML), or "" if that's up to staff.
func (c *Contest) endText() string {
	if c.Ends.IsZero() {
		return ""
	}
	s := c.Ends.UTC().Format("Monday 2 January 15:04") + " UTC"
	if c.Special != 0 {
		s += ", when the special <b>" + html.EscapeString(c.With) + "</b> starts"
	}
	return s
}

func (p *Plugin) cmdEnds(ctx context.Context, c *plugin.Call) {
	args, next := strings.TrimSpace(c.Args), &Contest{}
	off := strings.EqualFold(args, "off")
	if !off {
		rest, err := p.readEnd(ctx, next, args)
		if err != nil {
			p.h.Reply(ctx, c.Msg, err.Error())
			return
		}
		if rest != "" || next.Ends.IsZero() {
			p.h.Reply(ctx, c.Msg, "Usage: /contestends 4d (from now), /contestends #3 (when special 3 starts), or /contestends off (until /stopcontest).")
			return
		}
	}
	p.mu.Lock()
	contest := p.loadContest(ctx)
	if !contest.open(p.h.Now()) {
		p.mu.Unlock()
		p.h.Reply(ctx, c.Msg, "No contest is running.")
		return
	}
	contest.Ends, contest.Special, contest.With = next.Ends, next.Special, next.With
	err := p.save(ctx, keyContest, contest)
	p.mu.Unlock()
	switch {
	case err != nil:
		p.h.Reply(ctx, c.Msg, "⚠️ Could not save the contest.")
	case off:
		p.h.Reply(ctx, c.Msg, "✅ The contest is open until you use /stopcontest.")
	default:
		p.h.Reply(ctx, c.Msg, "✅ The contest is open until "+contest.endText()+".")
	}
}

// followSpecial moves the contest's end along when its special is moved.
func (p *Plugin) followSpecial(ctx context.Context) {
	c := p.contest(ctx)
	if c == nil || c.Closed || c.Special == 0 || p.specials == nil {
		return
	}
	n := c.Special
	title, start, ok := p.specials(ctx, n)
	if ok && start.Equal(c.Ends) && title == c.With {
		return
	}
	p.mu.Lock()
	c = p.loadContest(ctx)
	if c == nil || c.Closed || c.Special != n {
		p.mu.Unlock()
		return
	}
	moved := ok && !start.Equal(c.Ends)
	if ok {
		c.Ends, c.With = start, title
	} else {
		c.Special, c.With = 0, ""
	}
	err := p.save(ctx, keyContest, c)
	p.mu.Unlock()
	switch {
	case err != nil:
	case !ok:
		_ = p.h.Post(ctx, c.ThreadID, fmt.Sprintf("⚠️ Special #%d isn't on any more. The contest still ends %s; change that with /contestends.", n, c.endText()))
	case moved:
		_ = p.h.Post(ctx, c.ThreadID, "🕙 The special was moved, so the contest is now open until "+c.endText()+".")
	}
}

func (p *Plugin) cmdStart(ctx context.Context, c *plugin.Call) {
	const usage = "Usage: /startcontest &lt;title&gt;, or with an end: /startcontest 7d &lt;title&gt; for 7 days, " +
		"/startcontest #3 &lt;title&gt; until special 3 starts. The title can be up to 60 characters."
	next := &Contest{ID: 1, ChatID: c.Msg.Chat.ID}
	title, err := p.readEnd(ctx, next, strings.Join(strings.Fields(c.Args), " "))
	if err != nil {
		p.h.Reply(ctx, c.Msg, err.Error())
		return
	}
	if title == "" || len([]rune(title)) > maxTitle {
		p.h.Reply(ctx, c.Msg, usage)
		return
	}
	old := p.contest(ctx)
	next.Title = title
	if c.Elsewhere() {
		next.ChatID = c.SupportChat // where the contest's topic is
	}
	if old != nil {
		if !old.Closed {
			p.h.Reply(ctx, c.Msg, "The contest <b>"+html.EscapeString(old.Title)+"</b> is still running. Close it with /stopcontest first.")
			return
		}
		for _, e := range p.entries(ctx, old.ID) {
			if e.State == stateAsked || e.State == stateChecking {
				p.wakeUp()
				p.h.Reply(ctx, c.Msg, "The last pictures of the previous contest are still being checked. Try again in a minute.")
				return
			}
		}
		next.ID = old.ID + 1
	}
	if next.ThreadID, err = p.h.CreateTopic(ctx, "📸 "+title); err != nil {
		p.h.Reply(ctx, c.Msg, "⚠️ Could not create the topic: "+html.EscapeString(err.Error()))
		return
	}
	p.mu.Lock()
	err = p.save(ctx, keyContest, next)
	p.mu.Unlock()
	if err != nil {
		p.h.Reply(ctx, c.Msg, "⚠️ Could not save the contest.")
		return
	}
	_ = p.h.Post(ctx, next.ThreadID, "📸 <b>"+html.EscapeString(title)+"</b>\nEntries appear here. Press 1 to 5 to rate one; "+
		"press the same number again to take your rating back.\n\n"+p.checksNote())
	p.h.Reply(ctx, c.Msg, "✅ The contest has started and entries go to its new topic. Text you can post for the players:\n\n"+
		"<blockquote>"+p.invitation(next)+"</blockquote>")
}

// checksNote tells staff which AI checks are on.
func (p *Plugin) checksNote() string {
	if len(p.checkers) == 0 {
		return "⚠️ No AI detection API is set up, so only AI labels in the file itself are found."
	}
	return "🤖 AI checks: " + p.checkerNames() + " and labels in the file. They can miss AI pictures and be wrong, so the decision is yours."
}

func (p *Plugin) checkerNames() string {
	names := make([]string, len(p.checkers))
	for i, c := range p.checkers {
		names[i] = c.Name()
	}
	return strings.Join(names, ", ")
}

// invitation explains the contest to players.
func (p *Plugin) invitation(c *Contest) string {
	s := "📸 Picture contest: <b>" + html.EscapeString(c.Title) + "</b>\nSend your picture to "
	if u := p.h.BotUsername(); u != "" {
		s += "@" + html.EscapeString(u)
	} else {
		s += "me"
	}
	s += " in a private chat and press <b>Enter it</b>. One picture per player at a time, made by you, no AI. You can replace it: up to " +
		strconv.Itoa(maxEntered) + " pictures in total."
	if !c.Ends.IsZero() {
		s += "\nOpen until " + c.endText() + "."
	}
	return s + "\n" + p.privacyNote()
}

// privacyNote says who gets to see the picture.
func (p *Plugin) privacyNote() string {
	if len(p.checkers) == 0 {
		return "Pictures are checked for AI and rated by the team."
	}
	return "Pictures are sent to " + p.checkerNames() + " to check for AI, and rated by the team."
}

func (p *Plugin) cmdStop(ctx context.Context, c *plugin.Call) {
	contest := p.closeContest(ctx, func(*Contest) bool { return true })
	if contest == nil {
		p.h.Reply(ctx, c.Msg, "No contest is running.")
		return
	}
	p.wakeUp()
	p.h.Reply(ctx, c.Msg, "🏁 The contest <b>"+html.EscapeString(contest.Title)+"</b> is closed. The results are in its topic. "+
		"You can still rate pictures; /contestresults shows the ranking with new ratings.")
}

// closeContest closes the running contest if due agrees, and posts the results in its topic.
func (p *Plugin) closeContest(ctx context.Context, due func(*Contest) bool) *Contest {
	p.mu.Lock()
	c := p.loadContest(ctx)
	if c == nil || c.Closed || !due(c) {
		p.mu.Unlock()
		return nil
	}
	c.Closed = true
	err := p.save(ctx, keyContest, c)
	p.mu.Unlock()
	if err != nil {
		return nil
	}
	_ = p.h.Post(ctx, c.ThreadID, "🏁 The contest is closed.\n\n"+p.results(ctx, c))
	return c
}

func (p *Plugin) cmdResults(ctx context.Context, c *plugin.Call) {
	contest := p.contest(ctx)
	if contest == nil {
		p.h.Reply(ctx, c.Msg, "There hasn't been a contest yet. Start one with /startcontest.")
		return
	}
	p.h.Reply(ctx, c.Msg, p.results(ctx, contest))
}

// --- private messages ----------------------------------------------------------------

// HandlePrivate implements plugin.PrivateHandler. While a contest is open, players are asked whether
// a picture is for the contest; until they answer it doesn't go to their ticket.
func (p *Plugin) HandlePrivate(ctx context.Context, m *models.Message) bool {
	c := p.contest(ctx)
	open := c.open(p.h.Now())
	if strings.EqualFold(strings.TrimSpace(m.Text), "/contest") {
		text := "There's no picture contest right now."
		if open {
			text = p.invitation(c)
		}
		p.h.Show(ctx, m)
		_, _ = p.h.ReplyPrivate(ctx, m, text)
		return true
	}
	if !open || m.From == nil {
		return false
	}
	pic, problem := picture(m)
	if (pic == nil && problem == "") || p.hasEntry(ctx, c.ID, m.From.ID) {
		return false
	}
	p.mu.Lock()
	used := p.enteredBefore(ctx, c.ID, m.From.ID)
	p.mu.Unlock()
	if used >= maxEntered {
		problem = fmt.Sprintf("you already entered %d pictures, and that's the most you can.", used)
	}
	if problem != "" && p.albumSeen(m) {
		return false
	}
	if problem != "" {
		_, _ = p.h.ReplyPrivate(ctx, m, "📸 I passed this on to the team. If it was for the contest: "+problem)
		return false
	}
	return p.ask(ctx, c.ID, m, *pic)
}

// picture returns the picture in a message. problem says why one can't be entered; both are empty
// if the message has no picture.
func picture(m *models.Message) (pic *plugin.Picture, problem string) {
	switch {
	case len(m.Photo) > 0:
		pic = &plugin.Picture{FileID: m.Photo[len(m.Photo)-1].FileID}
	case m.Document != nil && m.Animation == nil && strings.HasPrefix(m.Document.MimeType, "image/") && m.Document.MimeType != "image/gif":
		switch m.Document.MimeType {
		case "image/jpeg", "image/png", "image/webp":
		default:
			return nil, "please send it as a JPG or PNG file, or as a normal photo."
		}
		if m.Document.FileSize > maxFileSize {
			return nil, "files can be up to 20 MB, please send a smaller one."
		}
		pic = &plugin.Picture{FileID: m.Document.FileID, AsFile: true}
	default:
		return nil, ""
	}
	if m.MediaGroupID != "" {
		return nil, "please send the one picture you want to enter by itself, not in an album."
	}
	return pic, ""
}

// albumSeen reports whether m belongs to an album the player already got an answer about:
// each picture of an album is a message of its own.
func (p *Plugin) albumSeen(m *models.Message) bool {
	if m.MediaGroupID == "" {
		return false
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	seen := p.albums[m.From.ID] == m.MediaGroupID
	p.albums[m.From.ID] = m.MediaGroupID
	return seen
}

func (p *Plugin) hasEntry(ctx context.Context, contest int, userID int64) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.enteredBy(ctx, contest, userID)
}

// enteredBy reports whether the player has a picture in the contest. The caller holds p.mu.
func (p *Plugin) enteredBy(ctx context.Context, contest int, userID int64) bool {
	for _, e := range p.loadEntries(ctx, contest) {
		if e.From.ID == userID && e.entered() {
			return true
		}
	}
	return false
}

// enteredBefore counts the pictures a player entered in the contest, with those that aren't in it any
// more. The caller holds p.mu.
func (p *Plugin) enteredBefore(ctx context.Context, contest int, userID int64) int {
	n := 0
	for _, e := range p.loadEntries(ctx, contest) {
		if e.From.ID == userID && (e.entered() || e.gone()) {
			n++
		}
	}
	return n
}

// ask stores the picture and asks the player whether it's for the contest.
// false means it should go to their ticket after all.
func (p *Plugin) ask(ctx context.Context, contest int, m *models.Message, pic plugin.Picture) bool {
	p.mu.Lock()
	c := p.loadContest(ctx)
	if c == nil || c.ID != contest || !c.open(p.h.Now()) {
		p.mu.Unlock()
		return false
	}
	c.Asked++
	e := &Entry{Contest: c.ID, N: c.Asked, State: stateAsked, From: *m.From, MsgID: m.ID, Pic: pic,
		Caption: truncate(m.Caption, maxCaption), Asked: p.h.Now()}
	if m.ReplyToMessage != nil {
		e.ReplyTo = m.ReplyToMessage.ID
	}
	err := p.save(ctx, keyContest, c)
	if err == nil {
		err = p.save(ctx, e.key(), e)
	}
	p.mu.Unlock()
	if err != nil {
		return false
	}

	text := "📸 Enter this picture in the contest <b>" + html.EscapeString(c.Title) + "</b>?\n" + p.privacyNote()
	if !pic.AsFile {
		text += "\n💡 Sent as a <b>file</b>, it keeps its full quality and the AI check works best."
	}
	prompt, err := p.h.ReplyPrivate(ctx, m, text,
		plugin.Button{Text: "✅ Enter it", Style: plugin.Green, Data: e.data("enter")}, plugin.Button{Text: "✖️ No, it's for the team", Data: e.data("no")})
	if err != nil {
		p.h.Log().Warn("ask about picture", "err", err)
		p.drop(ctx, e.key())
		return false
	}
	p.update(ctx, e.key(), func(e *Entry) bool { e.Prompt = prompt; return true })
	return true
}

// drop removes an entry that is still waiting for the player's answer. It returns nil if it isn't.
func (p *Plugin) drop(ctx context.Context, key string) *Entry {
	p.mu.Lock()
	defer p.mu.Unlock()
	e := &Entry{}
	if !p.load(ctx, key, e) || e.State != stateAsked {
		return nil
	}
	if err := p.h.Data().Delete(ctx, key); err != nil {
		p.h.Log().Error("delete entry", "err", err)
		return nil
	}
	return e
}

// toTicket passes a picture that isn't for the contest on to the player's ticket.
func (p *Plugin) toTicket(ctx context.Context, key string, promptMsg int) bool {
	e := p.drop(ctx, key)
	if e == nil {
		return false
	}
	m := &models.Message{ID: e.MsgID, From: &e.From, Chat: models.Chat{ID: e.From.ID, Type: models.ChatTypePrivate}}
	if e.Pic.AsFile {
		m.Document = &models.Document{FileID: e.Pic.FileID}
	} else {
		m.Photo = []models.PhotoSize{{FileID: e.Pic.FileID}}
	}
	if e.ReplyTo != 0 {
		m.ReplyToMessage = &models.Message{ID: e.ReplyTo}
	}
	p.h.RelayToTeam(ctx, m)
	if promptMsg != 0 {
		_ = p.h.Edit(ctx, e.From.ID, promptMsg, "👍 I passed your picture on to the team. It's not in the contest.")
	}
	return true
}

// --- buttons -------------------------------------------------------------------------

// HandleCallback implements plugin.CallbackHandler. Data is <action>:<contest>:<n>[:<rating>].
func (p *Plugin) HandleCallback(ctx context.Context, c *plugin.Callback) string {
	f := strings.Split(c.Data, ":")
	if len(f) < 3 {
		return ""
	}
	contest, err1 := strconv.Atoi(f[1])
	n, err2 := strconv.Atoi(f[2])
	if err1 != nil || err2 != nil {
		return ""
	}
	key := entryKey(contest, n)
	switch {
	case c.Private && f[0] == "enter":
		return p.enter(ctx, c, contest, key)
	case c.Private && f[0] == "no":
		if !p.toTicket(ctx, key, c.MessageID) {
			return "I already passed it on."
		}
		return "Passed on"
	case c.Private && f[0] == "withdraw":
		return p.withdraw(ctx, c, contest, key)
	case c.InSupportGroup && f[0] == "rate" && len(f) == 4:
		return p.rate(ctx, c, contest, key, f[3])
	case c.InSupportGroup && f[0] == "recheck":
		return p.recheck(ctx, contest, key)
	case c.InSupportGroup && f[0] == "out":
		return p.eliminate(ctx, c, contest, key)
	case c.InSupportGroup && f[0] == "back":
		notice := p.putBack(ctx, contest, key)
		if now := p.contest(ctx); now != nil && now.ID == contest {
			text, buttons := p.eliminated(ctx, now)
			_ = p.h.Edit(ctx, c.ChatID, c.MessageID, text, buttons...)
		}
		return notice
	case c.InSupportGroup && f[0] == "return": // under a post that couldn't be deleted
		return p.putBack(ctx, contest, key)
	case c.InSupportGroup && (f[0] == "view" || f[0] == "vout"):
		return p.viewPressed(ctx, c, f[0], contest, n, "")
	case c.InSupportGroup && f[0] == "vrate" && len(f) == 4:
		return p.viewPressed(ctx, c, f[0], contest, n, f[3])
	}
	return ""
}

func (p *Plugin) enter(ctx context.Context, cb *plugin.Callback, contest int, key string) string {
	e, no := p.confirm(ctx, cb.UserID, contest, key)
	if e == nil {
		return no
	}
	p.wakeUp()
	p.mu.Lock()
	left := maxEntered - p.enteredBefore(ctx, contest, cb.UserID)
	p.mu.Unlock()
	more := fmt.Sprintf("Want to enter a different one? Withdraw this one first, then send the new one. You can do that %d more times.", left)
	switch {
	case left == 1:
		more = "Want to enter a different one? Withdraw this one first, then send the new one. You can do that once more."
	case left <= 0:
		more = fmt.Sprintf("This was your last one: you can enter %d pictures per contest. If you withdraw it, you can't enter another.", maxEntered)
	}
	_ = p.h.Edit(ctx, cb.ChatID, cb.MessageID, fmt.Sprintf("✅ Your picture is in the contest as <b>#%d</b>. Good luck!\n", e.No)+more,
		plugin.Button{Text: "↩️ Withdraw", Style: plugin.Red, Data: e.data("withdraw")})
	return "You're in!"
}

// confirm enters a picture the player was asked about. If that isn't possible the entry is nil and no says why.
func (p *Plugin) confirm(ctx context.Context, userID int64, contest int, key string) (entry *Entry, no string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	c, e := p.loadContest(ctx), &Entry{}
	switch {
	case c == nil || c.ID != contest || !c.open(p.h.Now()):
		return nil, "The contest is closed."
	case !p.load(ctx, key, e) || e.From.ID != userID || e.State != stateAsked:
		return nil, "I already dealt with that picture. Send it again to enter it."
	case p.enteredBy(ctx, contest, userID):
		return nil, "You already have a picture in the contest. Withdraw it first."
	case p.enteredBefore(ctx, contest, userID) >= maxEntered:
		return nil, fmt.Sprintf("You already entered %d pictures in this contest, that's the most you can.", maxEntered)
	}
	c.Entered++
	e.State, e.No = stateChecking, c.Entered
	if p.save(ctx, keyContest, c) != nil || p.save(ctx, key, e) != nil {
		return nil, "⚠️ Something went wrong, please try again."
	}
	return e, ""
}

func (p *Plugin) withdraw(ctx context.Context, cb *plugin.Callback, contest int, key string) string {
	c := p.contest(ctx)
	if c == nil || c.ID != contest || !c.open(p.h.Now()) {
		return "The contest is closed."
	}
	out := false
	if p.update(ctx, key, func(e *Entry) bool {
		if e.From.ID != cb.UserID || !e.entered() {
			out = e.From.ID == cb.UserID && e.State == stateOut
			return false
		}
		e.State, e.Recheck, e.Stale = stateWithdrawn, false, e.PostID != 0
		return true
	}) == nil {
		if out {
			return "The team took this picture out of the contest."
		}
		return "That picture isn't in the contest."
	}
	p.wakeUp()
	p.mu.Lock()
	used := p.enteredBefore(ctx, contest, cb.UserID)
	p.mu.Unlock()
	text := "↩️ You withdrew this picture. You can send another one while the contest is open."
	if used >= maxEntered {
		text = fmt.Sprintf("↩️ You withdrew this picture. You entered %d pictures, so you can't enter another one in this contest.", used)
	}
	_ = p.h.Edit(ctx, cb.ChatID, cb.MessageID, text)
	return "Withdrawn"
}

func (p *Plugin) rate(ctx context.Context, cb *plugin.Callback, contest int, key, rating string) string {
	stars, err := strconv.Atoi(rating)
	if err != nil || stars < 1 || stars > 5 {
		return ""
	}
	if c := p.contest(ctx); c == nil || c.ID != contest {
		return "That contest is over."
	}
	notice := ""
	if p.update(ctx, key, func(e *Entry) bool {
		if e.State != stateIn {
			return false
		}
		if e.Votes == nil {
			e.Votes = map[int64]int{}
		}
		if e.Votes[cb.UserID] == stars {
			delete(e.Votes, cb.UserID)
			notice = "Rating removed"
		} else {
			e.Votes[cb.UserID] = stars
			notice = fmt.Sprintf("You gave #%d %d ⭐", e.No, stars)
		}
		e.Stale = true
		return true
	}) == nil {
		return "That picture isn't in the contest any more."
	}
	p.wakeUp()
	return notice
}

func (p *Plugin) recheck(ctx context.Context, contest int, key string) string {
	if c := p.contest(ctx); c == nil || c.ID != contest {
		return "That contest is over."
	}
	if p.update(ctx, key, func(e *Entry) bool { e.Recheck = e.State == stateIn; return e.Recheck }) == nil {
		return "That picture isn't in the contest any more."
	}
	p.wakeUp()
	return "Checking again…"
}

// --- background work -----------------------------------------------------------------

// Process does everything that is due: end the contest, send unanswered pictures to the tickets,
// check and post new entries, and bring captions up to date.
func (p *Plugin) Process(ctx context.Context) {
	p.followSpecial(ctx)
	p.closeContest(ctx, func(c *Contest) bool { return !c.open(p.h.Now()) })
	c := p.contest(ctx)
	if c == nil {
		return
	}
	for _, e := range byNumber(p.entries(ctx, c.ID)) {
		if ctx.Err() != nil {
			return
		}
		if e.State == stateAsked && (c.Closed || p.h.Now().Sub(e.Asked) >= askTimeout) {
			p.toTicket(ctx, e.key(), e.Prompt)
		}
	}
	p.refreshPosts(ctx, c)
	for _, e := range byNumber(p.entries(ctx, c.ID)) {
		if e.State != stateChecking && !e.Recheck {
			continue
		}
		checks := e.Checks // kept from an earlier run if only posting failed
		if e.Recheck || len(checks) == 0 {
			checks = p.check(ctx, e)
		}
		if ctx.Err() != nil {
			return // shutting down; it's done again after the restart
		}
		if e.State == stateChecking {
			p.post(ctx, c, e.key(), checks)
		} else {
			p.update(ctx, e.key(), func(e *Entry) bool {
				e.Checks, e.Recheck, e.Stale = checks, false, true
				return true
			})
		}
		p.refreshPosts(ctx, c) // ratings shouldn't have to wait for every check
	}
}

func (p *Plugin) check(ctx context.Context, e *Entry) []aicheck.Result {
	ctx, cancel := context.WithTimeout(ctx, checkLimit)
	defer cancel()
	img, err := p.h.Download(ctx, e.Pic.FileID)
	if err != nil {
		p.h.Log().Warn("download picture", "entry", e.No, "err", err)
		return []aicheck.Result{{Checker: "Telegram", Err: "the picture couldn't be downloaded"}}
	}
	checks := aicheck.Run(ctx, img, p.checkers, e.Checks)
	for _, r := range checks {
		if r.Err != "" {
			p.h.Log().Warn("AI check", "entry", e.No, "checker", r.Checker, "err", r.Err)
		}
	}
	p.alertSpent(ctx, checks)
	return checks
}

// post puts a checked entry in the review topic, unless the player withdrew it meanwhile.
// If posting fails it is tried again on the next run.
func (p *Plugin) post(ctx context.Context, c *Contest, key string, checks []aicheck.Result) {
	e := p.update(ctx, key, func(e *Entry) bool { e.Checks = checks; return e.State == stateChecking })
	if e == nil {
		return
	}
	id, err := p.h.PostPicture(ctx, c.ThreadID, e.Pic, caption(c, e), buttons(e)...)
	if errors.Is(err, plugin.ErrTopicGone) && p.newTopic(ctx, c) {
		id, err = p.h.PostPicture(ctx, c.ThreadID, e.Pic, caption(c, e), buttons(e)...)
	}
	if err != nil {
		p.h.Log().Error("post entry", "entry", e.No, "err", err)
		return
	}
	p.update(ctx, key, func(e *Entry) bool {
		e.PostID = id
		if e.State == stateChecking {
			e.State = stateIn
		} else {
			e.Stale = true // withdrawn while it was being posted
		}
		return true
	})
}

// newTopic replaces a review topic someone deleted.
func (p *Plugin) newTopic(ctx context.Context, c *Contest) bool {
	id, err := p.h.CreateTopic(ctx, "📸 "+c.Title)
	if err != nil {
		p.h.Log().Error("recreate contest topic", "err", err)
		return false
	}
	c.ThreadID = id
	p.mu.Lock()
	defer p.mu.Unlock()
	if cur := p.loadContest(ctx); cur != nil && cur.ID == c.ID {
		cur.ThreadID = id
		return p.save(ctx, keyContest, cur) == nil
	}
	return false
}

func (p *Plugin) refreshPosts(ctx context.Context, c *Contest) {
	for _, e := range p.entries(ctx, c.ID) {
		if e.Stale && e.PostID != 0 {
			p.refreshPost(ctx, c, e.key())
		}
	}
}
