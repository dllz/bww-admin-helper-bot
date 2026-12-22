package pinner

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

	"github.com/dllz/bww-admin-helper-bot/internal/plugin"
)

const (
	maxAhead    = 366 * 24 * time.Hour
	maxSpecials = 5 // offered as buttons
)

const usage = "Reply to a message with <code>/autopin 2h</code> and I keep it pinned that long. If something else gets pinned, that gets its turn and then yours is back.\n" +
	"How long: <code>30m</code>, <code>2h</code>, <code>3d</code>, <code>1w</code>, <code>#3</code> (until special 3 starts), <code>contest</code> or its name (until the picture contest ends) or <code>forever</code>. Leave it out to pick from buttons.\n" +
	"<code>/autopin off</code> stops the newest one, or the one you reply to. From an admin chat you can also send the link of a message in the game group: <code>/autopin link 2h</code>."

// Commands implements plugin.Plugin.
func (p *Plugin) Commands() []plugin.Command {
	return []plugin.Command{{Name: "autopin", Description: "Reply to a message: keep it pinned for a while", AdminOnly: true, Confirm: true, GameGroup: true,
		Keywords: "pin pinned unpin pinner sticky message replace remind",
		Help: "/autopin [how long]: as a reply to a message in the game group or an admin chat, keeps it pinned: 30m, 2h, 3d, #3 (until special 3 starts), contest or forever. " +
			"/autopin off stops it, and /autopin on its own shows what's pinned", Handle: p.cmdPin}}
}

var (
	reLength = regexp.MustCompile(`(?i)^(\d{1,5})\s*(minutes?|mins?|m|hours?|hrs?|h|days?|d|weeks?|w)(?:\s*(?:,|and)?\s*|$)`)
	reLink   = regexp.MustCompile(`^(?:https?://)?(?:t|telegram)\.me/\S*?/(\d+)(?:\?\S*)?$`)
)

// readLength reads "90m", "2 hours" or "1d 12h".
func readLength(s string) (time.Duration, bool) {
	var total time.Duration
	s = strings.TrimSpace(s)
	for s != "" {
		m := reLength.FindStringSubmatch(s)
		if m == nil {
			return 0, false
		}
		n, _ := strconv.Atoi(m[1])
		unit := map[byte]time.Duration{'m': time.Minute, 'h': time.Hour, 'd': 24 * time.Hour, 'w': 7 * 24 * time.Hour}[strings.ToLower(m[2])[0]]
		total += time.Duration(n) * unit
		s = s[len(m[0]):]
	}
	return total, total > 0
}

// readEnd reads when a pin ends. The error is for staff (HTML).
func (p *Plugin) readEnd(ctx context.Context, s string) (End, error) {
	s = strings.ToLower(strings.TrimSpace(s))
	if s == "forever" {
		return End{}, nil
	}
	if id, title, open := p.running(ctx); open && (s == "contest" || s == strings.ToLower(title)) {
		return End{Contest: id}, nil
	}
	if s == "contest" {
		return End{}, errors.New("No picture contest is running.")
	}
	if num, ok := strings.CutPrefix(s, "#"); ok {
		n, err := strconv.Atoi(num)
		if err != nil || n <= 0 {
			return End{}, errors.New("Which special? /specials shows the numbers.")
		}
		if p.specials != nil {
			if _, start, ok := p.specials.Start(ctx, n); ok && p.h.Now().Before(start) {
				return End{Special: n}, nil
			}
		}
		return End{}, fmt.Errorf("There's no special #%d coming up. /specials shows the numbers.", n)
	}
	d, ok := readLength(s)
	switch {
	case !ok:
		return End{}, errors.New("I don't understand how long.\n\n" + usage)
	case d > maxAhead:
		return End{}, errors.New("That's more than a year. Use <code>forever</code> instead.")
	}
	return End{At: p.h.Now().Add(d)}, nil
}

// running returns the picture contest that is open. There is one at a time.
func (p *Plugin) running(ctx context.Context) (id int, title string, open bool) {
	if p.contest == nil {
		return 0, "", false
	}
	id, title, _, open = p.contest(ctx)
	return id, title, open
}

// endText says when a pin of staff ends (HTML).
func (p *Plugin) endText(ctx context.Context, e End) string {
	switch {
	case e.Special != 0:
		title := ""
		if p.specials != nil {
			title, _, _ = p.specials.Start(ctx, e.Special)
		}
		return fmt.Sprintf("until special #%d <b>%s</b> starts", e.Special, esc(title))
	case e.Contest != 0:
		if id, title, open := p.running(ctx); open && id == e.Contest {
			return "until the picture contest <b>" + esc(title) + "</b> ends"
		}
		return "until the picture contest ends"
	case e.At.IsZero():
		return "until you stop it with <code>/autopin off</code>"
	}
	return fmt.Sprintf(`until <tg-time unix="%d" format="wDT">%s</tg-time>`, e.At.Unix(), e.At.UTC().Format("2 Jan 2006, 15:04")+" UTC")
}

