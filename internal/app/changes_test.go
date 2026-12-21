package app

import (
	"context"
	"strings"
	"testing"
)

func TestAnnounceChanges(t *testing.T) {
	old := changes
	t.Cleanup(func() { changes = old })
	changes = []change{{1, []string{"one"}}, {2, []string{"two"}}}
	e := newEnv(t, false)
	ctx := context.Background()

	e.app.AnnounceChanges(ctx)
	if s := e.tg.lastSend(); len(e.tg.sends) != 1 || e.tg.sends[0].ChatID != any(support) || !strings.Contains(s, "• two") || strings.Contains(s, "one") {
		t.Fatalf("first time: %d %q", len(e.tg.sends), s)
	}
	e.app.AnnounceChanges(ctx)
	if len(e.tg.sends) != 1 {
		t.Fatal("a restart isn't an update")
	}

	trust(t, e, other)
	changes = append(changes, change{3, []string{"three"}}, change{4, []string{"four"}})
	e.app.AnnounceChanges(ctx)
	if s := e.tg.lastSend(); len(e.tg.sends) != 2 || e.tg.sends[1].ChatID != any(int64(other)) || !strings.HasSuffix(s, "• three\n• four") {
		t.Fatalf("%d %q", len(e.tg.sends), s)
	}
}

func TestChangesAreInOrder(t *testing.T) {
	for i, c := range changes {
		if c.N != i+1 || len(c.Lines) == 0 {
			t.Errorf("entry %d has number %d and %d lines", i+1, c.N, len(c.Lines))
		}
	}
}
