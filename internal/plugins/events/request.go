package events

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/go-telegram/bot/models"

	"github.com/dllz/bww-admin-helper-bot/internal/extract"
	"github.com/dllz/bww-admin-helper-bot/internal/plugin"
)

// The form for a special. It asks for one field at a time, but takes everything a message has.

const (
	draftPrefix = "draft:" // draft:<scope>:<user id>
	scopeUser   = "p"      // in the player's private chat
	scopeStaff  = "g"      // in the support group

	draftTime = time.Hour
	maxReads  = 12 // messages the model reads per form, so one person can't use up the day's requests
	maxMisses = 2  // failed tries on a question before the bot offers the team's help
	review    = "review"
)

// draft is a form someone is filling in.
type draft struct {
	Details
	ID       int64           `json:"id"` // in its buttons, so those of an older form do nothing
	Scope    string          `json:"scope"`
	User     int64           `json:"user"`
	UserName string          `json:"user_name"`
	Chat     int64           `json:"chat,omitempty"` // where it's filled in
	Thread   int             `json:"thread,omitempty"`
	Asked    string          `json:"asked,omitempty"`   // a field, or review
	Skipped  map[string]bool `json:"skipped,omitempty"` // optional fields left empty on purpose
	Misses   int             `json:"misses,omitempty"`
	Doubt    string          `json:"doubt,omitempty"`      // what the model finds wrong with the names
	ListSent bool            `json:"list_asked,omitempty"` // the model already made us ask for a list once
	Reads    int             `json:"reads,omitempty"`      // messages the model read for this form
	At       time.Time       `json:"at"`
}

func newDraft(scope string, m *models.Message) *draft {
	return &draft{Scope: scope, User: m.From.ID, UserName: strings.TrimSpace(m.From.FirstName + " " + m.From.LastName),
		Chat: m.Chat.ID, Thread: threadOf(m), Skipped: map[string]bool{}}
}

func (d *draft) staff() bool { return d.Scope == scopeStaff }

func draftKey(scope string, user int64) string {
	return fmt.Sprintf("%s%s:%d", draftPrefix, scope, user)
}

// steps are the questions, in order.
func (d *draft) steps() []string {
	s := []string{fTitle, fDate, fTime, fZone, fMode, fLanguage, fDisabled, fWhere, fNotes, fNames}
	if d.staff() {
		s = append(s, fText)
	}
	return s
}

func (d *draft) next() string {
	for _, f := range d.steps() {
		if !d.filled(f) && !d.Skipped[f] {
			return f
		}
	}
	return review
}

var fieldNames = map[string]string{fTitle: "title", fDate: "date", fTime: "time", fZone: "time zone", fMode: "mode", fLanguage: "language",
	fDisabled: "disabled roles", fWhere: "where", fNotes: "side notes", fNames: "names", fText: "text for the channel"}

var questions = map[string]string{
	fTitle:    "📅 What's the <b>title</b> of the special? For example <code>Krissy 2k games special</code>.",
	fDate:     "📅 Which <b>date</b>? For example <code>24 November</code>.",
	fTime:     "🕙 What <b>time</b> does it start, and in which time zone? For example <code>12pm GMT</code> or <code>10pm IST</code>.",
	fZone:     "🌍 Which <b>time zone</b> is that in? Pick one or type it.",
	fMode:     "🎮 Which <b>game mode</b>? For example <code>chaos</code>.",
	fLanguage: "🧸 Which <b>language</b>? For example <code>regular</code> or <code>secret amnesia</code>.",
	fDisabled: "🚫 Which <b>roles are disabled</b>? For example <code>thief, tanner</code>.",
	fWhere:    "📍 <b>Where</b> is it played?",
	fNotes:    "📝 Any <b>side notes</b> for the players?",
	fNames: "🎭 <b>Which names can players book?</b> Each player gets one. Send me one of these:\n" +
		"• the names to choose from, one per line (at least 3)\n• a pattern, like <code>Krissy's ...</code>\n• a theme, like <code>any movie villain</code>",
	fText: "📝 Any <b>text of your own</b> to put above the channel post?",
}

