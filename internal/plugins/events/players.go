package events

import (
	"context"
	"errors"
	"fmt"
	"html"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/go-telegram/bot/models"

	"github.com/dllz/bww-admin-helper-bot/internal/extract"
	"github.com/dllz/bww-admin-helper-bot/internal/forms"
	"github.com/dllz/bww-admin-helper-bot/internal/plugin"
)

const (
	awaitPrefix = "await:" // await:<scope>:<user id>
	offerPrefix = "offer:" // offer:<user id>
	awaitTime   = 30 * time.Minute
	offerTime   = 24 * time.Hour
	listTime    = 10 * time.Minute // a list sent this soon after a template belongs to it
)

// await is a question outside the form: a player's name for special N, or staff's text for it.
type await struct {
	N    int       `json:"n"`
	At   time.Time `json:"at"`
	Chat int64     `json:"chat,omitempty"` // the staff group the text is expected in
}

// offer is a message that looked like a request, kept until the player says whether it was one.
type offer struct {
	Text    string               `json:"text,omitempty"` // "" once answered
	Premium map[string][]premium `json:"premium,omitempty"`
	At      time.Time            `json:"at"`
}

func awaitKey(scope string, user int64) string {
	return fmt.Sprintf("%s%s:%d", awaitPrefix, scope, user)
}

func offerKey(user int64) string { return offerPrefix + strconv.FormatInt(user, 10) }

func (p *Plugin) awaiting(ctx context.Context, scope string, user int64) *await {
	p.mu.Lock()
	defer p.mu.Unlock()
	a := &await{}
	if !p.load(ctx, awaitKey(scope, user), a) || p.h.Now().Sub(a.At) > awaitTime {
		return nil
	}
	return a
}

func (p *Plugin) stopWaiting(ctx context.Context, scope string, user int64) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.drop(ctx, awaitKey(scope, user))
}

// OpenForm implements plugin.FormHolder.
func (p *Plugin) OpenForm(ctx context.Context, userID int64, staff bool) string {
	scope := scopeUser
	if staff {
		scope = scopeStaff
	}
	switch {
	case p.draft(ctx, scope, userID) != nil:
		return "the form for a special"
	case p.awaiting(ctx, scope, userID) == nil:
		return ""
	case staff:
		return "the text for a special"
	}
	return "booking a name for a special"
}

// PublicCommands implements plugin.PublicCommander.
func (p *Plugin) PublicCommands() []plugin.PublicCommand {
	return []plugin.PublicCommand{
		{Name: "specials", Description: "Coming specials", InGroups: p.cmdPublicList},
		{Name: "booked", Description: "Who booked which name", InGroups: p.cmdBooked},
		{Name: "special", Description: "Request a special"},
		{Name: "names", Description: "Book a name for a special"},
	}
}

var reCommand = regexp.MustCompile(`(?s)^/([A-Za-z]+)(?:@\w+)?(?:\s+(.*))?$`)

// reAbout spots messages that may be a request for a special.
var reAbout = regexp.MustCompile(`(?i)\b(events?|specials?)\b`)

// HandlePrivate implements plugin.PrivateHandler.
func (p *Plugin) HandlePrivate(ctx context.Context, m *models.Message) bool {
	text := strings.TrimSpace(forms.Text(m))
	if m.From == nil || text == "" {
		return false
	}
	user := m.From.ID
	defer p.lock(user)()
	if strings.HasPrefix(text, "/") {
		return p.command(ctx, m, text)
	}
	if a := p.awaiting(ctx, scopeUser, user); a != nil {
		p.h.Show(ctx, m)
		p.nameTyped(ctx, m, a.N, text)
		return true
	}
	if d := p.draft(ctx, scopeUser, user); d != nil {
		p.h.Show(ctx, m)
		d.addPremium(premiumEmojis(m, d.Asked))
		p.answer(ctx, d, text)
		return true
	}
	if read(text, "", p.h.Now()).labels < 3 && p.bookingMessage(ctx, m, text) {
		return true
	}
	return p.offer(ctx, m, text)
}

const maxPick = 6 // names offered for one message

