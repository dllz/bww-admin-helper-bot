package events

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/go-telegram/bot/models"
)

const adminChat = int64(-100999)

func (h *fakeHost) Admins(context.Context, int64) []models.User {
	var out []models.User
	for i := range h.admins {
		out = append(out, models.User{ID: int64(90 + i), FirstName: "Mod"})
	}
	return out
}
func (h *fakeHost) Pin(_ context.Context, _ int64, id int, quiet bool) error {
	if !quiet {
		h.pinned = append(h.pinned, id)
	}
	return nil
}
func (h *fakeHost) Unpin(_ context.Context, _ int64, id int) error {
	h.unpinned = append(h.unpinned, id)
	return nil
}

// soon has an approved special, some time before it starts.
func soon(t *testing.T, left time.Duration) (*test, time.Time) {
	x := setup(t)
	x.h.adminChats, x.h.admins = []int64{adminChat}, 7
	n := x.approved(5, template, "none")
	start, _ := x.p.special(x.ctx, n).start()
	x.h.now = start.Add(-left)
	x.p.Process(x.ctx)
	return x, start
}

func TestReminders(t *testing.T) {
	x, start := soon(t, 31*time.Minute)
	if len(x.to(adminChat))+len(x.to(gameGroup)) != 0 {
		t.Fatal("too early")
	}
	x.h.now = start.Add(-30 * time.Minute)
	x.p.Process(x.ctx)
	x.p.Process(x.ctx)
	posts := x.to(adminChat)
	if len(posts) != 2 || strings.Count(posts[0].text, "tg://user") != 5 || strings.Count(posts[1].text, "tg://user") != 2 {
		t.Fatalf("%+v", posts)
	}
	x.want(posts[0].text, "Krissy 2k gamez special", "starts", "thief, tanner")
	if len(x.to(gameGroup)) != 0 {
		t.Fatal("too early for the players")
	}
	x.h.now = start.Add(-25 * time.Minute)
	x.p.Process(x.ctx)
	x.p.Process(x.ctx)
	msgs := x.to(gameGroup)
	if len(msgs) != 1 || len(x.to(adminChat)) != 2 || len(x.h.pinned) != 1 || x.h.pinned[0] != msgs[0].id {
		t.Fatalf("%+v pinned %v", msgs, x.h.pinned)
	}
	if len(x.h.unpinned) != 0 {
		t.Fatal("unpinned too early")
	}
	x.h.now = start
	x.p.Process(x.ctx)
	x.p.Process(x.ctx)
	if len(x.h.unpinned) != 1 || x.h.unpinned[0] != msgs[0].id {
		t.Fatal(x.h.unpinned)
	}
}

func TestReminderAfterRestartAndMove(t *testing.T) {
	x, _ := soon(t, 10*time.Minute)
	if len(x.to(adminChat)) != 2 || len(x.to(gameGroup)) != 1 {
		t.Fatal("a late reminder is still sent")
	}
	x.staff("editspecial", "1 time 3pm GMT")
	x.p.Process(x.ctx)
	if len(x.h.unpinned) != 1 || len(x.to(gameGroup)) != 1 {
		t.Fatalf("unpinned %v", x.h.unpinned)
	}
	x.want(x.h.edits[len(x.h.edits)-1].text, "was moved")
	x.h.now = time.Date(2026, 11, 24, 14, 40, 0, 0, time.UTC)
	x.p.Process(x.ctx)
	if len(x.to(adminChat)) != 4 || len(x.to(gameGroup)) != 2 {
		t.Fatal("no new reminders for the new time")
	}
	x.press(99, false, "cancelok:1")
	x.p.Process(x.ctx)
	if len(x.h.unpinned) != 2 {
		t.Fatal("still pinned after it was cancelled")
	}
	x.want(x.h.edits[len(x.h.edits)-1].text, "is cancelled")
}
