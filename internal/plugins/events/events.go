// Package events runs specials: players and staff request one through a form, staff approve it, and
// the bot announces it in a channel a week before. It also prepares the /extra #special text for the
// group's other bot, and lets players book a name for specials that have a name theme.
package events

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/dllz/bww-admin-helper-bot/internal/extract"
	"github.com/dllz/bww-admin-helper-bot/internal/plugin"
)

const (
	specialPrefix = "special:" // special:<n>
	keySettings   = "settings"

	announceBefore = 7 * 24 * time.Hour // when the channel post goes out and booking opens
	listedAfter    = 3 * time.Hour      // how long after its start a special stays on the lists
	keepFor        = 90 * 24 * time.Hour
	runEvery       = time.Minute
	sendLimit      = 2 * time.Minute
	maxPending     = 3 // requests a player can have waiting
	maxTries       = 5 // for bringing a post up to date
)

// The states of a special.
const (
	statePending   = "pending"
	stateApproved  = "approved"
	stateRejected  = "rejected"
	stateCancelled = "cancelled"
)

// Special is one request, and the special it becomes.
type Special struct {
	Details
	N         int       `json:"n"`
	State     string    `json:"state"`
	By        int64     `json:"by"`
	ByName    string    `json:"by_name"`
	Staff     bool      `json:"staff,omitempty"` // requested in the support group
	DecidedBy string    `json:"decided_by,omitempty"`
	Booked    []Booking `json:"booked,omitempty"`

	// Rev goes up with every change that shows in the posts; the posts keep the one they show.
	Rev          int   `json:"rev"`
	RequestMsg   int   `json:"request_msg,omitempty"`
	RequestRev   int   `json:"request_rev,omitempty"`
	Channel      int64 `json:"channel,omitempty"`
	ChannelMsg   int   `json:"channel_msg,omitempty"`
	ChannelRev   int   `json:"channel_rev,omitempty"`
	RequestTries int   `json:"request_tries,omitempty"` // failed edits since the last change
	ChannelTries int   `json:"channel_tries,omitempty"`
	WarnedStaff  bool  `json:"warned,omitempty"`

	// The start (Unix time) that the reminders were sent for, and the one for players while it's pinned.
	AdminsFor  int64     `json:"admins_for,omitempty"`
	PlayersFor int64     `json:"players_for,omitempty"`
	Reminder   *reminder `json:"reminder,omitempty"`
}

// Start returns the title and start of a special that is approved or waiting for approval.
func (p *Plugin) Start(ctx context.Context, n int) (title string, start time.Time, ok bool) {
	s := p.special(ctx, n)
	if s == nil || s.State != stateApproved && s.State != statePending {
		return "", start, false
	}
	start, ok = s.start()
	return s.Title, start, ok
}

// upcoming reports whether an approved special still belongs on the lists.
func (s *Special) upcoming(now time.Time) bool {
	t, ok := s.start()
	return s.State == stateApproved && ok && now.Before(t.Add(listedAfter))
}

// bookable reports whether names can be booked. If not, why says so.
func (s *Special) bookable(now time.Time) (ok bool, why string) {
	t, _ := s.start()
	switch {
	case s.State != stateApproved:
		return false, "This special isn't on."
	case !s.hasNames():
		return false, "This special has no names to book."
	case !now.Before(t):
		return false, "This special has started, so names can't be changed any more."
	case now.Before(t.Add(-announceBefore)):
		return false, "Names can be booked from " + readerTime(t.Add(-announceBefore), "wDT") + "."
	}
	return true, ""
}

type settings struct {
	Next      int    `json:"next"` // number of the last special
	Channel   int64  `json:"channel,omitempty"`
	ChannelAs string `json:"channel_as,omitempty"` // its title
	Where     string `json:"where,omitempty"`      // suggested for "Where"
	Thread    int    `json:"thread,omitempty"`     // topic for requests; 0 until there is one
	Extra     string `json:"extra,omitempty"`      // the /extra text staff got last
}