var (
	reBook   = regexp.MustCompile(`(?i)\b(?:book(?:ing)?|reserve|claim|dibs)\b`)
	reWant   = regexp.MustCompile(`(?i)\b(?:want|take|be|have|get|mine|for me|pick|choose)\b`)
	reUnsure = regexp.MustCompile(`(?i)\?|n['’]t\b|\b(?:how|why|when|who|what|if|not|dont|cant|cannot|cancel|remove|instead|or)\b`)
	reLink   = regexp.MustCompile(`(?i)\b(?:https?://|t\.me/)\S+`)
)

// bookingMessage spots an ordinary message that asks for a name, like "I book Robin for me". A clear one
// is booked, for others the names are offered as buttons. It uses no AI, and the message goes to the
// ticket either way, without a notification.
func (p *Plugin) bookingMessage(ctx context.Context, m *models.Message, text string) bool {
	text = reLink.ReplaceAllString(text, " ")
	book := reBook.MatchString(text)
	if !book && !reWant.MatchString(text) {
		return false
	}
	var open []*Special
	for _, s := range p.upcoming(ctx) {
		if ok, _ := s.bookable(p.h.Now()); ok {
			open = append(open, s)
		}
	}
	if len(open) == 0 {
		return false
	}
	type match struct {
		s *Special
		i int // in its list
	}
	var free []match
	var taken []string
	for _, s := range open {
		for _, i := range s.mentioned(text) {
			switch b := s.bookedBy(s.List[i]); {
			case b == nil:
				free = append(free, match{s, i})
			case b.UserID == m.From.ID:
				taken = append(taken, "<b>"+esc(b.Name)+"</b> is already yours.")
			default:
				taken = append(taken, "<b>"+esc(b.Name)+"</b> is already taken.")
			}
		}
	}
	if !book && len(free)+len(taken) == 0 {
		return false // "I want" something else
	}
	p.h.Relay(ctx, m)
	if len(free) == 1 && len(taken) == 0 && book && !reUnsure.MatchString(text) && free[0].s.booking(m.From.ID) == nil {
		s, name := free[0].s, free[0].s.List[free[0].i]
		player := strings.TrimSpace(m.From.FirstName + " " + m.From.LastName)
		if p.bookName(ctx, m.From.ID, player, s.N, name) == "" {
			return true
		}
	}
	reply := "🎭 You can book names with me."
	if len(taken) > 0 {
		reply += "\n" + strings.Join(taken, "\n")
	}
	var buttons []plugin.Button
	for _, f := range free[:min(len(free), maxPick)] {
		label := "🎭 Book " + f.s.List[f.i]
		if len(open) > 1 {
			label += " · " + short(f.s.Title, 25)
		}
		buttons = append(buttons, plugin.Button{Text: label, Style: plugin.Green, Data: fmt.Sprintf("pick:%d:%d", f.s.N, f.i), NewRow: true})
	}
	if len(free) > 0 {
		reply += "\nPress the button to book it. You can have one name per special, so it replaces the one you have."
	} else {
		for _, s := range open[:min(len(open), maxPick)] {
			buttons = append(buttons, plugin.Button{Text: "🎭 Names for " + short(s.Title, 35), Style: plugin.Blue, Data: fmt.Sprintf("book:%d", s.N), NewRow: true})
		}
	}
	p.send(ctx, m.From.ID, reply, buttons...)
	return true
}

