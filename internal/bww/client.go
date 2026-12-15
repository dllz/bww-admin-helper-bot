// Package bww is a small client for the Black Werewolf stats API.
//
// Endpoints (GET):
//
//	/group/{chatId}             group info + top 10 players by games in the last 7 days
//	/game/group/{chatId}?page=0 past games, newest first, 25 a page; totalElements = games played in the group
//	/game/group/{chatId}/live   the running game (empty object when none)
//	/player/{userId}            profile
//	/player/{userId}/stats      global stats + previousActivity (last 7 days)
//
// The client never lets an API problem become a bot problem: every error is
// wrapped in ErrUnavailable, and after repeated failures a breaker skips the
// API for a while instead of piling up timeouts.
package bww

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// ErrUnavailable wraps every failure: network errors, timeouts, bad status codes, rate limits, an open breaker.
var ErrUnavailable = errors.New("black werewolf API unavailable")

// Options configures a Client.
type Options struct {
	BaseURL      string
	Headers      map[string]string
	Timeout      time.Duration // per request; default 5s
	CacheTTL     time.Duration // default 60s
	FailureLimit int           // consecutive failures that open the breaker; default 3
	Cooldown     time.Duration // how long the breaker stays open; default 60s
	HTTPClient   *http.Client
	Now          func() time.Time
	PagePause    time.Duration // between pages once a long read has used its burst; default 750ms
}

type cacheEntry struct {
	expires time.Time
	body    []byte // nil = 404
}

// Client talks to the API. It is safe for concurrent use.
type Client struct {
	opt  Options
	http *http.Client

	mu        sync.Mutex
	cache     map[string]cacheEntry
	failures  int
	openUntil time.Time
}

// New creates a client.
func New(opt Options) *Client {
	if opt.Timeout == 0 {
		opt.Timeout = 5 * time.Second
	}
	if opt.CacheTTL == 0 {
		opt.CacheTTL = time.Minute
	}
	if opt.FailureLimit == 0 {
		opt.FailureLimit = 3
	}
	if opt.Cooldown == 0 {
		opt.Cooldown = time.Minute
	}
	if opt.PagePause == 0 {
		opt.PagePause = 750 * time.Millisecond
	}
	if opt.Now == nil {
		opt.Now = time.Now
	}
	hc := opt.HTTPClient
	if hc == nil {
		hc = &http.Client{}
	}
	return &Client{opt: opt, http: hc, cache: map[string]cacheEntry{}}
}

// get fetches path and decodes JSON into out. found=false means 404.
func (c *Client) get(ctx context.Context, path string, out any) (found bool, err error) {
	return c.getTTL(ctx, path, c.opt.CacheTTL, out)
}

// getTTL is get with its own cache lifetime (0 = don't keep the answer).
func (c *Client) getTTL(ctx context.Context, path string, ttl time.Duration, out any) (found bool, err error) {
	now := c.opt.Now()
	c.mu.Lock()
	entry, hit := c.cache[path]
	open := now.Before(c.openUntil)
	c.mu.Unlock()

	if hit && now.Before(entry.expires) {
		return decode(entry.body, out)
	}
	if open {
		return false, fmt.Errorf("%w: paused after repeated failures", ErrUnavailable)
	}

	body, status, err := c.fetch(ctx, path)
	notFound := status == http.StatusNotFound || (status == http.StatusInternalServerError && isNullError(body))

	c.mu.Lock()
	defer c.mu.Unlock()
	switch {
	case err != nil || status == http.StatusTooManyRequests || status >= http.StatusBadGateway:
		// The API is down, slow or overloaded: count towards pausing it.
		c.failures++
		if c.failures >= c.opt.FailureLimit {
			c.openUntil = now.Add(c.opt.Cooldown)
			c.failures = 0
		}
		if err == nil {
			err = fmt.Errorf("HTTP %d", status)
		}
		return false, fmt.Errorf("%w: %s: %v", ErrUnavailable, path, err)
	case status != http.StatusOK && !notFound:
		// The API answered but this request failed (e.g. a server-side bug for one group):
		// report it, but don't pause the API for everything else.
		c.failures = 0
		return false, fmt.Errorf("%w: %s: HTTP %d: %s", ErrUnavailable, path, status, errorMessage(body))
	}
	c.failures = 0
	if notFound {
		body = nil
	}
	if ttl > 0 {
		c.cache[path] = cacheEntry{expires: now.Add(ttl), body: body}
		c.prune(now)
	}
	return decode(body, out)
}

func (c *Client) prune(now time.Time) {
	if len(c.cache) < 1000 {
		return
	}
	for k, e := range c.cache {
		if now.After(e.expires) {
			delete(c.cache, k)
		}
	}
}

