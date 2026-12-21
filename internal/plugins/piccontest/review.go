package piccontest

import (
	"context"
	"fmt"
	"html"
	"strconv"
	"strings"

	"github.com/dllz/bww-admin-helper-bot/internal/plugin"
)

// Staff can take a picture out of the contest, and go through the ones that are left.

const maxOut = 20 // eliminated pictures listed

// eliminate takes a picture out of the contest and out of the topic.
func (p *Plugin) eliminate(ctx context.Context, cb *plugin.Callback, contest int, key string) string {
	c := p.contest(ctx)
	if c == nil || c.ID != contest {
		return "That contest is over."
	}
	e := p.update(ctx, key, func(e *Entry) bool {
		if e.State != stateIn {
			return false
		}
		e.State, e.OutBy, e.Recheck, e.Stale = stateOut, truncate(cb.UserName, 64), false, true
		return true
	})
	if e == nil {
		return "That picture isn't in the contest any more."
	}
	p.refreshPost(ctx, c, e.key()) // now, also when other pictures are being checked
	return fmt.Sprintf("Eliminated #%d. Undo with /contestentries out", e.No)
}

// putBack returns an eliminated picture to the contest, with its ratings.
func (p *Plugin) putBack(ctx context.Context, contest int, key string) string {
	c := p.contest(ctx)
	if c == nil || c.ID != contest {
		return "That contest is over."
	}
	why := "That picture isn't eliminated."
	p.mu.Lock()
	e := &Entry{}
	ok := p.load(ctx, key, e) && e.State == stateOut
	if ok && p.enteredBy(ctx, contest, e.From.ID) {
		ok, why = false, "This player entered another picture since. Only one can be in."
	}
	if ok {
		e.State, e.OutBy, e.Stale = stateChecking, "", false // posted again, with the checks it had
		if e.PostID != 0 {
			e.State, e.Stale = stateIn, true // the post couldn't be deleted
		}
		if p.save(ctx, key, e) != nil {
			ok, why = false, "⚠️ Something went wrong, please try again."
		}
	}
	p.mu.Unlock()
	if !ok {
		return why
	}
	p.wakeUp()
	return fmt.Sprintf("#%d is back in the contest", e.No)
}

// valid returns the pictures that are in the contest, in the order they were entered.
func (p *Plugin) valid(ctx context.Context, contest int) []*Entry {
	var in []*Entry
	for _, e := range byNumber(p.entries(ctx, contest)) {
		if e.State == stateIn {
			in = append(in, e)
		}
	}
	return in
}

func (p *Plugin) cmdEntries(ctx context.Context, cmd *plugin.Call) {
	c := p.contest(ctx)
	arg := strings.ToLower(strings.TrimSpace(cmd.Args))
	switch {
	case cmd.Elsewhere():
		p.h.Reply(ctx, cmd.Msg, "Use /contestentries in the group with the tickets, that's where the pictures are.")
	case c == nil:
		p.h.Reply(ctx, cmd.Msg, "There hasn't been a contest yet. Start one with /startcontest.")
	case arg == "out":
		text, buttons := p.eliminated(ctx, c)
		if _, err := p.h.Send(ctx, cmd.Msg.Chat.ID, threadOf(cmd), text, buttons...); err != nil {
			p.h.Log().Warn("list eliminated pictures", "err", err)
		}
	case arg != "":
		p.h.Reply(ctx, cmd.Msg, "Usage: /contestentries to go through the pictures in the contest, or /contestentries out for the eliminated ones.")
	default:
		in := p.valid(ctx, c.ID)
		if len(in) == 0 {
			p.h.Reply(ctx, cmd.Msg, "📭 There are no pictures in the contest."+p.outNote(ctx, c))
			return
		}
		text, buttons := view(c, in, 0)
		if _, err := p.h.PostPicture(ctx, threadOf(cmd), in[0].Pic, text, buttons...); err != nil {
			p.h.Log().Warn("show entries", "err", err)
			p.h.Reply(ctx, cmd.Msg, "⚠️ I couldn't show the pictures, please try again.")
		}
	}
}

func threadOf(c *plugin.Call) int {
	if c.Msg.IsTopicMessage {
		return c.Msg.MessageThreadID
	}
	return 0
}

// outNote mentions how many pictures were eliminated, or is "".
func (p *Plugin) outNote(ctx context.Context, c *Contest) string {
	n := 0
	for _, e := range p.entries(ctx, c.ID) {
		if e.State == stateOut {
			n++
		}
	}
	if n == 0 {
		return ""
	}
	return fmt.Sprintf("\n🚫 %d eliminated (/contestentries out)", n)
}