func (p *Plugin) command(ctx context.Context, m *models.Message, text string) bool {
	c := reCommand.FindStringSubmatch(text)
	if c == nil {
		return false
	}
	user, args := m.From.ID, strings.TrimSpace(c[2])
	switch strings.ToLower(c[1]) {
	case "special", "event":
		p.h.Show(ctx, m)
		p.stopWaiting(ctx, scopeUser, user)
		if d := p.draft(ctx, scopeUser, user); d != nil {
			if args != "" {
				d.addPremium(premiumEmojis(m, d.Asked))
				p.answer(ctx, d, args)
			} else {
				p.askFor(ctx, d, d.Asked, "You're still filling in this one.")
			}
			return true
		}
		d := newDraft(scopeUser, m)
		d.addPremium(premiumEmojis(m, ""))
		p.begin(ctx, d, args)
	case "specials":
		p.h.Show(ctx, m)
		p.showList(ctx, user)
	case "names":
		p.h.Show(ctx, m)
		p.showNames(ctx, user)
	case "booked":
		p.h.Show(ctx, m)
		p.cmdBooked(ctx, &plugin.Call{Msg: m})
	case "cancel":
		d := p.draft(ctx, scopeUser, user)
		if d == nil && p.awaiting(ctx, scopeUser, user) == nil {
			return false
		}
		p.h.Show(ctx, m)
		p.stopWaiting(ctx, scopeUser, user)
		if d != nil {
			p.dropDraft(ctx, d)
		}
		p.send(ctx, user, "✖️ Cancelled, nothing was sent.")
	case "start":
		if args == "specials" {
			p.h.Show(ctx, m)
			p.showList(ctx, user)
			return true
		}
		n, err := strconv.Atoi(strings.TrimPrefix(args, "special-"))
		if err != nil || !strings.HasPrefix(args, "special-") {
			return false
		}
		p.h.Show(ctx, m)
		p.showSpecial(ctx, user, n)
	default:
		return false
	}
	return true
}

// send answers a player. Staff see it in the ticket.
func (p *Plugin) send(ctx context.Context, user int64, text string, buttons ...plugin.Button) {
	if _, err := p.h.Send(ctx, user, 0, text, buttons...); err != nil {
		p.h.Log().Info("send", "user", user, "err", err)
	}
}

// offer asks whether a message is a request for a special. The message goes to the ticket either way.
func (p *Plugin) offer(ctx context.Context, m *models.Message, text string) bool {
	now := p.h.Now()
	r := read(text, "", now)
	template, again := r.labels >= 3, plugin.Reprocessing(ctx)
	p.mu.Lock()
	last := offer{}
	had := p.load(ctx, offerKey(m.From.ID), &last)
	list, _ := listItems(text, false)
	switch {
	case had && last.Text != "" && list != nil && now.Sub(last.At) < listTime && !(template && again):
		// the names, sent right after the template
		last.Text += "\n" + text
		_ = p.save(ctx, offerKey(m.From.ID), last)
		p.mu.Unlock()
		return again // staff should hear that it was used
	case !template && (!reAbout.MatchString(text) || had && now.Sub(last.At) < offerTime && !again):
		p.mu.Unlock()
		return false
	}
	err := p.save(ctx, offerKey(m.From.ID), offer{Text: text, Premium: premiumEmojis(m, ""), At: now})
	p.mu.Unlock()
	if err != nil {
		return false
	}
	p.h.RelayToTeam(ctx, m)
	p.send(ctx, m.From.ID, "📅 I passed that on to the team. Do you want to request a special? I can fill in the form with what you wrote.",
		plugin.Button{Text: "📅 Yes, request a special", Style: plugin.Green, Data: "begin"}, plugin.Button{Text: "✖️ No", Data: "nooffer"})
	return true
}

// HandleCallback implements plugin.CallbackHandler.
func (p *Plugin) HandleCallback(ctx context.Context, c *plugin.Callback) string {
	defer p.lock(c.UserID)()
	action, arg, _ := strings.Cut(c.Data, ":")
	switch action {
	case "send", "change", "field", "stop", "skip", "use", "where", "guess", "help":
		return p.formPressed(ctx, c, action, arg)
	}
	first, second, _ := strings.Cut(arg, ":")
	n, _ := strconv.Atoi(first)
	if c.InSupportGroup {
		return p.staffPressed(ctx, c, action, n)
	}
	if !c.Private {
		return ""
	}
	switch action {
	case "begin", "nooffer":
		return p.offerPressed(ctx, c, action == "begin")
	case "show":
		p.showSpecial(ctx, c.UserID, n)
	case "taken":
		p.showTaken(ctx, c.UserID, n)
	case "book":
		return p.askName(ctx, c.UserID, n)
	case "pick":
		i, err := strconv.Atoi(second)
		s := p.special(ctx, n)
		if err != nil || s == nil || i < 0 || i >= len(s.List) {
			return "That list has changed. Open it again with /names."
		}
		return p.bookName(ctx, c.UserID, c.UserName, n, s.List[i])
	case "unbook":
		s, err := p.update(ctx, n, func(s *Special) error {
			if ok, why := s.bookable(p.h.Now()); !ok {
				return errors.New(why)
			}
			if !s.unbook(c.UserID) {
				return errors.New("You have no name booked.")
			}
			return nil
		})
		if err != nil {
			return plain(err.Error())
		}
		_ = p.h.Edit(ctx, c.ChatID, c.MessageID, "🎭 Your name for <b>"+esc(s.Title)+"</b> is free again.",
			plugin.Button{Text: "🎭 Book another name", Style: plugin.Blue, Data: fmt.Sprintf("book:%d", n)})
	}
	return ""
}

