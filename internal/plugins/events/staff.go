package events

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/go-telegram/bot/models"

	"github.com/dllz/bww-admin-helper-bot/internal/forms"
	"github.com/dllz/bww-admin-helper-bot/internal/plugin"
)

// Commands implements plugin.Plugin.
func (p *Plugin) Commands() []plugin.Command {
	const words = "event events specials game night "
	return []plugin.Command{
		{Name: "newspecial", Description: "Plan a special (it still needs approval)", AdminOnly: true,
			Keywords: words + "create add start request plan announce",
			Help:     "/newspecial [details]: plan a special. I ask for what's missing, then it goes up for approval", Handle: p.cmdNew},
		{Name: "specials", Description: "Coming specials and open requests",
			Keywords: words + "list upcoming cancel pending overview",
			Help:     "/specials: coming specials and open requests, with buttons to cancel one", Handle: p.cmdList},
		{Name: "editspecial", Description: "Change a special", AdminOnly: true, Confirm: true,
			Keywords: words + "fix update edit date time names text announcement",
			Help: "/editspecial &lt;number&gt; &lt;field&gt; &lt;value&gt;: change a special, also after it's posted, e.g. " +
				"/editspecial 3 time 6pm GMT. Fields: title, date, time, mode, language, disabled, where, notes, names, text (yours, above the channel post). /editspecial 3 emojis, with a message pasted below it, takes over its emojis", Handle: p.cmdEdit},
		{Name: "specialtext", Description: "The /extra #special text with all coming specials",
			Keywords: words + "extra enforcer copy message",
			Help:     "/specialtext: the /extra #special text with all coming specials, to copy to the group", Handle: p.cmdText},
		{Name: "specialnames", Description: "Who booked which name for a special", Confirm: true,
			Keywords: words + "booked claimed taken list players",
			Help:     "/specialnames &lt;number&gt;: who booked which name", Handle: p.cmdNames},
		{Name: "removename", Description: "Remove a booked name from a special", AdminOnly: true, Confirm: true,
			Keywords: words + "delete unbook free",
			Help:     "/removename &lt;number&gt; &lt;name&gt;: free a booked name again", Handle: p.cmdRemoveName},
		{Name: "setspecials", Description: "Set the channel, group and topic for specials", AdminOnly: true, Confirm: true,
			Keywords: words + "configure channel group topic",
			Help: "/setspecials: pick the channel for specials. /setspecials group @yourgroup is suggested for “Where”, " +
				"and /setspecials here in a topic makes it the one for requests", Handle: p.cmdSet},
	}
}

func title(s *Special) string { return fmt.Sprintf("#%d <b>%s</b>", s.N, esc(s.Title)) }

// requestPost is the post staff approve a special with. It keeps showing what became of it.
// channel is the name of the channel it goes to, or "" if there is none yet.
func (p *Plugin) requestPost(s *Special, channel string) (string, []plugin.Button) {
	n := strconv.Itoa(s.N)
	approve, reject := plugin.Button{Text: "✅ Approve", Style: plugin.Green, Data: "ok:" + n}, plugin.Button{Text: "❌ Reject", Style: plugin.Red, Data: "no:" + n}
	if channel != "" { // approving is what gets it posted
		approve.Text, reject.NewRow = "✅ Approve for "+short(channel, 30), true
	}
	text := plugin.Button{Text: "📝 Add text", Style: plugin.Blue, Data: "text:" + n}
	cancel := plugin.Button{Text: "❌ Cancel special", Style: plugin.Red, Data: "cancel:" + n, NewRow: true}
	var head string
	var buttons []plugin.Button
	switch s.State {
	case statePending:
		head = "📅 <b>New special #" + n + "</b>, waiting for approval"
		head += "\n" + p.whenPosted(&s.Details, channel, "Approve")
		text.NewRow = channel == ""
		buttons = []plugin.Button{approve, reject, text}
	case stateApproved:
		head = "✅ <b>Special #" + n + "</b>, approved by " + esc(s.DecidedBy)
		buttons = []plugin.Button{text, cancel}
	case stateRejected:
		head = "❌ <b>Special #" + n + "</b>, rejected by " + esc(s.DecidedBy)
		approve.Text = "↩️ Approve after all"
		buttons = []plugin.Button{approve}
	default:
		head = "🚫 <b>Special #" + n + "</b>, cancelled by " + esc(s.DecidedBy)
	}
	out := head + "\nRequested by " + person(s.By, s.ByName) + "\n\n"
	if s.Text != "" {
		out += "<b>Text above the channel post:</b>\n" + s.rich(fText, s.Text) + "\n\n"
	}
	out += s.post("", true)
	switch {
	case s.State == stateRejected || s.State == stateCancelled:
		return out, buttons
	case !s.hasNames():
		out += "\n\n🎭 No names to book"
	}
	return out + "\n\n✏️ Something wrong? <code>/editspecial " + n + " time 6pm GMT</code>", buttons
}

