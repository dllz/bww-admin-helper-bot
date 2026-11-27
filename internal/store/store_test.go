package store

import (
	"context"
	"path/filepath"
	"testing"
)

func open(t *testing.T) *Store {
	t.Helper()
	s, err := Open(context.Background(), filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return s
}

func TestTicketLifecycle(t *testing.T) {
	ctx := context.Background()
	s := open(t)
	tk, err := s.UpsertUser(ctx, 42, "Ann", "ann", "en")
	if err != nil || tk.ThreadID != 0 || tk.Closed {
		t.Fatalf("new ticket: %+v %v", tk, err)
	}
	must(t, s.SetThread(ctx, 42, 7))
	must(t, s.SetCardMsg(ctx, 42, 99))
	if tk, _ := s.TicketByThread(ctx, 7); tk == nil || tk.UserID != 42 || tk.CardMsgID != 99 {
		t.Fatalf("by thread: %+v", tk)
	}
	must(t, s.SetClosed(ctx, 42, true))
	must(t, s.SetThread(ctx, 42, 8)) // new topic reopens and resets the card
	tk, _ = s.UpsertUser(ctx, 42, "Ann B", "", "")
	if tk.ThreadID != 8 || tk.Closed || tk.CardMsgID != 0 || tk.FullName != "Ann B" || tk.Language != "en" {
		t.Fatalf("after reopen: %+v", tk)
	}
	if tk, _ := s.TicketByThread(ctx, 0); tk != nil {
		t.Fatal("thread 0 must not match")
	}
}

func TestBansWithoutTicket(t *testing.T) {
	ctx := context.Background()
	s := open(t)
	must(t, s.Ban(ctx, 555, "spam", 1))
	if b, _ := s.GetBan(ctx, 555); b == nil || b.Reason != "spam" {
		t.Fatalf("ban: %+v", b)
	}
	bans, names, err := s.Bans(ctx, 10)
	if err != nil || len(bans) != 1 || names[0] != "" {
		t.Fatalf("list: %v %v %v", bans, names, err)
	}
	if ok, _ := s.Unban(ctx, 555); !ok {
		t.Fatal("unban should report a removed ban")
	}
	if ok, _ := s.Unban(ctx, 555); ok {
		t.Fatal("second unban should report nothing removed")
	}
}

func TestCounts(t *testing.T) {
	ctx := context.Background()
	s := open(t)
	_, _ = s.UpsertUser(ctx, 1, "a", "", "")
	_, _ = s.UpsertUser(ctx, 2, "b", "", "")
	must(t, s.SetThread(ctx, 1, 10))
	must(t, s.SetThread(ctx, 2, 11))
	must(t, s.Ban(ctx, 2, "", 0))
	c, err := s.Counts(ctx)
	if err != nil || c != (Counts{Total: 2, Open: 1, Banned: 1}) {
		t.Fatalf("counts: %+v %v", c, err)
	}
}

func TestLinks(t *testing.T) {
	ctx := context.Background()
	s := open(t)
	must(t, s.Link(ctx, 5, 100, 900))
	if id, _ := s.TopicMsgFor(ctx, 5, 100); id != 900 {
		t.Fatalf("topic msg: %d", id)
	}
	if uid, mid, _ := s.UserMsgFor(ctx, 900); uid != 5 || mid != 100 {
		t.Fatalf("user msg: %d %d", uid, mid)
	}
	if id, _ := s.TopicMsgFor(ctx, 6, 100); id != 0 {
		t.Fatal("other user must not match")
	}
}

func TestReopenKeepsData(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "t.db")
	s, err := Open(ctx, path)
	must(t, err)
	_, _ = s.UpsertUser(ctx, 1, "a", "", "")
	_ = s.Close()
	s, err = Open(ctx, path) // migrations must not rerun
	must(t, err)
	defer s.Close()
	if tk, _ := s.TicketByUser(ctx, 1); tk == nil {
		t.Fatal("data lost after reopen")
	}
}

func TestTopicsAndClaim(t *testing.T) {
	ctx := context.Background()
	s := open(t)
	must(t, s.SaveTopic(ctx, 50, "Beck | @craewm"))
	must(t, s.SaveTopic(ctx, 51, "Yuno | @Unlucky_shit"))
	must(t, s.SaveTopic(ctx, 50, "Beck | @craewm (renamed)"))
	if n, _ := s.TopicName(ctx, 50); n != "Beck | @craewm (renamed)" {
		t.Fatalf("name: %q", n)
	}
	_, _ = s.UpsertUser(ctx, 1, "Beck", "craewm", "")
	byName := func(want string) func(string) bool {
		return func(n string) bool { return len(n) >= len(want) && n[:len(want)] == want }
	}
	if id, _ := s.UnclaimedTopic(ctx, byName("Beck")); id != 50 {
		t.Fatalf("unclaimed: %d", id)
	}
	must(t, s.ClaimThread(ctx, 1, 50))
	if id, _ := s.UnclaimedTopic(ctx, byName("Beck")); id != 0 {
		t.Fatal("claimed topic still offered")
	}
	// moving the topic to another user unlinks the first
	_, _ = s.UpsertUser(ctx, 2, "Other", "", "")
	must(t, s.ClaimThread(ctx, 2, 50))
	if tk, _ := s.TicketByUser(ctx, 1); tk.ThreadID != 0 {
		t.Fatalf("old owner still linked: %+v", tk)
	}
	if tk, _ := s.TicketByUsername(ctx, "CRAEWM"); tk == nil || tk.UserID != 1 {
		t.Fatalf("by username: %+v", tk)
	}
}

func TestSettings(t *testing.T) {
	ctx := context.Background()
	s := open(t)
	must(t, s.SetSetting(ctx, "a", "1"))
	must(t, s.SetSetting(ctx, "a", "2"))
	must(t, s.SetSetting(ctx, "b", "x"))
	must(t, s.SetSetting(ctx, "b", ""))
	m, err := s.Settings(ctx)
	if err != nil || len(m) != 1 || m["a"] != "2" {
		t.Fatalf("settings: %v %v", m, err)
	}
}

func TestPluginData(t *testing.T) {
	ctx := context.Background()
	s := open(t)
	must(t, s.PluginSet(ctx, "p", "check:1", "a"))
	must(t, s.PluginSet(ctx, "p", "check:2", "b"))
	must(t, s.PluginSet(ctx, "p", "other", "c"))
	must(t, s.PluginSet(ctx, "q", "check:3", "d"))
	m, err := s.PluginList(ctx, "p", "check:")
	if err != nil || len(m) != 2 || m["check:2"] != "b" {
		t.Fatalf("list: %v %v", m, err)
	}
	must(t, s.PluginDelete(ctx, "p", "check:1"))
	if _, ok, _ := s.PluginGet(ctx, "p", "check:1"); ok {
		t.Fatal("not deleted")
	}
	if v, ok, _ := s.PluginGet(ctx, "q", "check:3"); !ok || v != "d" {
		t.Fatal("plugins must be isolated")
	}
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}