// plain turns HTML into the text for a notice.
func plain(text string) string { return html.UnescapeString(reTag.ReplaceAllString(text, "")) }

func (p *Plugin) offerPressed(ctx context.Context, c *plugin.Callback, yes bool) string {
	p.mu.Lock()
	o := offer{}
	found := p.load(ctx, offerKey(c.UserID), &o) && o.Text != ""
	if found {
		_ = p.save(ctx, offerKey(c.UserID), offer{At: o.At})
	}
	p.mu.Unlock()
	if !yes {
		_ = p.h.Edit(ctx, c.ChatID, c.MessageID, "👍 OK. You can always request one with /special.")
		return ""
	}
	if p.draft(ctx, scopeUser, c.UserID) != nil {
		return "You're already filling in a request."
	}
	_ = p.h.Edit(ctx, c.ChatID, c.MessageID, "📅 Here we go!")
	d := &draft{Scope: scopeUser, User: c.UserID, UserName: c.UserName, Skipped: map[string]bool{}}
	d.addPremium(o.Premium)
	p.begin(ctx, d, o.Text)
	return ""
}

// --- lists and names -----------------------------------------------------------------

func (p *Plugin) listText(ss []*Special) string {
	if len(ss) == 0 {
		return "📭 No specials are planned right now."
	}
	lines := []string{"📅 <b>Coming specials</b>"}
	for _, s := range ss {
		t, _ := s.start()
		line := "<b>" + esc(s.Title) + "</b>\n" + readerTime(t, "wDT") + " · " + readerTime(t, "r")
		if s.Mode != "" {
			line += "\n🎮 " + esc(s.Mode)
		}
		lines = append(lines, line)
	}
	return strings.Join(lines, "\n\n")
}

func (p *Plugin) showList(ctx context.Context, user int64) {
	ss := p.upcoming(ctx)
	ss = ss[:min(len(ss), 20)]
	var buttons []plugin.Button
	for _, s := range ss {
		buttons = append(buttons, plugin.Button{Text: "🔎 " + short(s.Title, 40), Data: fmt.Sprintf("show:%d", s.N), NewRow: true})
	}
	text := p.listText(ss)
	if len(ss) == 0 {
		text += " Request one with /special."
	}
	p.send(ctx, user, text, buttons...)
}

// cmdPublicList answers /specials in a group.
func (p *Plugin) cmdPublicList(ctx context.Context, c *plugin.Call) {
	ss := p.upcoming(ctx)
	ss = ss[:min(len(ss), 20)]
	var buttons []plugin.Button
	if p.h.BotUsername() != "" {
		buttons = []plugin.Button{{Text: "🎭 Details and names", Style: plugin.Blue, URL: p.link("specials")}}
	}
	if _, err := p.h.Send(ctx, c.Msg.Chat.ID, threadOf(c.Msg), p.listText(ss), buttons...); err != nil {
		p.h.Log().Info("list in group", "err", err)
	}
}

// cmdBooked answers /booked, in a group for when the game starts: the booked names of the special that
// starts now, just started, or comes next, and the ones on its list that are still free. Players are written without a link, so nobody is pinged.
func (p *Plugin) cmdBooked(ctx context.Context, c *plugin.Call) {
	now := p.h.Now()
	var s *Special
	var nearest time.Duration
	for _, o := range p.upcoming(ctx) {
		t, _ := o.start()
		if away := t.Sub(now).Abs(); o.hasNames() && (s == nil || away < nearest) {
			s, nearest = o, away
		}
	}
	var lines []string
	switch {
	case s == nil:
		lines = []string{"There's no special with names to book right now."}
	case len(s.Booked) == 0:
		lines = []string{"Nobody has booked a name for " + title(s) + " yet."}
	default:
		lines = []string{"🎭 Names for " + title(s)}
		for _, b := range s.Booked {
			lines = append(lines, "• <b>"+esc(b.Name)+"</b>: "+esc(strings.TrimPrefix(b.Player, "@")))
		}
	}
	if s != nil {
		lines = append(lines, s.freeLines()...)
	}
	for len(lines) > 0 { // a long list takes more than one message
		k := min(len(lines), 40)
		if _, err := p.h.Send(ctx, c.Msg.Chat.ID, threadOf(c.Msg), strings.Join(lines[:k], "\n")); err != nil {
			p.h.Log().Info("booked names in group", "err", err)
			return
		}
		lines = lines[k:]
	}
}