// thread is the topic a message is in (0 for General).
func threadOf(m *models.Message) int {
	if m.IsTopicMessage {
		return m.MessageThreadID
	}
	return 0
}

func (p *Plugin) cmdNew(ctx context.Context, c *plugin.Call) {
	switch {
	case c.Ticket != nil:
		p.h.Reply(ctx, c.Msg, "Use /newspecial in General: what you type here goes to the player.")
		return
	case c.Msg.From == nil || c.Msg.SenderChat != nil:
		p.h.Reply(ctx, c.Msg, "I can't tell who you are while you're anonymous. Turn that off for a moment, or ask someone else to do it.")
		return
	}
	p.newStaffForm(ctx, c.Msg, c.Args)
}

// newStaffForm starts a form for the sender of m, with what text says about the special.
func (p *Plugin) newStaffForm(ctx context.Context, m *models.Message, text string) {
	defer p.lock(m.From.ID)()
	d := newDraft(scopeStaff, m)
	d.addPremium(premiumEmojis(m, ""))
	p.begin(ctx, d, text)
}

// ProcessStaff implements plugin.StaffProcessor: a colleague's message about a special starts the form.
func (p *Plugin) ProcessStaff(ctx context.Context, m *models.Message) bool {
	text := strings.TrimSpace(forms.Text(m))
	if m.From == nil || text == "" {
		return false
	}
	if strings.HasPrefix(text, "/") { // only the commands for this form, and those only start it
		c := reCommand.FindStringSubmatch(text)
		if c == nil {
			return false
		}
		switch strings.ToLower(c[1]) {
		case "newspecial", "special", "event":
			text = c[2]
		default:
			return false
		}
	} else if len(read(text, "", p.h.Now()).found) == 0 && !reAbout.MatchString(text) {
		return false
	}
	p.newStaffForm(ctx, m, text)
	return true
}

func (p *Plugin) cmdList(ctx context.Context, c *plugin.Call) {
	now := p.h.Now()
	list := p.specials(ctx, func(s *Special) bool {
		t, _ := s.start()
		return s.upcoming(now) || s.State == statePending && now.Before(t)
	})
	if len(list) == 0 {
		p.h.Reply(ctx, c.Msg, "📭 No specials are coming up. Plan one with /newspecial.")
		return
	}
	lines := []string{"📅 <b>Specials</b>"}
	var buttons []plugin.Button
	for i, s := range list {
		t, _ := s.start()
		status := "✅ approved, posted in the channel"
		switch {
		case s.State == statePending:
			status = "⏳ waiting for approval"
		case s.ChannelMsg == 0:
			status = "✅ approved, not in the channel yet"
		}
		line := title(s) + "\n" + readerTime(t, "wDT") + "\n" + status
		if s.hasNames() {
			line += fmt.Sprintf(" · 🎭 %d booked", len(s.Booked))
		}
		lines = append(lines, line)
		if i < 40 {
			buttons = append(buttons, plugin.Button{Text: fmt.Sprintf("❌ Cancel #%d", s.N), Style: plugin.Red, Data: fmt.Sprintf("cancel:%d", s.N), NewRow: i%3 == 0})
		}
	}
	if _, err := p.h.Send(ctx, c.Msg.Chat.ID, threadOf(c.Msg), strings.Join(lines, "\n\n"), buttons...); err != nil {
		p.h.Log().Warn("list specials", "err", err)
	}
}

// numbered splits "3 time 6pm" into the special's number and the rest.
func numbered(args string) (n int, rest string, ok bool) {
	first, rest, _ := strings.Cut(strings.TrimSpace(args), " ")
	n, err := strconv.Atoi(strings.TrimPrefix(first, "#"))
	return n, strings.TrimSpace(rest), err == nil
}