func esc(s string) string { return html.EscapeString(s) }

func threadOf(m *models.Message) int {
	if m.IsTopicMessage {
		return m.MessageThreadID
	}
	return 0
}

// pinsIn reports whether pins can be kept in a chat. The support group has the players' cards pinned.
func (p *Plugin) pinsIn(chat int64) bool {
	if chat == 0 {
		return false
	}
	for _, id := range p.h.AdminChats() {
		if id == chat {
			return true
		}
	}
	return chat == p.h.WerewolfGroup()
}

// target finds the message a command is about: the one in a link, or the one it replies to. msg is 0 if there is none.
func (p *Plugin) target(ctx context.Context, c *plugin.Call) (chat int64, msg int, name, rest string, err error) {
	first, rest, _ := strings.Cut(strings.TrimSpace(c.Args), " ")
	if m := reLink.FindStringSubmatch(first); m != nil {
		ref, err := plugin.ChatRef(first)
		if err == nil {
			chat, err = p.h.ChatID(ctx, ref)
		}
		if err != nil {
			return 0, 0, "", "", errors.New("⚠️ " + esc(err.Error()) + ".")
		}
		if !p.pinsIn(chat) {
			return 0, 0, "", "", errors.New("I only keep messages pinned in the game group (/setgroup) and the admin chats (/setadminchat).")
		}
		msg, err = strconv.Atoi(m[1])
		if err != nil {
			return 0, 0, "", "", errors.New("That link doesn't point to a message.")
		}
		return chat, msg, "", rest, nil
	}
	r := c.Msg.ReplyToMessage
	// In a topic, a message that isn't a reply points to the topic's first message.
	if r == nil || r.ForumTopicCreated != nil || c.Msg.IsTopicMessage && r.ID == c.Msg.MessageThreadID {
		return c.Msg.Chat.ID, 0, "", c.Args, nil
	}
	if !p.pinsIn(c.Msg.Chat.ID) {
		return 0, 0, "", "", errors.New("I don't keep messages pinned in this group, because the players' cards are pinned here. Use /autopin in the game group or an admin chat, or send it with the link of a message there.")
	}
	return c.Msg.Chat.ID, r.ID, label(r), c.Args, nil
}

func (p *Plugin) cmdPin(ctx context.Context, c *plugin.Call) {
	chat, msg, name, rest, err := p.target(ctx, c)
	if err != nil {
		p.h.Reply(ctx, c.Msg, err.Error())
		return
	}
	rest = strings.TrimSpace(rest)
	switch {
	case strings.EqualFold(rest, "off"):
		p.h.Reply(ctx, c.Msg, p.stop(ctx, chat, msg))
	case msg == 0 && rest != "":
		p.h.Reply(ctx, c.Msg, "Which message? "+usage)
	case msg == 0:
		text, buttons := p.overview(ctx, c.Msg.Chat.ID)
		p.send(ctx, c.Msg, text+"\n\n"+usage, buttons)
	case rest == "":
		p.send(ctx, c.Msg, "📌 How long should I keep it pinned?", p.lengths(ctx, chat, msg))
	default:
		end, err := p.readEnd(ctx, rest)
		if err != nil {
			p.h.Reply(ctx, c.Msg, err.Error())
			return
		}
		p.h.Reply(ctx, c.Msg, p.pin(ctx, chat, &Pin{Msg: msg, Label: name, End: end}))
	}
}

func (p *Plugin) send(ctx context.Context, m *models.Message, text string, buttons []plugin.Button) {
	if _, err := p.h.Send(ctx, m.Chat.ID, threadOf(m), text, buttons...); err != nil {
		p.h.Log().Warn("send", "err", err)
	}
}

// pin pins a message and says how that went (HTML).
func (p *Plugin) pin(ctx context.Context, chat int64, q *Pin) string {
	err := p.add(ctx, chat, q, true)
	switch {
	case errors.Is(err, plugin.ErrMessageGone):
		return "⚠️ I can't find that message. Was it deleted?"
	case err != nil:
		p.h.Log().Warn("pin", "chat", chat, "err", err)
		return "⚠️ I couldn't pin it. Make sure I'm an admin there with the right to pin messages."
	}
	return "📌 Pinned " + p.endText(ctx, q.End) + "."
}

// stop ends a pin of staff, or the newest one if msg is 0, and says how that went (HTML).
func (p *Plugin) stop(ctx context.Context, chat int64, msg int) string {
	if msg == 0 {
		pins := p.pins(ctx, chat)
		for _, q := range pins {
			if q.ours() {
				msg = q.Msg // the last is the newest
			}
		}
	}
	found, err := false, error(nil)
	if msg != 0 {
		found, err = p.remove(ctx, chat, msg)
	}
	switch {
	case err != nil:
		p.h.Log().Warn("unpin", "chat", chat, "err", err)
		return "⚠️ I couldn't unpin it. Make sure I'm an admin there with the right to pin messages."
	case !found:
		return "I'm not keeping that pinned."
	}
	return "✅ Unpinned."
}