// findUpcoming returns an approved special that is still on, or tells the player it isn't.
func (p *Plugin) findUpcoming(ctx context.Context, user int64, n int) *Special {
	s := p.special(ctx, n)
	if s == nil || !s.upcoming(p.h.Now()) {
		p.send(ctx, user, "That special isn't on any more. /specials shows what's coming.")
		return nil
	}
	return s
}

func (p *Plugin) showSpecial(ctx context.Context, user int64, n int) {
	s := p.findUpcoming(ctx, user, n)
	if s == nil {
		return
	}
	text := s.post("", true)
	var buttons []plugin.Button
	if s.hasNames() {
		id := strconv.Itoa(n)
		if ok, why := s.bookable(p.h.Now()); !ok {
			text += "\n\n" + why
		} else if b := s.booking(user); b != nil {
			text += "\n\n🎭 Your name: <b>" + esc(b.Name) + "</b>"
			buttons = []plugin.Button{{Text: "✏️ Change my name", Style: plugin.Blue, Data: "book:" + id}, {Text: "✖️ Cancel my name", Style: plugin.Red, Data: "unbook:" + id}}
		} else {
			buttons = []plugin.Button{{Text: "🎭 Book a name", Style: plugin.Blue, Data: "book:" + id}}
		}
		buttons = append(buttons, plugin.Button{Text: "📋 Names taken", Data: "taken:" + id, NewRow: true})
	}
	p.send(ctx, user, text, buttons...)
}

// showNames goes straight to the names: of the only special that has them, or a choice of specials.
func (p *Plugin) showNames(ctx context.Context, user int64) {
	var ss []*Special
	for _, s := range p.upcoming(ctx) {
		if s.hasNames() {
			ss = append(ss, s)
		}
	}
	switch len(ss) {
	case 0:
		p.send(ctx, user, "🎭 No coming special has names to book. /specials shows what's coming.")
	case 1:
		p.showTaken(ctx, user, ss[0].N)
	default:
		var buttons []plugin.Button
		for _, s := range ss[:min(len(ss), 20)] {
			buttons = append(buttons, plugin.Button{Text: short(s.Title, 40), Data: fmt.Sprintf("taken:%d", s.N), NewRow: true})
		}
		p.send(ctx, user, "🎭 For which special?", buttons...)
	}
}

// showTaken lists the booked names, without who booked them.
func (p *Plugin) showTaken(ctx context.Context, user int64, n int) {
	s := p.findUpcoming(ctx, user, n)
	if s == nil {
		return
	}
	if !s.hasNames() {
		p.send(ctx, user, "This special has no names to book.")
		return
	}
	lines := []string{"🎭 <b>" + esc(s.Title) + "</b>"}
	if s.Names != "" {
		lines = append(lines, "Names: "+esc(s.Names))
	}
	if len(s.Booked) == 0 {
		lines = append(lines, "", "Nobody has booked a name yet.")
	} else {
		lines = append(lines, "", "Taken:")
	}
	for i, b := range s.Booked {
		if i == 100 {
			lines = append(lines, fmt.Sprintf("and %d more", len(s.Booked)-i))
			break
		}
		line := "• " + esc(b.Name)
		if b.UserID == user {
			line += " (you)"
		}
		lines = append(lines, line)
	}
	var buttons []plugin.Button
	if ok, why := s.bookable(p.h.Now()); !ok {
		lines = append(lines, "", why)
	} else {
		label := "🎭 Book a name"
		if s.booking(user) != nil {
			label = "✏️ Change my name"
			buttons = append(buttons, plugin.Button{Text: "✖️ Cancel my name", Style: plugin.Red, Data: fmt.Sprintf("unbook:%d", n)})
		}
		buttons = append(buttons, plugin.Button{Text: label, Style: plugin.Blue, Data: fmt.Sprintf("book:%d", n)})
	}
	p.send(ctx, user, strings.Join(lines, "\n"), buttons...)
}