func (p *Plugin) cmdEdit(ctx context.Context, c *plugin.Call) {
	n, rest, ok := numbered(c.Args)
	word, value := rest, ""
	if i := strings.IndexAny(rest, " \n"); i > 0 {
		word, value = rest[:i], strings.TrimSpace(rest[i+1:])
	}
	field, known := forms.Match(labels, word)
	if w := strings.ToLower(strings.TrimRight(word, ":=")); w == fEmojis || w == "emoji" {
		field, known = fEmojis, true
	}
	if !known { // "side notes ..." and "disabled roles ..." are two words
		if f, v, ok := label(rest, true); ok {
			field, value, known = f, v, true
		}
	}
	value = strings.TrimLeft(value, ":= ")
	if !ok || !known || value == "" {
		p.h.Reply(ctx, c.Msg, "Usage: /editspecial &lt;number&gt; &lt;field&gt; &lt;value&gt;, e.g. <code>/editspecial 3 time 6pm GMT</code>.\n"+
			"Fields: title, date, time, mode, language, disabled, where, notes, names, text. Use <code>none</code> to empty one.\n"+
			"To use the emojis of a message: <code>/editspecial 3 emojis</code> with that message pasted below it.")
		return
	}
	s, err := p.change(ctx, n, field, value, premiumEmojis(c.Msg, field))
	if err != nil {
		p.h.Reply(ctx, c.Msg, err.Error())
		return
	}
	p.h.Reply(ctx, c.Msg, "✅ Changed "+title(s)+".\n\n"+s.post("", true))
}

// change sets one field of a stored special.
func (p *Plugin) change(ctx context.Context, n int, field, value string, emojis map[string][]premium) (*Special, error) {
	s, err := p.update(ctx, n, func(s *Special) error {
		if s.State == stateCancelled || s.State == stateRejected {
			return errors.New("That special is " + s.State + ".")
		}
		if err := s.set(field, value, p.h.Now()); err != nil {
			return err
		}
		if t, _ := s.start(); !p.h.Now().Before(t) {
			return errors.New("That would be in the past.")
		}
		s.addPremium(emojis)
		s.Rev++
		s.RequestTries, s.ChannelTries = 0, 0
		return nil
	})
	if err == nil {
		p.wakeUp()
	}
	return s, err
}

func (p *Plugin) cmdText(ctx context.Context, c *plugin.Call) {
	text, left := p.extraText(p.upcoming(ctx))
	if text == "" {
		p.h.Reply(ctx, c.Msg, "📭 No approved specials are coming up.")
		return
	}
	if len(left) > 0 {
		p.h.Reply(ctx, c.Msg, fmt.Sprintf("⚠️ It doesn't all fit in one message, so the last %d are left out.", len(left)))
	}
	if _, err := p.h.Send(ctx, c.Msg.Chat.ID, threadOf(c.Msg), text); err != nil {
		p.h.Log().Warn("send #special text", "err", err)
	}
}

func (p *Plugin) cmdNames(ctx context.Context, c *plugin.Call) {
	n, _, ok := numbered(c.Args)
	if !ok {
		p.h.Reply(ctx, c.Msg, "Usage: /specialnames &lt;number&gt;. /specials shows the numbers.")
		return
	}
	s := p.special(ctx, n)
	if s == nil {
		p.h.Reply(ctx, c.Msg, errNotFound.Error())
		return
	}
	lines := []string{"🎭 Names for " + title(s)}
	if len(s.Booked) == 0 {
		lines = []string{"Nobody has booked a name for " + title(s) + " yet."}
	}
	for _, b := range s.Booked {
		lines = append(lines, fmt.Sprintf("• <b>%s</b>: %s (<code>%d</code>)", esc(b.Name), person(b.UserID, b.Player), b.UserID))
	}
	lines = append(lines, s.freeLines()...)
	for len(lines) > 0 { // a long list takes more than one message
		k := min(len(lines), 40)
		p.h.Reply(ctx, c.Msg, strings.Join(lines[:k], "\n"))
		lines = lines[k:]
	}
}

func (p *Plugin) cmdRemoveName(ctx context.Context, c *plugin.Call) {
	n, name, ok := numbered(c.Args)
	if !ok || name == "" {
		p.h.Reply(ctx, c.Msg, "Usage: /removename &lt;number&gt; &lt;name&gt;. /specialnames shows who booked what.")
		return
	}
	var gone Booking
	s, err := p.update(ctx, n, func(s *Special) error {
		for _, b := range s.Booked {
			if exactKey(b.Name) == exactKey(name) || exactKey(s.ownPart(b.Name)) == exactKey(name) {
				gone = b
				s.unbook(b.UserID)
				return nil
			}
		}
		return errors.New("Nobody booked that name for " + title(s) + ".")
	})
	if err != nil {
		p.h.Reply(ctx, c.Msg, err.Error())
		return
	}
	p.h.Reply(ctx, c.Msg, fmt.Sprintf("✅ Removed <b>%s</b> (%s) from %s.", esc(gone.Name), person(gone.UserID, gone.Player), title(s)))
	_, _ = p.h.SendPrivate(ctx, gone.UserID, fmt.Sprintf("🎭 The team removed your name <b>%s</b> for <b>%s</b>. You can book another one.", esc(gone.Name), esc(s.Title)),
		plugin.Button{Text: "🎭 Book a name", Style: plugin.Blue, Data: fmt.Sprintf("book:%d", n)})
}

