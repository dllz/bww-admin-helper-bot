package events

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/dllz/bww-admin-helper-bot/internal/format"
	"github.com/dllz/bww-admin-helper-bot/internal/plugin"
)

const (
	remindAdmins  = 30 * time.Minute // before the start
	remindPlayers = 25 * time.Minute
	tagsPerPost   = 5 // Telegram may not notify everyone when a message mentions more people
)

// Pins keeps a message pinned until a moment, also when something else is pinned meanwhile.
type Pins interface {
	PinUntil(ctx context.Context, chat int64, msg int, name string, until time.Time) error
	Release(ctx context.Context, chat int64, msg int) error
}

// PinWith uses another plugin to pin the reminders. Without it they're pinned and unpinned directly. Call it before Run.
func (p *Plugin) PinWith(pins Pins) { p.pins = pins }

// PinsWith reports whether another plugin does the pinning.
func (p *Plugin) PinsWith() bool { return p.pins != nil }

// reminder is the pinned message for players in the game group.
type reminder struct {
	Chat  int64 `json:"chat"`
	Msg   int   `json:"msg"`
	Start int64 `json:"start"` // the start it is about
}

// Coming returns the numbers of the approved specials that haven't started, soonest first.
func (p *Plugin) Coming(ctx context.Context) []int {
	now := p.h.Now()
	var out []int
	for _, s := range p.upcoming(ctx) {
		if t, _ := s.start(); now.Before(t) {
			out = append(out, s.N)
		}
	}
	return out
}

// remind reminds the admins and players of a special that starts soon. After a restart it still does, if the
// special hasn't started. A special that is moved gets new reminders.
func (p *Plugin) remind(ctx context.Context, s *Special, now time.Time) {
	start, ok := s.start()
	if !ok {
		return
	}
	p.endReminder(ctx, s, start, now)
	left := start.Sub(now)
	if s.State != stateApproved || left <= 0 {
		return
	}
	if left <= remindAdmins && s.AdminsFor != start.Unix() && p.callAdmins(ctx, s, start) {
		_, _ = p.update(ctx, s.N, func(cur *Special) error { cur.AdminsFor = start.Unix(); return nil })
	}
	group := p.h.WerewolfGroup()
	if left > remindPlayers || s.PlayersFor == start.Unix() || group == 0 {
		return
	}
	var buttons []plugin.Button
	if ok, _ := s.bookable(now); ok {
		buttons = p.channelButtons(s)
	}
	id, err := p.h.Send(ctx, group, 0, "⏰ <b>"+esc(s.Title)+"</b> starts "+readerTime(start, "r")+"!"+s.short(), buttons...)
	if err != nil {
		p.h.Log().Warn("remind players", "special", s.N, "err", err)
		return // tried again in a minute
	}
	_, _ = p.update(ctx, s.N, func(cur *Special) error {
		cur.PlayersFor, cur.Reminder = start.Unix(), &reminder{Chat: group, Msg: id, Start: start.Unix()}
		return nil
	})
	if p.pins != nil {
		err = p.pins.PinUntil(ctx, group, id, s.Title, start)
	} else {
		err = p.h.Pin(ctx, group, id, false)
	}
	if err != nil {
		p.h.Log().Warn("pin reminder", "special", s.N, "err", err)
		_, _ = p.sendTopic(ctx, "⚠️ I posted the reminder for "+title(s)+" in the game group, but couldn't pin it. Make sure I'm an admin there with the right to pin messages.")
	}
}

// short is what people want to know right before a special (HTML), each on a new line.
func (s *Special) short() string {
	out := ""
	for _, l := range [][2]string{{"🎮 Mode: ", s.Mode}, {"🌐 Language: ", s.Language}, {"🚫 Disabled roles: ", s.Disabled}} {
		if l[1] != "" {
			out += "\n" + l[0] + esc(l[1])
		}
	}
	return out
}

// callAdmins tags the admins in the admin chats, or in General if there are none. It reports whether that worked anywhere.
func (p *Plugin) callAdmins(ctx context.Context, s *Special, start time.Time) bool {
	chats := p.h.AdminChats()
	if len(chats) == 0 {
		chats = []int64{0}
	}
	text := "⏰ Special " + title(s) + " starts " + readerTime(start, "r") + "." + s.short()
	if s.hasNames() {
		text += "\n🎭 /booked in the game group shows who has which name"
	}
	sent := false
	for _, chat := range chats {
		var tags []string
		for _, u := range p.h.Admins(ctx, chat) {
			tags = append(tags, format.Mention(u.ID, strings.TrimSpace(u.FirstName+" "+u.LastName)))
		}
		k := min(len(tags), tagsPerPost)
		if _, err := p.h.Send(ctx, chat, 0, strings.TrimSpace(text+"\n\n"+strings.Join(tags[:k], " "))); err != nil {
			p.h.Log().Warn("remind admins", "special", s.N, "chat", chat, "err", err)
			continue
		}
		sent = true
		for tags = tags[k:]; len(tags) > 0; tags = tags[k:] {
			k = min(len(tags), tagsPerPost)
			if _, err := p.h.Send(ctx, chat, 0, "⏰ "+strings.Join(tags[:k], " ")); err != nil {
				p.h.Log().Warn("tag admins", "special", s.N, "chat", chat, "err", err)
				break
			}
		}
	}
	return sent
}

// endReminder unpins the players' reminder when the special starts, is cancelled or is moved.
func (p *Plugin) endReminder(ctx context.Context, s *Special, start, now time.Time) {
	r := s.Reminder
	if r == nil {
		return
	}
	text := ""
	switch {
	case s.State != stateApproved:
		text = "❌ <b>" + esc(s.Title) + "</b> is cancelled."
	case start.Unix() != r.Start:
		text = "🕙 <b>" + esc(s.Title) + "</b> was moved. It starts " + readerTime(start, "wDT") + "."
	case now.Before(start):
		return
	}
	if text != "" {
		if err := p.h.Edit(ctx, r.Chat, r.Msg, text); err != nil {
			p.h.Log().Warn("edit reminder", "special", s.N, "err", err)
		}
	}
	unpin := p.h.Unpin
	if p.pins != nil {
		unpin = p.pins.Release
	}
	if err := unpin(ctx, r.Chat, r.Msg); err != nil && !errors.Is(err, plugin.ErrMessageGone) {
		p.h.Log().Warn("unpin reminder", "special", s.N, "err", err)
	}
	_, _ = p.update(ctx, s.N, func(cur *Special) error { cur.Reminder = nil; return nil })
}