// askName asks which name a player wants, with a button for every free name if there's a list.
func (p *Plugin) askName(ctx context.Context, user int64, n int) string {
	s := p.special(ctx, n)
	if s == nil {
		return "That special is gone."
	}
	if ok, why := s.bookable(p.h.Now()); !ok {
		return plain(why)
	}
	var text string
	var buttons []plugin.Button
	names, at := s.free()
	switch {
	case len(s.List) > 0 && len(names) == 0:
		return "All names are taken."
	case len(s.List) > 0:
		text = "🎭 Which name do you want for <b>" + esc(s.Title) + "</b>? These are free:"
		for i, name := range names {
			buttons = append(buttons, plugin.Button{Text: name, Data: fmt.Sprintf("pick:%d:%d", n, at[i]), NewRow: i%3 == 0})
		}
	case strings.Contains(s.Names, slot):
		text = "🎭 Send me your part of <b>" + esc(s.Names) + "</b> for " + esc(s.Title) + "."
	default:
		text = "🎭 Send me the name you want for <b>" + esc(s.Title) + "</b>. Theme: " + esc(s.Names)
	}
	p.mu.Lock()
	err := p.save(ctx, awaitKey(scopeUser, user), await{N: n, At: p.h.Now()})
	p.mu.Unlock()
	if err != nil {
		return "Something went wrong, please try again."
	}
	p.send(ctx, user, text, append(buttons, plugin.Button{Text: "✖️ Never mind", Data: "stop:0", NewRow: true})...)
	return ""
}

// nameTyped books the name a player typed.
func (p *Plugin) nameTyped(ctx context.Context, m *models.Message, n int, text string) {
	if p.reader != nil && len(strings.Fields(text)) > 3 { // "can i be krissy's apple please"
		s := p.special(ctx, n)
		theme := ""
		if s != nil {
			theme = s.Names
		}
		found, err := p.reader.Read(ctx, extract.Request{Form: "A player books a name for an event game.", Asked: "name",
			Fields: []extract.Field{{Name: "name", Desc: "the name they want, exactly as they write it"}},
			Known:  map[string]string{"theme of the names": theme}, Now: p.h.Now(), Text: text})
		if err == nil && found["name"] != "" && strings.Contains(key(text), key(found["name"])) {
			text = found["name"]
		}
	}
	name := strings.TrimSpace(m.From.FirstName + " " + m.From.LastName)
	if problem := p.bookName(ctx, m.From.ID, name, n, text); problem != "" {
		p.send(ctx, m.From.ID, "🤔 "+esc(problem), plugin.Button{Text: "📋 Names taken", Data: fmt.Sprintf("taken:%d", n)},
			plugin.Button{Text: "✖️ Never mind", Data: "stop:0"})
	}
}

// bookName books a name and tells the player. It returns why not, as plain text.
func (p *Plugin) bookName(ctx context.Context, user int64, player string, n int, typed string) string {
	name := ""
	s, err := p.update(ctx, n, func(s *Special) error {
		if ok, why := s.bookable(p.h.Now()); !ok {
			return errors.New(why)
		}
		var err error
		name, err = s.book(user, player, typed)
		return err
	})
	if err != nil {
		return plain(err.Error())
	}
	p.stopWaiting(ctx, scopeUser, user)
	id := strconv.Itoa(n)
	p.send(ctx, user, "✅ <b>"+esc(name)+"</b> is yours for <b>"+esc(s.Title)+"</b>. Change your Telegram name to it before you join.",
		plugin.Button{Text: "✏️ Change my name", Style: plugin.Blue, Data: "book:" + id}, plugin.Button{Text: "✖️ Cancel my name", Style: plugin.Red, Data: "unbook:" + id},
		plugin.Button{Text: "📋 Names taken", Data: "taken:" + id, NewRow: true})
	return ""
}