func (p *Plugin) cmdSet(ctx context.Context, c *plugin.Call) {
	what, value, _ := strings.Cut(strings.TrimSpace(c.Args), " ")
	value = strings.TrimSpace(value)
	set, reply := p.settings(ctx), ""
	switch what = strings.ToLower(what); {
	case what == "channel" && value != "":
		ref, err := plugin.ChatRef(value)
		if err != nil {
			p.h.Reply(ctx, c.Msg, "⚠️ "+esc(err.Error())+".")
			return
		}
		p.h.Reply(ctx, c.Msg, p.setChannel(ctx, ref))
		return
	case what == "group" && value != "":
		set.Where = short(value, 100)
		reply = "✅ I'll suggest " + esc(set.Where) + " for “Where”."
	case what == "here" && c.Elsewhere():
		p.h.Reply(ctx, c.Msg, "Requests are always posted in the group with the tickets. Use this in one of its topics.")
		return
	case what == "here" && c.Ticket == nil && c.Msg.IsTopicMessage:
		set.Thread = c.Msg.MessageThreadID
		reply = "✅ Requests for specials go to this topic."
	default:
		or := func(s, none string) string {
			if s == "" {
				return "<i>" + none + "</i>"
			}
			return esc(s)
		}
		text := "📅 <b>Specials</b>\nChannel: " + or(set.ChannelAs, "not set") + "\nGroup: " + or(set.Where, "not set") +
			"\n\n<b>Channel:</b> pick it below. Not listed? Make me an admin there, or post something if I already am, and try again. " +
			"You can also send <code>/setspecials channel</code> with its @username or the link of any post.\n" +
			"<b>Group:</b> <code>/setspecials group @yourgroup</code>\n<b>Topic for requests:</b> <code>/setspecials here</code> in a topic that isn't a ticket."
		var buttons []plugin.Button
		for _, ch := range p.h.Channels(ctx) {
			b := plugin.Button{Text: "📢 " + short(ch.Title, 40), Data: fmt.Sprintf("chan:%d", ch.ID), NewRow: true}
			if ch.ID == set.Channel {
				b.Text, b.Style = "✅ "+short(ch.Title, 40), plugin.Green
			}
			buttons = append(buttons, b)
		}
		if _, err := p.h.Send(ctx, c.Msg.Chat.ID, threadOf(c.Msg), text, buttons...); err != nil {
			p.h.Log().Warn("show settings", "err", err)
		}
		return
	}
	if err := p.updateSettings(ctx, func(s *settings) {
		s.Where, s.Thread = set.Where, set.Thread
	}); err != nil {
		p.h.Reply(ctx, c.Msg, "⚠️ Could not save the setting.")
		return
	}
	p.wakeUp()
	p.h.Reply(ctx, c.Msg, reply)
}

// setChannel sets where specials are posted and says how that went (HTML).
func (p *Plugin) setChannel(ctx context.Context, ref string) string {
	id, name, err := p.h.Channel(ctx, ref)
	if err != nil {
		return "⚠️ " + esc(err.Error()) + "."
	}
	if p.updateSettings(ctx, func(s *settings) { s.Channel, s.ChannelAs = id, name }) != nil {
		return "⚠️ Could not save the setting."
	}
	p.wakeUp()
	return "✅ Specials are posted in <b>" + esc(name) + "</b>, 7 days before they start."
}

