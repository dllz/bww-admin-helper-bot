package bww

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

const groupJSON = `{"name":"Wolves","language":"English","telegramId":-1001,"topPlayers":[
 {"player":{"telegramId":1,"name":"Ann","username":"ann"},"games":3},
 {"player":{"telegramId":2,"name":"Bob","username":null},"games":9}]}`

const statsJSON = `{"gamesPlayed":10,"gamesWon":4,"gamesLost":6,"gamesSurvived":5,"mostCommonRole":"Seer",
 "mostKilled":{"telegramId":2,"name":"Bob"},"mostKilledBy":null,"telegramId":1,"rank":12,
 "previousActivity":{"games":3,"minutes":75}}`

func server(t *testing.T, h http.HandlerFunc) *httptest.Server {
	t.Helper()
	s := httptest.NewServer(h)
	t.Cleanup(s.Close)
	return s
}

func TestGroupAndHeaders(t *testing.T) {
	srv := server(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-RapidAPI-Key") != "k" {
			t.Errorf("missing auth header")
		}
		switch r.URL.RequestURI() {
		case "/group/-1001":
			_, _ = w.Write([]byte(groupJSON))
		case "/game/group/-1001?page=0":
			_, _ = w.Write([]byte(`{"content":[],"totalElements":1234}`))
		default:
			w.WriteHeader(404)
		}
	})
	c := New(Options{BaseURL: srv.URL, Headers: map[string]string{"X-RapidAPI-Key": "k"}})
	ctx := context.Background()
	g, err := c.Group(ctx, -1001)
	if err != nil || g == nil {
		t.Fatal(err)
	}
	if top := g.SortedTop(); top[0].Player.Name != "Bob" {
		t.Fatalf("not sorted: %+v", top)
	}
	if r, n := g.Rank(1); r != 2 || n != 3 {
		t.Fatalf("rank %d %d", r, n)
	}
	n, ok, err := c.GamesPlayed(ctx, -1001)
	if err != nil || !ok || n != 1234 {
		t.Fatalf("games %d %v %v", n, ok, err)
	}
	if g, err := c.Group(ctx, -5); g != nil || err != nil {
		t.Fatalf("404 should be nil,nil: %v %v", g, err)
	}
}

func TestSummary(t *testing.T) {
	srv := server(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/player/1/stats":
			_, _ = w.Write([]byte(statsJSON))
		case "/group/-1001":
			_, _ = w.Write([]byte(groupJSON))
		default:
			w.WriteHeader(404)
		}
	})
	c := New(Options{BaseURL: srv.URL})
	s, err := c.PlayerSummary(context.Background(), 1, -1001)
	if err != nil {
		t.Fatal(err)
	}
	if s.Stats.Rank != "12" || s.Stats.PreviousActivity.Minutes != 75 || !s.TopKnown || s.TopRank != 2 {
		t.Fatalf("summary %+v / %+v", s, s.Stats)
	}
	s, err = c.PlayerSummary(context.Background(), 999, 0)
	if err != nil || s.Stats != nil || s.TopKnown {
		t.Fatalf("unknown player: %+v %v", s, err)
	}
}

func TestSummaryTopListFailureIsNotFatal(t *testing.T) {
	srv := server(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/player/1/stats" {
			_, _ = w.Write([]byte(statsJSON))
			return
		}
		w.WriteHeader(500)
	})
	s, err := New(Options{BaseURL: srv.URL, FailureLimit: 100}).PlayerSummary(context.Background(), 1, -1001)
	if err != nil || s.Stats == nil || s.TopKnown {
		t.Fatalf("%+v %v", s, err)
	}
}

func TestCache(t *testing.T) {
	var calls atomic.Int32
	srv := server(t, func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		_, _ = w.Write([]byte(`{}`))
	})
	c := New(Options{BaseURL: srv.URL})
	for i := 0; i < 3; i++ {
		if g, err := c.LiveGame(context.Background(), -1); g != nil || err != nil {
			t.Fatalf("empty live game should be nil: %v %v", g, err)
		}
	}
	if calls.Load() != 1 {
		t.Fatalf("expected 1 call, got %d", calls.Load())
	}
}

func TestFailuresAndBreaker(t *testing.T) {
	var calls atomic.Int32
	srv := server(t, func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.WriteHeader(503)
	})
	now := time.Unix(1000, 0)
	c := New(Options{BaseURL: srv.URL, FailureLimit: 2, Cooldown: time.Minute, Now: func() time.Time { return now }})
	ctx := context.Background()
	for i := 0; i < 4; i++ {
		if _, err := c.PlayerStats(ctx, 1); !errors.Is(err, ErrUnavailable) {
			t.Fatalf("want ErrUnavailable, got %v", err)
		}
	}
	if calls.Load() != 2 {
		t.Fatalf("breaker should stop calls after 2 failures, got %d", calls.Load())
	}
	now = now.Add(61 * time.Second)
	_, _ = c.PlayerStats(ctx, 1)
	if calls.Load() != 3 {
		t.Fatalf("breaker should close after cooldown, got %d calls", calls.Load())
	}
}

