package main

import (
	"log/slog"
	"testing"

	"github.com/dllz/bww-admin-helper-bot/internal/app"
	"github.com/dllz/bww-admin-helper-bot/internal/config"
	"github.com/dllz/bww-admin-helper-bot/internal/plugin"
	"github.com/dllz/bww-admin-helper-bot/internal/plugins/events"
	"github.com/dllz/bww-admin-helper-bot/internal/plugins/piccontest"
	"github.com/dllz/bww-admin-helper-bot/internal/plugins/pinner"
)

func TestLinkPlugins(t *testing.T) {
	c := piccontest.New()
	linkPlugins([]plugin.Plugin{c})
	if c.FollowsSpecials() {
		t.Fatal("linked without the events plugin")
	}
	linkPlugins([]plugin.Plugin{c, events.New(nil)})
	if !c.FollowsSpecials() {
		t.Fatal("not linked")
	}
}

func TestLinkPinner(t *testing.T) {
	e := events.New(nil)
	linkPlugins([]plugin.Plugin{e, pinner.New()})
	if !e.PinsWith() {
		t.Fatal("not linked")
	}
}

func TestAllPlugins(t *testing.T) {
	if got := pluginNames([]string{"events"}); len(got) != 1 || got[0] != "events" {
		t.Fatal(got)
	}
	got := pluginNames([]string{"events", "all"})
	if len(got) != len(available) {
		t.Fatal(got)
	}
	a := app.New(nil, nil, nil, config.Config{}, "bot", slog.Default())
	if err := enablePlugins(a, config.Config{Plugins: []string{"all"}}); err != nil {
		t.Fatal(err) // such as two plugins with the same command
	}
}