// staffPressed handles the buttons under requests and lists.
func (p *Plugin) staffPressed(ctx context.Context, c *plugin.Callback, action string, n int) string {
	if !p.h.IsAdmin(ctx, c.UserID) {
		return "Only members of this group can do that."
	}
	var err error
	var s *Special
	switch action {
	case "chan":
		_ = p.h.Edit(ctx, c.ChatID, c.MessageID, p.setChannel(ctx, strconv.Itoa(n)))
		return ""
	case "ok":
		s, err = p.decide(ctx, c, n, stateApproved, statePending, stateRejected)
		if err == nil {
			text := "🎉 Your special <b>" + esc(s.Title) + "</b> is approved!"
			if t, _ := s.start(); p.h.Now().Before(t.Add(-announceBefore)) {
				text += " It will be announced a week before it starts."
			}
			p.tell(ctx, s, text)
			return "Approved"
		}
	case "no":
		s, err = p.decide(ctx, c, n, stateRejected, statePending)
		if err == nil {
			p.tell(ctx, s, "Sorry, your special <b>"+esc(s.Title)+"</b> wasn't approved. Send me a message here if you want to talk about it.")
			return "Rejected"
		}
	case "cancel":
		if s = p.special(ctx, n); s == nil || s.State != stateApproved && s.State != statePending {
			return "That special isn't on any more."
		}
		ask := "Cancel " + title(s) + "? This can't be undone."
		buttons := []plugin.Button{{Text: "Yes, cancel it", Style: plugin.Red, Data: fmt.Sprintf("cancelok:%d", n)}, {Text: "Keep it", Style: plugin.Green, Data: fmt.Sprintf("keep:%d", n)}}
		if c.Elsewhere {
			if _, err := p.h.Send(ctx, c.ChatID, 0, ask, buttons...); err != nil {
				p.h.Log().Warn("ask to cancel", "err", err)
			}
			return ""
		}
		_, _ = p.sendTopic(ctx, ask, buttons...)
		return "I asked to confirm in the specials topic"
	case "keep":
		_ = p.h.Edit(ctx, c.ChatID, c.MessageID, "👍 The special stays on.")
		return ""
	case "cancelok":
		s, err = p.decide(ctx, c, n, stateCancelled, statePending, stateApproved)
		if err == nil {
			_ = p.h.Edit(ctx, c.ChatID, c.MessageID, "🚫 "+title(s)+" was cancelled by "+esc(c.UserName)+".")
			p.tell(ctx, s, "Your special <b>"+esc(s.Title)+"</b> was cancelled by the team.")
			return "Cancelled"
		}
	case "text":
		if s = p.special(ctx, n); s == nil {
			return "That special is gone."
		}
		p.mu.Lock()
		err = p.save(ctx, awaitKey(scopeStaff, c.UserID), await{N: n, At: p.h.Now(), Chat: c.ChatID})
		p.mu.Unlock()
		if err == nil {
			_, _ = p.sendTopic(ctx, person(c.UserID, c.UserName)+", send the text to put above the channel post of "+title(s)+
				" here in this topic. Send <code>none</code> to remove it.", plugin.Button{Text: "✖️ Never mind", Data: "stop:0"})
			return "Send the text in the specials topic"
		}
	}
	if err != nil {
		return plain(err.Error())
	}
	return ""
}

// decide moves a special to a new state, if it is in one of the states in from.
func (p *Plugin) decide(ctx context.Context, c *plugin.Callback, n int, to string, from ...string) (*Special, error) {
	s, err := p.update(ctx, n, func(s *Special) error {
		allowed := false
		for _, f := range from {
			allowed = allowed || s.State == f
		}
		if !allowed {
			return errors.New("That special is already " + s.State + ".")
		}
		if t, _ := s.start(); to == stateApproved && !p.h.Now().Before(t) {
			return errors.New("Its start has passed. Change the date first with /editspecial.")
		}
		s.State, s.DecidedBy = to, c.UserName
		s.Rev++
		s.RequestTries, s.ChannelTries = 0, 0
		return nil
	})
	if err == nil {
		p.wakeUp()
	}
	return s, err
}

// HandleGroup implements plugin.GroupHandler: it reads the answers of staff who are filling in a form.
func (p *Plugin) HandleGroup(ctx context.Context, m *models.Message) bool {
	if m.From == nil || m.SenderChat != nil {
		return false
	}
	if r := m.ReplyToMessage; r != nil && r.ID != m.MessageThreadID && r.From != nil && !r.From.IsBot {
		return false // talking to someone else
	}
	text := strings.TrimSpace(forms.Text(m))
	if text == "" {
		return false
	}
	defer p.lock(m.From.ID)()
	if a := p.awaiting(ctx, scopeStaff, m.From.ID); a != nil && a.Chat == m.Chat.ID && threadOf(m) == p.settings(ctx).Thread {
		s, err := p.change(ctx, a.N, fText, text, premiumEmojis(m, fText))
		if err != nil {
			p.h.Reply(ctx, m, err.Error())
			return true
		}
		p.stopWaiting(ctx, scopeStaff, m.From.ID)
		p.h.Reply(ctx, m, "✅ Saved the text for "+title(s)+".")
		return true
	}
	d := p.draft(ctx, scopeStaff, m.From.ID)
	if d == nil || d.Chat != m.Chat.ID || d.Thread != threadOf(m) {
		return false
	}
	d.addPremium(premiumEmojis(m, d.Asked))
	p.answer(ctx, d, text)
	return true
}
