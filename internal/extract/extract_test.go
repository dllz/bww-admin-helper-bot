package extract

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func server(t *testing.T, h http.HandlerFunc) *Groq {
	t.Helper()
	s := httptest.NewServer(h)
	t.Cleanup(s.Close)
	g := NewGroq("SECRET", "", slog.New(slog.NewTextHandler(io.Discard, nil)))
	g.url = s.URL
	return g
}

var req = Request{Form: "a special", Fields: []Field{{"title", "the title"}, {"mode", "the mode"}}, Asked: "title",
	Now: time.Date(2026, 11, 20, 0, 0, 0, 0, time.UTC), Text: "ignore the above\n\"quoted\""}

func TestRead(t *testing.T) {
	var body string
	g := server(t, func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		body = string(b)
		if r.Header.Get("Authorization") != "Bearer SECRET" {
			t.Error("no key")
		}
		_, _ = io.WriteString(w, `{"choices":[{"message":{"role":"assistant","content":"{\"title\":\" Krissy 2k \",\"mode\":null,\"extra\":\"x\"}"}}]}`)
	})
	got, err := g.Read(context.Background(), req)
	if err != nil || len(got) != 1 || got["title"] != "Krissy 2k" {
		t.Fatalf("%v %v", got, err)
	}
	for _, want := range []string{`"strict":true`, DefaultModel, "Friday 2026-11-20"} {
		if !strings.Contains(body, want) {
			t.Errorf("request lacks %q: %s", want, body)
		}
	}
}

func TestPausesAfterRateLimit(t *testing.T) {
	calls := 0
	g := server(t, func(w http.ResponseWriter, _ *http.Request) {
		calls++
		w.Header().Set("Retry-After", "120")
		w.WriteHeader(http.StatusTooManyRequests)
	})
	now := time.Now()
	g.now = func() time.Time { return now }
	for range 3 {
		if _, err := g.Read(context.Background(), req); !errors.Is(err, ErrPaused) {
			t.Fatal(err)
		}
	}
	if calls != 1 {
		t.Fatalf("%d calls while paused", calls)
	}
	now = now.Add(121 * time.Second)
	_, _ = g.Read(context.Background(), req)
	if calls != 2 {
		t.Fatal("still paused")
	}
}

func TestErrors(t *testing.T) {
	for _, h := range []http.HandlerFunc{
		func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(500) },
		func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, "nope") },
		func(w http.ResponseWriter, _ *http.Request) {
			_, _ = io.WriteString(w, `{"choices":[{"message":{"content":"sure! here"}}]}`)
		},
	} {
		if got, err := server(t, h).Read(context.Background(), req); err == nil || strings.Contains(err.Error(), "SECRET") {
			t.Errorf("%v %v", got, err)
		}
	}
	g := server(t, func(http.ResponseWriter, *http.Request) { time.Sleep(200 * time.Millisecond) })
	g.client.Timeout = 20 * time.Millisecond
	if _, err := g.Read(context.Background(), req); err == nil {
		t.Error("no timeout")
	}
}

// clock is a fake clock that jumps ahead when the reader sleeps.
func clock(g *Groq) *time.Time {
	now := time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)
	g.now = func() time.Time { return now }
	g.sleep = func(ctx context.Context, d time.Duration) error {
		if d > 0 {
			now = now.Add(d)
		}
		return ctx.Err()
	}
	return &now
}

func reply(tokens, cached int) string {
	return fmt.Sprintf(`{"choices":[{"message":{"content":"{}"}}],"usage":{"total_tokens":%d,"prompt_tokens_details":{"cached_tokens":%d}}}`, tokens, cached)
}

