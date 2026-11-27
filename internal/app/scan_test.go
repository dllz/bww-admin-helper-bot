package app

import (
	"context"
	"strings"
	"testing"
	"time"
)

func fastScan(t *testing.T) {
	old := scanTiming
	scanTiming.pace, scanTiming.statusEvery = 0, time.Hour
	t.Cleanup(func() { scanTiming = old })
}

func TestScanLearnsOldTopicsAndUserIsMatched(t *testing.T) {
	fastScan(t)
	e := newEnv(t, false)
	e.tg.forum = map[int]string{25: "🟢 Ann | @ann_w", 20: "Rules", 10: "Beck | @craewm"}
	e.tg.nextID = 30 - 1000 // fake IDs are 1000+n: the status message gets ID 31, so IDs 30..2 are checked
	ctx := context.Background()

	if err := e.app.scanTopics(ctx); err != nil {
		t.Fatal(err)
	}
	for id, want := range e.tg.forum {
		if got, _ := e.st.TopicName(ctx, id); got != want {
			t.Errorf("topic %d: got %q want %q", id, got, want)
		}
	}
	if e.tg.actions != 29 {
		t.Errorf("expected 29 typing probes, got %d", e.tg.actions)
	}
	if len(e.tg.deleted) != 1 {
		t.Errorf("only the note in the team topic should be deleted, got %v", e.tg.deleted)
	}
	if !strings.Contains(e.tg.edits[len(e.tg.edits)-1].Text, "Found 2 old ticket topics") {
		t.Errorf("final status: %q", e.tg.edits[len(e.tg.edits)-1].Text)
	}
	if m, _ := e.st.Settings(ctx); m[keyScanDone] != "1" {
		t.Error("scan not marked done")
	}

	// Ann's first message goes to her old topic.
	e.tg.forum = nil
	e.handle(dm(10, "hi"))
	if len(e.tg.topics) != 0 || ticket(t, e).ThreadID != 25 {
		t.Fatalf("not matched to old topic: %+v", ticket(t, e))
	}
	// A finished scan does not start again.
	e.app.StartTopicScan(ctx)
	e.app.Wait()
	if e.tg.actions != 29 {
		t.Error("scan ran again after finishing")
	}
}

func TestScanResumesFromSavedPosition(t *testing.T) {
	fastScan(t)
	e := newEnv(t, false)
	e.tg.forum = map[int]string{25: "Ann | @ann_w", 10: "Beck | @craewm"}
	e.tg.nextID = 30 - 1000
	ctx := context.Background()
	_ = e.st.SetSetting(ctx, keyScanNext, "15")
	if err := e.app.scanTopics(ctx); err != nil {
		t.Fatal(err)
	}
	if n, _ := e.st.TopicName(ctx, 25); n != "" {
		t.Error("should not re-check IDs above the saved position")
	}
	if n, _ := e.st.TopicName(ctx, 10); n == "" {
		t.Error("topic 10 not found")
	}
}

func TestScanStopsOnUnexpectedAnswers(t *testing.T) {
	fastScan(t)
	e := newEnv(t, false)
	e.tg.forum = map[int]string{25: "a | @aaaaa", 20: "b | @bbbbb", 15: "c | @ccccc", 10: "d | @ddddd"}
	e.tg.badAnswer = true
	e.tg.nextID = 30 - 1000
	if err := e.app.scanTopics(context.Background()); err == nil {
		t.Fatal("expected the scan to stop")
	}
	if len(e.tg.deleted) != 3 {
		t.Fatalf("misplaced notes must be deleted, got %v", e.tg.deleted)
	}
	if !strings.Contains(e.tg.edits[len(e.tg.edits)-1].Text, "Stopped") {
		t.Fatalf("status: %q", e.tg.edits[len(e.tg.edits)-1].Text)
	}
}
