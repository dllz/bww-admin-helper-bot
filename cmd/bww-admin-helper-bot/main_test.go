package main

import (
	"testing"

	"github.com/dllz/bww-admin-helper-bot/internal/plugin"
	"github.com/dllz/bww-admin-helper-bot/internal/plugins/events"
	"github.com/dllz/bww-admin-helper-bot/internal/plugins/piccontest"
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