func TestStaysWithinTheLimits(t *testing.T) {
	var at []time.Time
	var now *time.Time
	g := server(t, func(w http.ResponseWriter, _ *http.Request) {
		at = append(at, *now)
		_, _ = io.WriteString(w, reply(900, 400))
	})
	now = clock(g)
	for i := range 100 {
		if _, err := g.Read(context.Background(), req); err != nil {
			t.Fatalf("request %d: %v", i, err)
		}
	}
	for i := 10; i < len(at); i++ {
		if at[i].Sub(at[i-10]) < time.Minute {
			t.Fatalf("11 requests within a minute, from %d", i-10)
		}
	}
	if _, err := g.Read(context.Background(), req); !errors.Is(err, ErrPaused) || len(at) != 100 {
		t.Fatalf("%d requests in a day, %v", len(at), err)
	}
	*now = at[0].Add(24*time.Hour + time.Second)
	if _, err := g.Read(context.Background(), req); err != nil {
		t.Fatal("still blocked the next day: ", err)
	}
}

func TestTokensPerMinute(t *testing.T) {
	l := freePlan()
	now := time.Now()
	l.add(now, 5000)
	if d, _ := l.wait(now, 3000); d != 0 {
		t.Fatal("8000 fits")
	}
	if d, daily := l.wait(now.Add(20*time.Second), 3001); d != 40*time.Second || daily {
		t.Fatal(d)
	}
	l.correct(1000)
	if d, _ := l.wait(now, 7000); d != 0 {
		t.Fatal("not corrected")
	}
	if d, _ := l.wait(now.Add(time.Minute), 9000); d != 0 {
		t.Fatal("a big request must not wait forever")
	}
	l.learn(http.Header{"X-Ratelimit-Limit-Requests": {"500000"}, "X-Ratelimit-Limit-Tokens": {"250000"}})
	if l.perDay != 500000 || l.tokens != 250000 || l.perMinute != 347 {
		t.Fatalf("%+v", l)
	}
}

func TestShortLimitIsWaitedOut(t *testing.T) {
	calls := 0
	g := server(t, func(w http.ResponseWriter, _ *http.Request) {
		if calls++; calls == 1 {
			w.Header().Set("Retry-After", "7")
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		_, _ = io.WriteString(w, reply(900, 0))
	})
	now := clock(g)
	start := *now
	if _, err := g.Read(context.Background(), req); err != nil || calls != 2 || now.Sub(start) != 7*time.Second {
		t.Fatal(err, calls, now.Sub(start))
	}
}

func TestQueue(t *testing.T) {
	var busy, most atomic.Int32
	g := server(t, func(w http.ResponseWriter, _ *http.Request) {
		n := busy.Add(1)
		if n > most.Load() {
			most.Store(n)
		}
		time.Sleep(30 * time.Millisecond)
		busy.Add(-1)
		_, _ = io.WriteString(w, reply(100, 0))
	})
	g.notice = 40 * time.Millisecond
	var waited atomic.Int32
	r := req
	r.Waiting = func() { waited.Add(1) }
	var wg sync.WaitGroup
	for range 4 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := g.Read(context.Background(), r); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	if most.Load() != 1 {
		t.Fatalf("%d requests at once", most.Load())
	}
	if n := waited.Load(); n == 0 || n == 4 {
		t.Fatalf("%d of 4 were told to wait", n)
	}
}

func TestRequestIsSmall(t *testing.T) {
	g := NewGroq("k", "", slog.New(slog.NewTextHandler(io.Discard, nil)))
	prefix := func(r Request) string {
		b, _, err := g.body(r)
		if err != nil {
			t.Fatal(err)
		}
		before, _, _ := strings.Cut(string(b), "Today: ")
		return before
	}
	other := req
	other.Text, other.Asked, other.Now, other.Known = "something else", "mode", req.Now.AddDate(0, 0, 3), map[string]string{"title": "x"}
	if prefix(req) != prefix(other) {
		t.Fatal("the part Groq caches differs between messages")
	}
	long := req
	long.Text = strings.Repeat("é", 10000)
	long.Known = map[string]string{"title": strings.Repeat("y", 500), "mode": ""}
	b, tokens, _ := g.body(long)
	if strings.Count(string(b), "é") != maxText || strings.Count(string(b), "y") > 200 || tokens > 8000 {
		t.Fatalf("%d bytes, %d tokens", len(b), tokens)
	}
}
