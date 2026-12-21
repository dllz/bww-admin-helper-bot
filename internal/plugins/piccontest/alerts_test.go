package piccontest

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/go-telegram/bot/models"

	"github.com/dllz/bww-admin-helper-bot/internal/aicheck"
	"github.com/dllz/bww-admin-helper-bot/internal/plugin"
)

func TestAlertWhenChecksRunOut(t *testing.T) {
	p, h, checker := setup(t)
	run(p, "startcontest", "Wolf")
	checker.result = aicheck.Result{Err: "used up", Spent: aicheck.SpentDay}
	user := int64(0)
	next := func() {
		user++
		enter(t, p, h, user, int(user)+10)
		p.Process(ctx)
	}
	ask := func(args string) {
		p.cmdAlerts(ctx, &plugin.Call{Msg: &models.Message{Chat: models.Chat{ID: -1009}, From: &models.User{ID: 77, FirstName: "D <x>"}}, Args: args})
	}
	next()
	if len(h.alerts) != 0 {
		t.Fatal("nobody asked for it")
	}

	h.sendErr = errors.New("forbidden")
	if ask(""); !strings.Contains(last(h.replies), "press <b>Start</b>") || p.alerts(ctx).User != 0 {
		t.Fatal(last(h.replies))
	}
	h.sendErr = nil
	ask("")
	if len(h.alerts) != 1 || h.alerts[0].to != 77 {
		t.Fatalf("%+v", h.alerts)
	}

	h.sendErr = errors.New("down")
	next()
	h.sendErr = nil
	next() // tried again
	next() // but told only once
	if len(h.alerts) != 2 || h.alerts[1].to != 77 || !strings.Contains(h.alerts[1].text, "for today are used up") {
		t.Fatalf("%+v", h.alerts)
	}
	h.now = h.now.Add(24 * time.Hour)
	next()
	if len(h.alerts) != 3 {
		t.Fatal("a new day is a new message")
	}
	checker.result.Spent = aicheck.SpentMonth
	next()
	h.now = h.now.Add(24 * time.Hour)
	next()
	if len(h.alerts) != 4 || !strings.Contains(h.alerts[3].text, "this month") {
		t.Fatalf("%+v", h.alerts[3:])
	}
	ask("off")
	h.now = h.now.Add(40 * 24 * time.Hour)
	next()
	if len(h.alerts) != 4 {
		t.Fatal("still on")
	}
}