func (p *Plugin) draft(ctx context.Context, scope string, user int64) *draft {
	p.mu.Lock()
	defer p.mu.Unlock()
	d := &draft{}
	if !p.load(ctx, draftKey(scope, user), d) || p.h.Now().Sub(d.At) > draftTime {
		return nil
	}
	if d.Skipped == nil {
		d.Skipped = map[string]bool{}
	}
	return d
}

func (p *Plugin) saveDraft(ctx context.Context, d *draft) error {
	d.At = p.h.Now()
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.save(ctx, draftKey(d.Scope, d.User), d)
}

func (p *Plugin) dropDraft(ctx context.Context, d *draft) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.drop(ctx, draftKey(d.Scope, d.User))
}

// expireDrafts closes forms nobody answers any more and says so.
func (p *Plugin) expireDrafts(ctx context.Context) {
	p.mu.Lock()
	m, err := p.h.Data().List(ctx, draftPrefix)
	p.mu.Unlock()
	if err != nil {
		p.h.Log().Error("list drafts", "err", err)
		return
	}
	for k := range m {
		scope, user, _ := strings.Cut(strings.TrimPrefix(k, draftPrefix), ":")
		id, _ := strconv.ParseInt(user, 10, 64)
		p.expireDraft(ctx, scope, id)
	}
}

func (p *Plugin) expireDraft(ctx context.Context, scope string, user int64) {
	d := &draft{}
	p.mu.Lock()
	old := p.load(ctx, draftKey(scope, user), d) && p.h.Now().Sub(d.At) > draftTime
	if old {
		p.drop(ctx, draftKey(scope, user))
	}
	p.mu.Unlock()
	if old {
		cmd := "/special"
		if d.staff() {
			cmd = "/newspecial"
		}
		p.say(ctx, d, "⌛ I closed the form for your special because I didn't hear back. Send "+cmd+" to start again.")
	}
}

// say sends a message where the form is being filled in.
func (p *Plugin) say(ctx context.Context, d *draft, text string, buttons ...plugin.Button) {
	chat := d.User
	if d.staff() {
		chat = d.Chat
		if d.UserName != "" {
			text = person(d.User, d.UserName) + ", " + text
		}
	}
	if _, err := p.h.Send(ctx, chat, d.Thread, text, buttons...); err != nil {
		p.h.Log().Info("form message", "user", d.User, "err", err)
	}
}

// begin opens a form, with whatever text already says about the special.
func (p *Plugin) begin(ctx context.Context, d *draft, text string) {
	d.ID = p.h.Now().UnixMilli()
	intro := "Let's plan a special! You can answer my questions one by one, or send everything in one message in your own words."
	if p.reader != nil {
		intro += "\n<i>An AI service (Groq) reads what you type in this form, without your name.</i>"
	}
	p.say(ctx, d, intro)
	if text = strings.TrimSpace(text); text != "" {
		p.answer(ctx, d, text)
		return
	}
	p.ask(ctx, d, "")
}

// understand finds fields in a message: with the rules if they explain all of it, else with the model.
func (p *Plugin) understand(ctx context.Context, d *draft, text string) map[string]string {
	asked := d.Asked
	if asked == review {
		asked = ""
	}
	r := read(text, asked, p.h.Now())
	check := r.certain && d.vagueNames(r.found)
	if r.certain && !check || p.reader == nil || d.Reads >= maxReads {
		return r.found
	}
	d.Reads++
	known := map[string]string{fTitle: d.Title, fDate: d.Date, fTime: d.Clock, fZone: d.Zone, fMode: d.Mode, fLanguage: d.Language,
		fDisabled: d.Disabled, fWhere: d.Where, fNames: d.Names, fNotes: d.Notes}
	for f, v := range known {
		if v == "" {
			delete(known, f)
		}
	}
	waiting := func() { p.say(ctx, d, "⏳ One moment, I'm still reading that.") }
	found, err := p.reader.Read(ctx, extract.Request{Waiting: waiting, Form: formAbout, Fields: modelFields(d.staff()), Known: known, Asked: asked,
		Now: p.h.Now(), Text: text})
	if err != nil {
		if !errors.Is(err, extract.ErrPaused) {
			p.h.Log().Warn("read special", "err", err)
		}
		return r.found
	}
	if check { // the rules understood it all, only the model's opinion on the names is new
		r.found[fDoubt] = found[fDoubt]
		return r.found
	}
	if r.labels > 0 { // what they labelled themselves is right
		for f, v := range r.found {
			found[f] = v
		}
	}
	if list := r.found[fNames]; strings.Contains(list, "\n") {
		found[fNames] = list
	}
	return found
}