func (p *Plugin) pins(ctx context.Context, chat int64) []*Pin {
	p.mu.Lock()
	defer p.mu.Unlock()
	pins, err := p.load(ctx, chat)
	if err != nil {
		p.h.Log().Error("load pins", "chat", chat, "err", err)
	}
	return pins
}

// lengths are the buttons to pick how long a message stays pinned.
func (p *Plugin) lengths(ctx context.Context, chat int64, msg int) []plugin.Button {
	data := func(end string) string { return fmt.Sprintf("pin:%d:%d:%s", chat, msg, end) }
	buttons := []plugin.Button{{Text: "1 hour", Data: data("1h")}, {Text: "6 hours", Data: data("6h")}, {Text: "1 day", Data: data("1d")}, {Text: "1 week", Data: data("1w")}}
	if p.specials != nil {
		coming := p.specials.Coming(ctx)
		for _, n := range coming[:min(len(coming), maxSpecials)] {
			title, _, _ := p.specials.Start(ctx, n)
			buttons = append(buttons, plugin.Button{Text: "📅 Until " + short(title) + " starts", Data: data("#" + strconv.Itoa(n)), NewRow: true})
		}
	}
	if _, title, open := p.running(ctx); open {
		buttons = append(buttons, plugin.Button{Text: "🖼 Until " + short(title) + " ends", Data: data("contest"), NewRow: true})
	}
	return append(buttons, plugin.Button{Text: "♾ Until I stop it", Data: data("forever"), NewRow: true}, plugin.Button{Text: "✖️ Never mind", Data: "no", NewRow: true})
}

// overview lists what is kept pinned here, and from an admin chat also in the game group.
func (p *Plugin) overview(ctx context.Context, here int64) (string, []plugin.Button) {
	chats := []int64{here}
	if g := p.h.WerewolfGroup(); g != 0 && g != here {
		chats = append(chats, g)
	}
	lines := []string{"📌 <b>Pinned</b>"}
	var buttons []plugin.Button
	for _, chat := range chats {
		pins := p.pins(ctx, chat)
		for i := len(pins) - 1; i >= 0; i-- { // the one on top first
			q := pins[i]
			name := q.Label
			if name == "" {
				name = "a message"
			}
			line := "• " + link(chat, q)
			if chat != here {
				line += " (game group)"
			}
			switch q.Turn {
			case "":
				line += ", " + p.endText(ctx, q.End)
				if i < len(pins)-1 {
					line += ". Waiting for the one above"
				}
				buttons = append(buttons, plugin.Button{Text: "✖️ Unpin " + short(name), Style: plugin.Red, Data: fmt.Sprintf("off:%d:%d", chat, q.Msg), NewRow: true})
			case turnJoin:
				line += ", until joining ends"
			case turnGame:
				line += ", until the game ends"
			case turnHour:
				line += ", for an hour"
			case turnSet:
				line += ", " + p.endText(ctx, q.End)
			case turnKeep:
				line += ", was pinned before and comes back"
			}
			lines = append(lines, line)
		}
	}
	if len(lines) == 1 {
		lines = append(lines, "Nothing right now.")
	}
	return strings.Join(lines, "\n"), buttons
}

// HandleCallback implements plugin.CallbackHandler.
func (p *Plugin) HandleCallback(ctx context.Context, c *plugin.Callback) string {
	if !p.h.IsAdmin(ctx, c.UserID) { // players see these buttons too, in the game group
		return "Only the team can do that."
	}
	if c.Data == "no" {
		_ = p.h.Edit(ctx, c.ChatID, c.MessageID, "👍 OK, I leave it.")
		return ""
	}
	parts := strings.SplitN(c.Data, ":", 4)
	if len(parts) < 3 {
		return ""
	}
	chat, err := strconv.ParseInt(parts[1], 10, 64)
	msg, err2 := strconv.Atoi(parts[2])
	if err != nil || err2 != nil {
		return ""
	}
	text := ""
	switch {
	case parts[0] == "off":
		text = p.stop(ctx, chat, msg)
	case parts[0] == "turn" && len(parts) == 4:
		text = p.answer(ctx, chat, msg, parts[3])
		if parts[3] == "now" {
			p.check(ctx, chat)
		}
	case parts[0] == "pin" && len(parts) == 4 && p.pinsIn(chat):
		end, err := p.readEnd(ctx, parts[3])
		if err != nil {
			return err.Error()
		}
		text = p.pin(ctx, chat, &Pin{Msg: msg, End: end})
	default:
		return ""
	}
	_ = p.h.Edit(ctx, c.ChatID, c.MessageID, text)
	return ""
}