// Plugin implements plugin.Plugin and the optional interfaces for messages, buttons and commands.
type Plugin struct {
	h      plugin.Host
	reader extract.Reader // reads free text; nil if it isn't set up
	mu     sync.Mutex     // guards stored data; never held during network calls
	users  sync.Map       // user ID -> *sync.Mutex; one message or press of a person at a time
	topic  sync.Mutex     // held while the specials topic is made
	wake   chan struct{}
	pins   Pins // nil without the pinner plugin
}

// New returns the plugin. reader may be nil.
func New(reader extract.Reader) *Plugin {
	return &Plugin{reader: reader, wake: make(chan struct{}, 1)}
}

// Name implements plugin.Plugin.
func (p *Plugin) Name() string { return "events" }

// Init implements plugin.Plugin.
func (p *Plugin) Init(h plugin.Host) { p.h = h }

// Run implements plugin.Plugin: it posts requests and announcements and keeps them up to date.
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

func (p *Plugin) lock(userID int64) (unlock func()) {
	v, _ := p.users.LoadOrStore(userID, &sync.Mutex{})
	mu := v.(*sync.Mutex)
	mu.Lock()
	return mu.Unlock
}

// --- storage -------------------------------------------------------------------------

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

func (p *Plugin) drop(ctx context.Context, key string) {
	if err := p.h.Data().Delete(ctx, key); err != nil {
		p.h.Log().Error("delete", "key", key, "err", err)
	}
}

func (p *Plugin) settings(ctx context.Context) settings {
	p.mu.Lock()
	defer p.mu.Unlock()
	var s settings
	p.load(ctx, keySettings, &s)
	return s
}

func (p *Plugin) updateSettings(ctx context.Context, change func(*settings)) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	var s settings
	p.load(ctx, keySettings, &s)
	change(&s)
	return p.save(ctx, keySettings, s)
}

func specialKey(n int) string { return specialPrefix + strconv.Itoa(n) }

func (p *Plugin) special(ctx context.Context, n int) *Special {
	p.mu.Lock()
	defer p.mu.Unlock()
	s := &Special{}
	if !p.load(ctx, specialKey(n), s) {
		return nil
	}
	return s
}

var errNotFound = errors.New("There's no special with that number. /specials lists them.")

// update changes a stored special. If change returns an error nothing is saved.
func (p *Plugin) update(ctx context.Context, n int, change func(*Special) error) (*Special, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	s := &Special{}
	if !p.load(ctx, specialKey(n), s) {
		return nil, errNotFound
	}
	if err := change(s); err != nil {
		return nil, err
	}
	if p.save(ctx, specialKey(n), s) != nil {
		return nil, errors.New("⚠️ Could not save that, please try again.")
	}
	return s, nil
}

// specials returns the stored specials that keep agrees with, soonest first.
func (p *Plugin) specials(ctx context.Context, keep func(*Special) bool) []*Special {
	p.mu.Lock()
	m, err := p.h.Data().List(ctx, specialPrefix)
	p.mu.Unlock()
	if err != nil {
		p.h.Log().Error("list specials", "err", err)
		return nil
	}
	var out []*Special
	for _, raw := range m {
		s := &Special{}
		if json.Unmarshal([]byte(raw), s) == nil && keep(s) {
			out = append(out, s)
		}
	}
	bySoonest(out)
	return out
}

func (p *Plugin) upcoming(ctx context.Context) []*Special {
	now := p.h.Now()
	return p.specials(ctx, func(s *Special) bool { return s.upcoming(now) })
}