// vagueNames reports whether a message only describes the names while the side notes say something about
// them too, so it's worth checking that the two agree.
func (d *draft) vagueNames(found map[string]string) bool {
	notes := d.Notes
	if n, ok := found[fNotes]; ok {
		notes = n
	}
	var t Details
	return found[fNames] != "" && !reNo.MatchString(found[fNames]) && reAboutName.MatchString(notes) &&
		t.setNames(found[fNames]) == nil && t.isTheme()
}

// answer handles a message for the form.
func (p *Plugin) answer(ctx context.Context, d *draft, text string) {
	d.keepEmojis(text)
	found := p.understand(ctx, d, text)
	var got, problems []string
	for _, f := range append(d.steps(), fWhen) {
		value, ok := found[f]
		if !ok || value == "" && f != d.Asked {
			continue
		}
		if f == fZone && scan(found[fTime], p.h.Now(), true).zone != "" {
			continue // it came with the time
		}
		if err := d.set(f, value, p.h.Now()); err != nil {
			problems = append(problems, err.Error())
			continue
		}
		if f == fWhen {
			got = append(got, "date and time")
			continue
		}
		if f == fNames || f == fNotes {
			d.Doubt = ""
		}
		if f == fNames && d.isTheme() {
			d.Doubt = found[fDoubt]
			if d.Doubt == "list" && !d.ListSent { // ask once; if they insist, the preview mentions it
				d.clear(fNames)
				d.Doubt, d.ListSent = "", true
				problems = append(problems, errNoList.Error())
				continue
			}
		}
		d.Skipped[f] = !d.filled(f)
		if f != d.Asked {
			got = append(got, fieldNames[f])
		}
	}
	note := ""
	if len(got) > 0 {
		note = "👍 Got the " + strings.Join(got, ", ") + "."
	}
	if t, ok := d.start(); ok && !p.h.Now().Before(t) {
		problems = append(problems, "That moment has already passed. When is it?")
		d.Date = ""
	}
	if len(problems) > 0 {
		note = strings.TrimSpace(note + "\n🤔 " + strings.Join(problems, "\n🤔 "))
	}
	answered := d.Asked == "" || d.Asked == review || d.filled(d.Asked) || d.Skipped[d.Asked]
	switch {
	case len(problems) > 0 || !answered && len(got) == 0 || d.Asked == review && len(got) == 0:
		d.Misses++
		if note == "" {
			note = "🤔 I couldn't find that in your message."
		}
	default:
		d.Misses = 0
	}
	p.ask(ctx, d, note)
}

// ask sends the next question, or the preview once nothing is missing.
func (p *Plugin) ask(ctx context.Context, d *draft, note string) {
	d.Asked = d.next()
	p.askFor(ctx, d, d.Asked, note)
}