// eliminated lists the pictures that were taken out, with buttons to put them back.
func (p *Plugin) eliminated(ctx context.Context, c *Contest) (string, []plugin.Button) {
	text, n := "🚫 <b>Eliminated pictures</b>", 0
	var buttons []plugin.Button
	for _, e := range byNumber(p.entries(ctx, c.ID)) {
		if e.State != stateOut {
			continue
		}
		if n++; n > maxOut {
			continue
		}
		text += fmt.Sprintf("\n#%d from %s, by %s", e.No, displayName(&e.From), html.EscapeString(e.OutBy))
		buttons = append(buttons, plugin.Button{Text: fmt.Sprintf("↩️ Put back #%d", e.No), Style: plugin.Green, Data: e.data("back"), NewRow: n%2 == 1})
	}
	switch {
	case n == 0:
		return "👍 No pictures are eliminated.", nil
	case n > maxOut:
		text += fmt.Sprintf("\n… and %d more", n-maxOut)
	}
	return text, buttons
}

// view is one picture of the list, with buttons to go on. They carry the picture's number, so they keep
// working when others are eliminated.
func view(c *Contest, in []*Entry, i int) (string, []plugin.Button) {
	e := in[i]
	text := fmt.Sprintf("👀 <b>%d of %d</b>\n%s", i+1, len(in), caption(c, e))
	var bs []plugin.Button
	for s := 1; s <= 5; s++ {
		bs = append(bs, plugin.Button{Text: fmt.Sprintf("%d ⭐", s), Data: e.data("vrate") + ":" + strconv.Itoa(s)})
	}
	if len(in) > 1 {
		bs = append(bs, plugin.Button{Text: "◀️ Previous", Style: plugin.Blue, Data: in[(i+len(in)-1)%len(in)].data("view"), NewRow: true},
			plugin.Button{Text: "Next ▶️", Style: plugin.Blue, Data: in[(i+1)%len(in)].data("view")})
	}
	return text, append(bs, plugin.Button{Text: "🚫 Eliminate", Style: plugin.Red, Data: e.data("vout"), NewRow: true})
}

// viewPressed handles the buttons under the list.
func (p *Plugin) viewPressed(ctx context.Context, cb *plugin.Callback, action string, contest, n int, rating string) string {
	c, key, notice := p.contest(ctx), entryKey(contest, n), ""
	if c == nil || c.ID != contest {
		return "That contest is over."
	}
	switch action {
	case "vrate":
		notice = p.rate(ctx, cb, contest, key, rating)
	case "vout":
		notice = p.eliminate(ctx, cb, contest, key)
	}
	in := p.valid(ctx, contest)
	if len(in) == 0 {
		if err := p.h.EditCaption(ctx, cb.MessageID, "📭 No pictures are left in the contest."+p.outNote(ctx, c)); err != nil {
			p.h.Log().Warn("show entries", "err", err)
		}
		return notice
	}
	at := 0 // the picture itself, or the one after it if it's gone; after the last comes the first
	for i, e := range in {
		if e.N >= n {
			at = i
			break
		}
	}
	text, buttons := view(c, in, at)
	var err error
	if action == "vrate" && in[at].N == n {
		err = p.h.EditCaption(ctx, cb.MessageID, text, buttons...)
	} else {
		err = p.h.ReplacePicture(ctx, cb.MessageID, in[at].Pic, text, buttons...)
	}
	if err != nil {
		p.h.Log().Warn("show entries", "err", err)
		if notice == "" {
			notice = "⚠️ I couldn't show that picture, please try again."
		}
	}
	return notice
}

// refreshPost brings the post of an entry up to date. Pictures that aren't in the contest any more are
// removed, so the topic only has valid ones.
func (p *Plugin) refreshPost(ctx context.Context, c *Contest, key string) {
	// Cleared first, so a rating given during the edit marks it again.
	e := p.update(ctx, key, func(e *Entry) bool {
		due := e.Stale && e.PostID != 0
		e.Stale = false
		return due
	})
	if e == nil {
		return
	}
	if e.gone() {
		err := p.h.DeletePost(ctx, e.PostID)
		if err == nil {
			p.update(ctx, key, func(now *Entry) bool {
				if now.PostID != e.PostID {
					return false
				}
				now.PostID = 0
				if now.State == stateIn { // put back meanwhile
					now.State = stateChecking
					p.wakeUp()
				}
				return true
			})
			return
		}
		p.h.Log().Warn("delete entry", "entry", e.No, "err", err) // the caption says it then
	}
	if err := p.h.EditCaption(ctx, e.PostID, caption(c, e), buttons(e)...); err != nil {
		p.h.Log().Warn("update entry", "entry", e.No, "err", err)
	}
}