func TestTimeoutAndRefused(t *testing.T) {
	srv := server(t, func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-time.After(2 * time.Second):
		case <-r.Context().Done():
		}
	})
	c := New(Options{BaseURL: srv.URL, Timeout: 50 * time.Millisecond})
	if _, err := c.PlayerStats(context.Background(), 1); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("timeout: %v", err)
	}
	c = New(Options{BaseURL: "http://127.0.0.1:1"})
	if _, err := c.PlayerStats(context.Background(), 1); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("refused: %v", err)
	}
}

func TestAPIQuirks(t *testing.T) {
	var calls atomic.Int32
	srv := server(t, func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		switch r.URL.Path {
		case "/group/1": // unknown group: 200 with an empty body
		case "/player/2/stats": // unknown player: 500 NullPointerException
			w.WriteHeader(500)
			_, _ = w.Write([]byte(`{"status":500,"message":"Cannot invoke \"PlayerStats.getId()\" because \"playerStats\" is null"}`))
		case "/game/group/3/live": // server-side bug for one group
			w.WriteHeader(500)
			_, _ = w.Write([]byte(`{"status":500,"message":"Query did not return a unique result: 4 results were returned"}`))
		default:
			_, _ = w.Write([]byte(statsJSON))
		}
	})
	c := New(Options{BaseURL: srv.URL, FailureLimit: 2})
	ctx := context.Background()
	if g, err := c.Group(ctx, 1); g != nil || err != nil {
		t.Fatalf("empty body should be not found: %v %v", g, err)
	}
	if s, err := c.PlayerStats(ctx, 2); s != nil || err != nil {
		t.Fatalf("null error should be not found: %v %v", s, err)
	}
	for i := 0; i < 3; i++ {
		if _, err := c.LiveGame(ctx, 3); !errors.Is(err, ErrUnavailable) {
			t.Fatalf("server bug should be ErrUnavailable: %v", err)
		}
	}
	// A broken endpoint for one group must not pause the API for everyone.
	if s, err := c.PlayerStats(ctx, 9); err != nil || s == nil {
		t.Fatalf("other calls should still work: %v %v", s, err)
	}
}

func TestBadJSON(t *testing.T) {
	srv := server(t, func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte("<html>")) })
	if _, err := New(Options{BaseURL: srv.URL}).PlayerStats(context.Background(), 1); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("bad json: %v", err)
	}
}

func TestGamesSince(t *testing.T) {
	g := func(start, end string, ids ...int) string {
		ps := make([]string, len(ids))
		for i, id := range ids {
			ps[i] = fmt.Sprintf(`{"player":{"telegramId":%d}}`, id)
		}
		return fmt.Sprintf(`{"timeStarted":%q,"timeEnded":%s,"gamePlayers":[%s]}`, start, end, strings.Join(ps, ","))
	}
	repeated := g("2026-12-14T10:00:00.5", `"2026-12-14T10:10:00"`, 1, 2)
	pages := []string{
		g("2026-12-15T09:00:00", "null", 1) + "," + repeated, // the first is still running
		repeated + "," + g("2026-12-08T12:00:00", `"2026-12-08T12:10:00"`, 1),
		g("2026-12-08T11:59:59", `"2026-12-08T12:09:00"`, 1),
		g("2026-12-01T12:00:00", `"2026-12-01T12:10:00"`, 1),
	}
	asked := 0
	srv := server(t, func(w http.ResponseWriter, r *http.Request) {
		asked++
		n, _ := strconv.Atoi(r.URL.Query().Get("page"))
		_, _ = fmt.Fprintf(w, `{"content":[%s],"totalPages":%d}`, pages[n], len(pages))
	})
	c := New(Options{BaseURL: srv.URL})
	got, err := c.GamesSince(context.Background(), -1001, time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC))
	if err != nil || got.Total != 2 || got.ByPlayer[1] != 2 || got.ByPlayer[2] != 1 {
		t.Fatalf("got %+v %v", got, err)
	}
	if asked != 3 {
		t.Fatalf("read %d pages, should stop at the first one without recent games", asked)
	}
	if len(c.cache) != 0 {
		t.Fatal("game pages are large and shouldn't be cached")
	}
	if got, err = c.GamesSince(context.Background(), -1001, time.Time{}); err != nil || got.Total != 4 {
		t.Fatalf("all pages: %+v %v", got, err)
	}
}