func (p *Plugin) askFor(ctx context.Context, d *draft, field, note string) {
	d.Asked = field
	if p.saveDraft(ctx, d) != nil {
		p.say(ctx, d, "⚠️ Something went wrong, please try again.")
		return
	}
	if note != "" {
		note += "\n\n"
	}
	id := strconv.FormatInt(d.ID, 10)
	if field == review {
		p.say(ctx, d, note+p.preview(d, p.settings(ctx).ChannelAs), plugin.Button{Text: "✅ Send for approval", Style: plugin.Green, Data: "send:" + id},
			plugin.Button{Text: "✏️ Change something", Style: plugin.Blue, Data: "change:" + id}, plugin.Button{Text: "✖️ Cancel", Style: plugin.Red, Data: "stop:" + id, NewRow: true})
		return
	}
	var buttons []plugin.Button
	switch field {
	case fZone:
		for i, z := range []string{"GMT 0", "GMT+1", "GMT+2", "GMT+3", "IST"} {
			buttons = append(buttons, plugin.Button{Text: z, Data: "use:" + id + ":" + z, NewRow: i == 3})
		}
	case fWhere:
		if w := p.settings(ctx).Where; w != "" {
			buttons = append(buttons, plugin.Button{Text: short(w, 40), Data: "where:" + id})
		}
	case fNames:
		if g := guessNames(d.Notes); g != "" {
			buttons = append(buttons, plugin.Button{Text: "🎭 " + short(g, 40), Style: plugin.Green, Data: "guess:" + id})
		}
		buttons = append(buttons, plugin.Button{Text: "No names to book", Data: "skip:" + id + ":" + field})
	}
	if !required[field] && field != fNames {
		buttons = append(buttons, plugin.Button{Text: "⏭ Skip", Data: "skip:" + id + ":" + field})
	}
	buttons = append(buttons, plugin.Button{Text: "✖️ Cancel", Style: plugin.Red, Data: "stop:" + id, NewRow: true})
	if d.Misses >= maxMisses && !d.staff() {
		buttons = append(buttons, plugin.Button{Text: "🙋 Ask the team", Style: plugin.Blue, Data: "help:" + id})
	}
	question := questions[field]
	if field == fNames {
		question = d.namesQuestion()
	}
	p.say(ctx, d, note+question, buttons...)
}

// namesQuestion asks for the names, and shows what the side notes already say about them.
func (d *draft) namesQuestion() string {
	if !reAboutName.MatchString(d.Notes) {
		return questions[fNames]
	}
	saved := "\n\n📝 Your side notes are saved: <i>" + esc(short(d.Notes, 200)) + "</i>\n"
	if reNoList.MatchString(d.Notes) {
		return "🎭 <b>Which names can players book?</b>" + saved +
			"They mention a list, but I don't have the names yet. <b>Send me just the names</b>, one per line (at least 3)."
	}
	return questions[fNames] + saved + "You don't have to send those again."
}

// doubts says what looks wrong with the names, or "". It never stops anyone from sending the form.
func (d *draft) doubts() string {
	if !d.isTheme() {
		return ""
	}
	switch d.Doubt {
	case "list":
		return "\n\n⚠️ The names seem to come from a list that I don't have. Without it, players can book any name."
	case "mismatch":
		return "\n\n⚠️ The names and the side notes don't seem to say the same. Is that right?"
	case "unclear":
		return "\n\n⚠️ Players may not understand which names fit. Maybe describe them a bit more, or send a list."
	}
	return ""
}

// whenPosted says where and when the special is announced once someone presses the button.
func (p *Plugin) whenPosted(d *Details, channel, button string) string {
	s := "📢 <b>" + button + "</b> "
	if button == "Approve" {
		s += "posts it"
	} else {
		s += "asks the team to approve it. After that it's posted"
	}
	if channel == "" {
		return s + " in the channel, once one is set."
	}
	s += " in <b>" + esc(channel) + "</b>"
	if t, ok := d.start(); ok && p.h.Now().Before(t.Add(-announceBefore)) {
		return s + " a week before it starts, " + readerTime(t.Add(-announceBefore), "wDT") + "."
	}
	return s + " right away."
}

func (p *Plugin) preview(d *draft, channel string) string {
	text := "👀 <b>This is what I have:</b>\n\n"
	if d.Text != "" {
		text += d.rich(fText, d.Text) + "\n\n"
	}
	text += d.post("", true)
	if !d.hasNames() {
		text += "\n\n🎭 No names to book"
	}
	return text + d.doubts() + "\n\n" + p.whenPosted(&d.Details, channel, "Send for approval") + "\n\nCheck “Your time” especially. Is it all right? You can also just type what should be different."
}