func (c *Client) fetch(ctx context.Context, path string) ([]byte, int, error) {
	ctx, cancel := context.WithTimeout(ctx, c.opt.Timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.opt.BaseURL+path, nil)
	if err != nil {
		return nil, 0, err
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "bww-admin-helper-bot")
	for k, v := range c.opt.Headers {
		req.Header.Set(k, v)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, 0, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	return body, resp.StatusCode, err
}

// isNullError spots the API's "no such row" bug: it answers unknown players and
// groups with HTTP 500 and a NullPointerException message instead of a 404.
func isNullError(body []byte) bool {
	msg := errorMessage(body)
	return strings.Contains(msg, "is null") || strings.Contains(msg, "because the return value")
}

func errorMessage(body []byte) string {
	var e struct {
		Message string `json:"message"`
	}
	if json.Unmarshal(body, &e) != nil {
		return ""
	}
	return e.Message
}

func decode(body []byte, out any) (bool, error) {
	if len(bytes.TrimSpace(body)) == 0 {
		return false, nil // the API answers unknown groups with 200 and an empty body
	}
	if err := json.Unmarshal(body, out); err != nil {
		return false, fmt.Errorf("%w: bad JSON: %v", ErrUnavailable, err)
	}
	return true, nil
}

// --- API types -------------------------------------------------------------

// PlayerRef is a player as the API embeds it in other objects.
type PlayerRef struct {
	TelegramID int64  `json:"telegramId"`
	Name       string `json:"name"`
	Username   string `json:"username"`
}

// TopPlayer is one entry of a group's weekly top list.
type TopPlayer struct {
	Player PlayerRef `json:"player"`
	Games  int       `json:"games"`
}

// Group is GET /group/{id}.
type Group struct {
	Name       string      `json:"name"`
	Language   string      `json:"language"`
	TelegramID int64       `json:"telegramId"`
	TopPlayers []TopPlayer `json:"topPlayers"`
}

// SortedTop returns TopPlayers ordered by games, most first (the API doesn't sort them).
func (g *Group) SortedTop() []TopPlayer {
	top := append([]TopPlayer(nil), g.TopPlayers...)
	sort.SliceStable(top, func(i, j int) bool { return top[i].Games > top[j].Games })
	return top
}

// Rank returns the 1-based position of userID in the weekly top list and their games, or 0.
func (g *Group) Rank(userID int64) (rank, games int) {
	for i, p := range g.SortedTop() {
		if p.Player.TelegramID == userID {
			return i + 1, p.Games
		}
	}
	return 0, 0
}

// Activity is a player's previous-week activity.
type Activity struct {
	Games   int `json:"games"`
	Minutes int `json:"minutes"`
}

// PlayerStats is GET /player/{id}/stats.
type PlayerStats struct {
	TelegramID       int64      `json:"telegramId"`
	GamesPlayed      int        `json:"gamesPlayed"`
	GamesWon         int        `json:"gamesWon"`
	GamesLost        int        `json:"gamesLost"`
	GamesSurvived    int        `json:"gamesSurvived"`
	MostCommonRole   string     `json:"mostCommonRole"`
	MostKilled       *PlayerRef `json:"mostKilled"`
	MostKilledBy     *PlayerRef `json:"mostKilledBy"`
	Rank             FlexString `json:"rank"`
	PreviousActivity *Activity  `json:"previousActivity"`
}

// Player is GET /player/{id}.
type Player struct {
	TelegramID int64  `json:"telegramId"`
	Name       string `json:"name"`
	Username   string `json:"username"`
	XP         int64  `json:"xp"`
}

// LivePlayer is a player in a running game.
type LivePlayer struct {
	TelegramID int64  `json:"telegramId"`
	Name       string `json:"name"`
	Username   string `json:"username"`
	IsAlive    bool   `json:"isAlive"`
}

// LiveGame is GET /game/group/{id}/live.
type LiveGame struct {
	GamePhase string       `json:"gamePhase"`
	Day       int          `json:"day"`
	Players   []LivePlayer `json:"players"`
}

// FlexString accepts a JSON string or number (rank's type isn't pinned down by the API).
type FlexString string

// UnmarshalJSON implements json.Unmarshaler.
func (f *FlexString) UnmarshalJSON(b []byte) error {
	if string(b) == "null" {
		*f = ""
		return nil
	}
	var s string
	if err := json.Unmarshal(b, &s); err == nil {
		*f = FlexString(s)
		return nil
	}
	var n json.Number
	if err := json.Unmarshal(b, &n); err != nil {
		return err
	}
	*f = FlexString(n.String())
	return nil
}

// --- calls -----------------------------------------------------------------

func id(v int64) string { return strconv.FormatInt(v, 10) }

// Group returns the group, or nil if the API doesn't know it.
func (c *Client) Group(ctx context.Context, chatID int64) (*Group, error) {
	var g Group
	found, err := c.get(ctx, "/group/"+id(chatID), &g)
	if err != nil || !found {
		return nil, err
	}
	return &g, nil
}

// GamesPlayed returns how many games the group has played (ok=false if unknown).
func (c *Client) GamesPlayed(ctx context.Context, chatID int64) (n int64, ok bool, err error) {
	var page struct {
		TotalElements *int64 `json:"totalElements"`
	}
	found, err := c.get(ctx, "/game/group/"+id(chatID)+"?page=0", &page)
	if err != nil || !found || page.TotalElements == nil {
		return 0, false, err
	}
	return *page.TotalElements, true, nil
}

// pageBurst is how many pages of games are read at full speed before PagePause slows the rest
// down, so a long count stays under the API's 150 requests a minute.
const pageBurst = 50

// GroupGames is how often each player played in one group since some moment.
type GroupGames struct {
	Total    int           // finished games in the group
	ByPlayer map[int64]int // Telegram ID -> finished games they were in
}

// GamesSince counts the group's finished games that started at or after since, per player.
// It reads the group's games page by page, newest first, until it passes since.
func (c *Client) GamesSince(ctx context.Context, chatID int64, since time.Time) (*GroupGames, error) {
	type game struct {
		TimeStarted string `json:"timeStarted"`
		TimeEnded   string `json:"timeEnded"`
		GamePlayers []struct {
			Player PlayerRef `json:"player"`
		} `json:"gamePlayers"`
	}
	out := &GroupGames{ByPlayer: map[int64]int{}}
	seen := map[string]bool{} // a game finishing while we read shifts the pages, repeating one
	for page := 0; ; page++ {
		if page >= pageBurst {
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-time.After(c.opt.PagePause):
			}
		}
		var res struct {
			Content    []game `json:"content"`
			TotalPages int    `json:"totalPages"`
		}
		found, err := c.getTTL(ctx, "/game/group/"+id(chatID)+"?page="+strconv.Itoa(page), 0, &res)
		if err != nil {
			return nil, err
		}
		if !found || len(res.Content) == 0 {
			return out, nil
		}
		recent := false
		for _, g := range res.Content {
			started, err := parseTime(g.TimeStarted)
			if err != nil {
				return nil, fmt.Errorf("%w: bad game time %q", ErrUnavailable, g.TimeStarted)
			}
			if started.Before(since) {
				continue
			}
			recent = true
			k := g.TimeStarted + " " + g.TimeEnded
			if g.TimeEnded == "" || seen[k] {
				continue
			}
			seen[k] = true
			out.Total++
			for _, p := range g.GamePlayers {
				out.ByPlayer[p.Player.TelegramID]++
			}
		}
		if !recent || page+1 >= res.TotalPages {
			return out, nil
		}
	}
}

