package app

import (
	"context"
	"strings"
	"testing"
)

func TestCleanupRemovesOnlyScanNotes(t *testing.T) {
	cleanupPace = 0
	e := newEnv(t, false)
	ctx := context.Background()
	_ = e.st.SaveTopic(ctx, 100, "Yuno | @Unlucky_shit")
	note := notePrefix + "helperbot. It links to the user automatically…"
	e.tg.own = map[int]string{
		101: note,
		103: "🔓 Ticket reopened: the user wrote again.", // another bot message: keep
		105: note,
		107: "card", // a tracked card: never probed
	}
	_, _ = e.st.UpsertUser(ctx, 9, "x", "", "")
	_ = e.st.SetThread(ctx, 9, 50)
	_ = e.st.SetCardMsg(ctx, 9, 107)

	e.handle(inGeneral(110, "/cleanupnotes"))
	e.app.Wait()

	if len(e.tg.deleted) != 2 || e.tg.deleted[0] != 101 || e.tg.deleted[1] != 105 {
		t.Fatalf("deleted %v, want [101 105]", e.tg.deleted)
	}
	// probes on 101..109 except the card (107) = 8; plus one button removal on 103
	if e.tg.markupEdit != 9 {
		t.Fatalf("markup edits: %d", e.tg.markupEdit)
	}
	if !strings.Contains(e.tg.edits[len(e.tg.edits)-1].Text, "removed 2 notes") {
		t.Fatalf("status: %q", e.tg.edits[len(e.tg.edits)-1].Text)
	}
}

func TestScanDeletesItsNotes(t *testing.T) {
	fastScan(t)
	e := newEnv(t, false)
	e.tg.forum = map[int]string{25: "Ann | @ann_w", 20: "Rules"}
	e.tg.nextID = 30 - 1000
	if err := e.app.scanTopics(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(e.tg.deleted) != 2 {
		t.Fatalf("every note should be deleted, got %v", e.tg.deleted)
	}
}
