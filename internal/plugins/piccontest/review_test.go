package piccontest

import (
	"errors"
	"strings"
	"testing"
)

// contestOf starts a contest with a picture of each of the players 1 to n.
func contestOf(t *testing.T, n int) (*Plugin, *fakeHost, *fakeChecker) {
	t.Helper()
	p, h, checker := setup(t)
	run(p, "startcontest", "Wolf")
	for i := 1; i <= n; i++ {
		enter(t, p, h, int64(i), 10*i)
	}
	p.Process(ctx)
	return p, h, checker
}

func TestEliminateAndPutBack(t *testing.T) {
	p, h, checker := contestOf(t, 2)
	post := h.pictures[0]
	press(t, p, 7, post, "4 ⭐")
	if got := press(t, p, 7, post, "Eliminate"); !strings.Contains(got, "Eliminated #1") {
		t.Fatal(got)
	}
	if len(h.deleted) != 1 || h.deleted[0] != post.id {
		t.Fatalf("must be gone at once: %v", h.deleted)
	}
	if got := press(t, p, 7, post, "Eliminate"); !strings.Contains(got, "any more") {
		t.Fatal(got)
	}
	if got := press(t, p, 1, h.edits[0], "Withdraw"); !strings.Contains(got, "team took") {
		t.Fatal(got)
	}
	run(p, "contestresults", "")
	if s := last(h.replies); !strings.Contains(s, "1 picture") || !strings.Contains(s, "1 eliminated") {
		t.Fatal(s)
	}

	run(p, "contestentries", "out")
	list := last(h.alerts)
	list.to = -1009
	if got := press(t, p, 7, list, "Put back #1"); !strings.Contains(got, "back in") {
		t.Fatal(got)
	}
	if s := last(h.edits).text; !strings.Contains(s, "No pictures are eliminated") {
		t.Fatal(s)
	}
	calls := checker.calls
	p.Process(ctx)
	if len(h.pictures) != 3 || !strings.Contains(last(h.pictures).text, "4.0") || checker.calls != calls {
		t.Fatalf("back with its rating, without a new check: %+v, %d checks", last(h.pictures), checker.calls-calls)
	}
}

func TestPutBackAfterAnotherPicture(t *testing.T) {
	p, h, _ := contestOf(t, 1)
	press(t, p, 7, h.pictures[0], "Eliminate")
	enter(t, p, h, 1, 20) // the player may try another one
	if got := p.putBack(ctx, 1, entryKey(1, 1)); !strings.Contains(got, "another picture") {
		t.Fatal(got)
	}
}

func TestEliminateWhenDeletingFails(t *testing.T) {
	p, h, _ := contestOf(t, 1)
	h.deleteErr = errors.New("message can't be deleted")
	press(t, p, 7, h.pictures[0], "Eliminate")
	c := last(h.captions)
	if !strings.Contains(c.text, "Eliminated</b> by") || len(c.buttons) != 1 {
		t.Fatalf("%+v", c)
	}
	press(t, p, 7, c, "Put back")
	p.Process(ctx)
	if c := last(h.captions); strings.Contains(c.text, "Eliminated") || len(c.buttons) != 6 || len(h.pictures) != 1 {
		t.Fatalf("%+v", c)
	}
}

func TestGoThroughTheEntries(t *testing.T) {
	p, h, _ := contestOf(t, 3)
	run(p, "stopcontest", "")
	run(p, "contestentries", "")
	v := last(h.pictures)
	if !strings.Contains(v.text, "1 of 3") || v.pic.FileID != "pic10" {
		t.Fatalf("%+v", v)
	}
	press(t, p, 7, v, "Next")
	v = last(h.replaced)
	if !strings.Contains(v.text, "2 of 3") || v.pic.FileID != "pic20" {
		t.Fatalf("%+v", v)
	}
	press(t, p, 7, v, "5 ⭐")
	if c := last(h.captions); c.id != v.id || !strings.Contains(c.text, "2 of 3") || !strings.Contains(c.text, "5.0") {
		t.Fatalf("%+v", c)
	}
	press(t, p, 7, v, "Eliminate") // goes on with the next one
	if v = last(h.replaced); !strings.Contains(v.text, "2 of 2") || v.pic.FileID != "pic30" {
		t.Fatalf("%+v", v)
	}
	press(t, p, 7, v, "Next")
	if v = last(h.replaced); !strings.Contains(v.text, "1 of 2") || v.pic.FileID != "pic10" {
		t.Fatalf("around to the first: %+v", v)
	}
	press(t, p, 7, v, "Eliminate")
	press(t, p, 7, last(h.replaced), "Eliminate")
	if c := last(h.captions); !strings.Contains(c.text, "No pictures are left") || !strings.Contains(c.text, "3 eliminated") {
		t.Fatalf("%+v", c)
	}
}