// parseTime reads the API's times: UTC, normally without a zone.
func parseTime(s string) (time.Time, error) {
	if t, err := time.Parse(time.RFC3339, s); err == nil {
		return t, nil
	}
	return time.Parse("2006-01-02T15:04:05", s) // also accepts fractions of a second
}

// PlayerStats returns a player's stats, or nil if they have none.
func (c *Client) PlayerStats(ctx context.Context, userID int64) (*PlayerStats, error) {
	var s PlayerStats
	found, err := c.get(ctx, "/player/"+id(userID)+"/stats", &s)
	if err != nil || !found {
		return nil, err
	}
	return &s, nil
}

// Player returns a player's profile, or nil.
func (c *Client) Player(ctx context.Context, userID int64) (*Player, error) {
	var p Player
	found, err := c.get(ctx, "/player/"+id(userID), &p)
	if err != nil || !found {
		return nil, err
	}
	return &p, nil
}

// LiveGame returns the running game, or nil when none is running.
func (c *Client) LiveGame(ctx context.Context, chatID int64) (*LiveGame, error) {
	var g LiveGame
	ttl := min(c.opt.CacheTTL, 30*time.Second) // a running game changes quickly
	found, err := c.getTTL(ctx, "/game/group/"+id(chatID)+"/live", ttl, &g)
	if err != nil || !found || (len(g.Players) == 0 && g.GamePhase == "") {
		return nil, err
	}
	return &g, nil
}

// Summary is what the ticket card shows about a player.
type Summary struct {
	Stats *PlayerStats // nil = no Black Werewolf stats for this user
	// Weekly top list of the configured group.
	TopKnown bool // false if the group lookup failed or no group is configured
	TopRank  int  // 0 = not in the top list
	TopGames int
}

// PlayerSummary fetches stats and the group's top list in parallel. Only a stats
// failure is an error; a failed top-list lookup just leaves TopKnown false.
func (c *Client) PlayerSummary(ctx context.Context, userID, groupID int64) (*Summary, error) {
	var (
		wg    sync.WaitGroup
		group *Group
		gErr  error
	)
	if groupID != 0 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			group, gErr = c.Group(ctx, groupID)
		}()
	}
	stats, err := c.PlayerStats(ctx, userID)
	wg.Wait()
	if err != nil {
		return nil, err
	}
	s := &Summary{Stats: stats}
	if groupID != 0 && gErr == nil {
		s.TopKnown = true
		if group != nil {
			s.TopRank, s.TopGames = group.Rank(userID)
		}
	}
	return s, nil
}
