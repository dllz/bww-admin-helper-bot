package format

import (
	"context"
	"os"
	"strconv"
	"testing"
	"time"

	"github.com/dllz/bww-admin-helper-bot/internal/bww"
	"github.com/dllz/bww-admin-helper-bot/internal/config"
)

// TestLiveAPI renders real API data. It only runs when BWW_LIVE_API_URL is set, e.g.
//
//	BWW_LIVE_API_URL=https://bww-api.example.com BWW_LIVE_GROUP=-100... BWW_LIVE_PLAYER=123 go test -run Live -v ./internal/format
func TestLiveAPI(t *testing.T) {
	url := os.Getenv("BWW_LIVE_API_URL")
	if url == "" {
		t.Skip("set BWW_LIVE_API_URL to run against a real API")
	}
	headers, err := config.ParseHeaders(os.Getenv("BWW_LIVE_API_HEADERS"))
	if err != nil {
		t.Fatal(err)
	}
	if len(headers) == 0 {
		headers = map[string]string{"X-API-Key": "bww-admin-helper-bot-test"}
	}
	group, _ := strconv.ParseInt(os.Getenv("BWW_LIVE_GROUP"), 10, 64)
	player, _ := strconv.ParseInt(os.Getenv("BWW_LIVE_PLAYER"), 10, 64)
	c := bww.New(bww.Options{BaseURL: url, Headers: headers, Timeout: 15 * time.Second})
	ctx := context.Background()

	if group != 0 {
		g, err := c.Group(ctx, group)
		if err != nil || g == nil {
			t.Fatalf("group: %v %v", g, err)
		}
		n, ok, err := c.GamesPlayed(ctx, group)
		if err != nil || !ok {
			t.Fatalf("games played: %v %v", ok, err)
		}
		t.Logf("/groupstats:\n%s", GroupStats(g, n))
		live, err := c.LiveGame(ctx, group)
		t.Logf("/live: %v / err=%v", LiveGame(live), err)
	}
	if player != 0 {
		st, err := c.PlayerStats(ctx, player)
		if err != nil || st == nil {
			t.Fatalf("player stats: %v %v", st, err)
		}
		t.Logf("/stats:\n%s", PlayerStats("player", st))
		sum, err := c.PlayerSummary(ctx, player, group)
		if err != nil {
			t.Fatal(err)
		}
		t.Logf("card:\n%s", Card(CardUser{ID: player, Name: "player"}, CardStats{Enabled: true, Summary: sum}, "//", time.Now()))
	}
	if s, err := c.PlayerStats(ctx, 1); s != nil || err != nil {
		t.Errorf("unknown player should be (nil, nil): %v %v", s, err)
	}
}