// formPressed handles the form's buttons. Data is <action>:<draft id>[:<value>].
func (p *Plugin) formPressed(ctx context.Context, c *plugin.Callback, action, arg string) string {
	scope := scopeUser
	if c.InSupportGroup {
		scope = scopeStaff
	}
	id, value, _ := strings.Cut(arg, ":")
	if action == "stop" && id == "0" { // stop waiting for a name or text
		if p.awaiting(ctx, scope, c.UserID) == nil {
			return "Nothing to cancel."
		}
		p.stopWaiting(ctx, scope, c.UserID)
		_ = p.h.Edit(ctx, c.ChatID, c.MessageID, "👍 Never mind then.")
		return ""
	}
	d := p.draft(ctx, scope, c.UserID)
	if d == nil || strconv.FormatInt(d.ID, 10) != id {
		return "This form is closed, or someone else's."
	}
	choose := func(field, value, shown string) string {
		if d.Asked != field {
			return "You already answered this one."
		}
		if err := d.set(field, value, p.h.Now()); err != nil {
			return plain(err.Error())
		}
		d.Skipped[field], d.Misses = !d.filled(field), 0
		_ = p.h.Edit(ctx, c.ChatID, c.MessageID, "👍 "+esc(strings.ToUpper(fieldNames[field][:1])+fieldNames[field][1:]+": "+shown))
		p.ask(ctx, d, "")
		return ""
	}
	switch action {
	case "use":
		return choose(fZone, value, value)
	case "where":
		w := p.settings(ctx).Where
		return choose(fWhere, w, w)
	case "guess":
		g := guessNames(d.Notes)
		return choose(fNames, g, g)
	case "skip":
		if required[value] || fieldNames[value] == "" {
			return ""
		}
		shown := "skipped"
		if value == fNames {
			shown = "no change"
		}
		return choose(value, "none", shown)
	case "stop":
		p.dropDraft(ctx, d)
		_ = p.h.Edit(ctx, c.ChatID, c.MessageID, "✖️ Cancelled, nothing was sent.")
	case "help":
		p.askTeam(ctx, d)
		_ = p.h.Edit(ctx, c.ChatID, c.MessageID, "🙋 I asked the team to help you. Your answers so far are kept for an hour, so you can also continue here: "+
			questions[d.Asked])
		return "The team knows"
	case "change":
		var buttons []plugin.Button
		for i, f := range d.steps() {
			if f != fZone {
				buttons = append(buttons, plugin.Button{Text: fieldNames[f], Data: "field:" + id + ":" + f, NewRow: i%3 == 0})
			}
		}
		p.say(ctx, d, "✏️ What should be different? Pick it, or just type the change.", buttons...)
	case "field":
		if fieldNames[value] == "" {
			return ""
		}
		p.askFor(ctx, d, value, "")
	case "send":
		return p.submit(ctx, c, d)
	}
	return ""
}

func (p *Plugin) submit(ctx context.Context, c *plugin.Callback, d *draft) string {
	if d.next() != review {
		p.ask(ctx, d, "")
		return "Something is still missing."
	}
	if t, _ := d.start(); !p.h.Now().Before(t) {
		p.askFor(ctx, d, fDate, "🤔 That moment has already passed.")
		return ""
	}
	s, err := p.create(ctx, d)
	if err != nil {
		return err.Error()
	}
	p.dropDraft(ctx, d)
	p.wakeUp()
	text := "✅ Sent to the team as special #" + strconv.Itoa(s.N) + ". I'll tell you when it's approved.\n\n"
	if d.staff() {
		text = "✅ Special #" + strconv.Itoa(s.N) + " is up for approval in the specials topic.\n\n"
	}
	_ = p.h.Edit(ctx, c.ChatID, c.MessageID, text+s.post("", true))
	return "Sent"
}

// askTeam tells staff someone is stuck in the form.
func (p *Plugin) askTeam(ctx context.Context, d *draft) {
	have := []string{}
	for _, f := range d.steps() {
		if d.filled(f) {
			have = append(have, fieldNames[f])
		}
	}
	text := fmt.Sprintf("🙋 %s (<code>%d</code>) needs help requesting a special. They're stuck at: <b>%s</b>.", person(d.User, d.UserName), d.User, fieldNames[d.Asked])
	if len(have) > 0 {
		text += "\nFilled in: " + strings.Join(have, ", ")
	}
	if t, err := p.h.TicketByUser(ctx, d.User); err == nil && t != nil && t.ThreadID != 0 {
		if p.h.Post(ctx, t.ThreadID, text) == nil {
			return
		}
	}
	if _, err := p.sendTopic(ctx, text); err != nil {
		p.h.Log().Warn("ask the team", "err", err)
	}
}