// create stores a finished form as a request.
func (p *Plugin) create(ctx context.Context, d *draft) (*Special, error) {
	if !d.staff() {
		waiting := p.specials(ctx, func(s *Special) bool { return s.State == statePending && s.By == d.User && !s.Staff })
		if len(waiting) >= maxPending {
			return nil, errors.New("You already have a few requests waiting. Let the team answer those first.")
		}
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	var set settings
	p.load(ctx, keySettings, &set)
	set.Next++
	s := &Special{Details: d.Details, N: set.Next, State: statePending, By: d.User, ByName: d.UserName, Staff: d.staff(), Rev: 1}
	if p.save(ctx, keySettings, set) != nil || p.save(ctx, specialKey(s.N), s) != nil {
		return nil, errors.New("⚠️ Could not save that, please try again.")
	}
	return s, nil
}

// --- background work -----------------------------------------------------------------

// Process does everything that is due. Only Run calls it, so nothing is posted twice.
func (p *Plugin) Process(ctx context.Context) {
	if ctx.Err() != nil {
		return
	}
	// Once started, sending and noting it down is finished even if the bot is being stopped.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), sendLimit)
	defer cancel()
	p.expireDrafts(ctx)
	now := p.h.Now()
	for _, s := range p.specials(ctx, func(*Special) bool { return true }) {
		if t, ok := s.start(); ok && now.After(t.Add(keepFor)) {
			p.mu.Lock()
			p.drop(ctx, specialKey(s.N))
			p.mu.Unlock()
			continue
		}
		p.syncRequest(ctx, s)
		p.syncChannel(ctx, s, now)
		p.remind(ctx, s, now)
	}
	p.syncExtra(ctx)
}

// syncRequest posts a request for staff, or brings that post up to date.
func (p *Plugin) syncRequest(ctx context.Context, s *Special) {
	if s.RequestRev == s.Rev || s.RequestTries >= maxTries {
		return
	}
	text, buttons := p.requestPost(s, p.settings(ctx).ChannelAs)
	id, err := s.RequestMsg, error(nil)
	if id == 0 {
		id, err = p.sendTopic(ctx, text, buttons...)
	} else {
		err = p.h.Edit(ctx, 0, id, text, buttons...)
	}
	if err != nil {
		p.h.Log().Warn("post request", "special", s.N, "err", err)
	}
	_, _ = p.update(ctx, s.N, func(now *Special) error {
		switch {
		case err == nil:
			now.RequestMsg, now.RequestRev, now.RequestTries = id, s.Rev, 0
		case s.RequestMsg != 0: // a new request is tried until it works
			now.RequestTries++
		}
		return nil
	})
}

// syncChannel announces a special once it's due, or brings the announcement up to date.
func (p *Plugin) syncChannel(ctx context.Context, s *Special, now time.Time) {
	start, ok := s.start()
	if !ok {
		return
	}
	if s.ChannelMsg != 0 {
		if s.ChannelRev == s.Rev || s.ChannelTries >= maxTries {
			return
		}
		_, lost, err := p.h.SendRich(ctx, s.Channel, 0, s.ChannelMsg, p.channelPost(s), p.channelButtons(s)...)
		if err != nil {
			p.h.Log().Warn("edit announcement", "special", s.N, "err", err)
		}
		after, _ := p.update(ctx, s.N, func(cur *Special) error {
			if err == nil {
				cur.ChannelRev, cur.ChannelTries = s.Rev, 0
			} else {
				cur.ChannelTries++
			}
			return nil
		})
		if err == nil && lost && s.State == stateApproved {
			p.offerPremium(ctx, s)
		}
		if after != nil && after.ChannelTries >= maxTries {
			_, _ = p.sendTopic(ctx, fmt.Sprintf("⚠️ I couldn't update the channel post of special #%d (<b>%s</b>). Please change it by hand.", s.N, esc(s.Title)))
		}
		return
	}
	if s.State != stateApproved || now.Before(start.Add(-announceBefore)) || !now.Before(start) {
		return
	}
	set := p.settings(ctx)
	id, lost, why := 0, false, "no channel is set. Use <code>/setspecials channel @yourchannel</code>"
	if set.Channel != 0 {
		var err error
		if id, lost, err = p.h.SendRich(ctx, set.Channel, 0, 0, p.channelPost(s), p.channelButtons(s)...); err != nil {
			p.h.Log().Warn("announce", "special", s.N, "err", err)
			why = esc(err.Error())
		}
	}
	if id == 0 && s.WarnedStaff {
		return
	}
	after, _ := p.update(ctx, s.N, func(cur *Special) error {
		if id == 0 {
			cur.WarnedStaff = true
		} else {
			cur.Channel, cur.ChannelMsg, cur.ChannelRev, cur.WarnedStaff = set.Channel, id, s.Rev, false
		}
		return nil
	})
	if id == 0 {
		_, _ = p.sendTopic(ctx, fmt.Sprintf("⚠️ I couldn't post special #%d (<b>%s</b>) in the channel: %s. I'll keep trying.", s.N, esc(s.Title), why))
	} else if lost && after != nil {
		p.offerPremium(ctx, after)
	}
}

func (p *Plugin) channelButtons(s *Special) []plugin.Button {
	if s.State != stateApproved || !s.hasNames() || p.h.BotUsername() == "" {
		return nil
	}
	return []plugin.Button{{Text: "🎭 Book a name", Style: plugin.Blue, URL: p.link("special-" + strconv.Itoa(s.N))}}
}

// syncExtra gives staff a new /extra #special text when the coming specials changed.
func (p *Plugin) syncExtra(ctx context.Context) {
	text, left := p.extraText(p.upcoming(ctx))
	if text == p.settings(ctx).Extra {
		return
	}
	if err := p.postExtra(ctx, text, left); err != nil {
		p.h.Log().Warn("post #special text", "err", err)
		return
	}
	_ = p.updateSettings(ctx, func(s *settings) { s.Extra = text })
}

func (p *Plugin) postExtra(ctx context.Context, text string, left []*Special) error {
	if text == "" {
		_, err := p.sendTopic(ctx, "📭 No specials are coming up, so <code>#special</code> can be cleared in the group.")
		return err
	}
	note := "👇 The specials changed. Copy the next message to the group to update <code>#special</code>."
	if len(left) > 0 {
		var titles []string
		for _, s := range left {
			titles = append(titles, esc(s.Title))
		}
		note += "\n⚠️ It doesn't all fit in one message. Left out: " + strings.Join(titles, ", ") + "."
	}
	if _, err := p.sendTopic(ctx, note); err != nil {
		return err
	}
	_, err := p.sendTopic(ctx, text)
	return err
}

// sendTopic posts in the specials topic, which is made when it's needed.
func (p *Plugin) sendTopic(ctx context.Context, text string, buttons ...plugin.Button) (int, error) {
	id, _, err := p.sendTopicRich(ctx, text, buttons...)
	return id, err
}

// sendTopicRich also reports whether custom emojis were lost.
func (p *Plugin) sendTopicRich(ctx context.Context, text string, buttons ...plugin.Button) (id int, lost bool, err error) {
	for attempt := 0; ; attempt++ {
		thread, err := p.thread(ctx)
		if err != nil {
			return 0, false, err
		}
		id, lost, err := p.h.SendRich(ctx, 0, thread, 0, text, buttons...)
		if !errors.Is(err, plugin.ErrTopicGone) || attempt > 0 {
			return id, lost, err
		}
		if err := p.updateSettings(ctx, func(s *settings) {
			if s.Thread == thread {
				s.Thread = 0
			}
		}); err != nil {
			return 0, false, err
		}
	}
}

func (p *Plugin) thread(ctx context.Context) (int, error) {
	p.topic.Lock()
	defer p.topic.Unlock()
	if t := p.settings(ctx).Thread; t != 0 {
		return t, nil
	}
	t, err := p.h.CreateTopic(ctx, "📅 Specials")
	if err != nil {
		return 0, err
	}
	return t, p.updateSettings(ctx, func(s *settings) { s.Thread = t })
}

// tell sends a player news about their request. Staff see what happens in the topic.
func (p *Plugin) tell(ctx context.Context, s *Special, text string, buttons ...plugin.Button) {
	if s.Staff {
		return
	}
	if _, err := p.h.SendPrivate(ctx, s.By, text, buttons...); err != nil {
		p.h.Log().Info("tell player", "special", s.N, "err", err)
	}
}
