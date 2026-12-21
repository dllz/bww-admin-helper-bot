package events

import (
	"testing"
	"time"
)

var testNow = time.Date(2026, 11, 13, 9, 0, 0, 0, time.UTC) // a Friday

func TestScan(t *testing.T) {
	for _, c := range []struct {
		text, date, clock, zone string
		offset                  int
	}{
		{"24th November 2026", "2026-11-24", "", "", 0},
		{"12pm GMT 0", "", "12:00", "GMT 0", 0},
		{"10 PM IST", "", "22:00", "IST", 330},
		{"25th December", "2026-12-25", "", "", 0},
		{"24 nov 12pm gmt", "2026-11-24", "12:00", "GMT 0", 0},
		{"12pm gmt 24 nov", "2026-11-24", "12:00", "GMT 0", 0},
		{"07/11/2027 18:30 UTC+2", "2027-11-07", "18:30", "UTC+2", 120},
		{"nov 24, 6.30 pm cet", "2026-11-24", "18:30", "CET", 60},
		{"24.11.2026 at 18:30", "2026-11-24", "18:30", "", 0},
		{"5 january", "2027-01-05", "", "", 0},
		{"24 novmber", "2026-11-24", "", "", 0},
		{"31 february", "", "", "", 0},
		{"tomorrow at noon gmt", "2026-11-14", "12:00", "GMT 0", 0},
		{"next tuesday noon gmt", "2026-11-17", "12:00", "GMT 0", 0},
		{"friday", "2026-11-20", "", "", 0},
		{"8pm +5:30", "", "20:00", "GMT+5:30", 330},
		{"8pm GMT-3", "", "20:00", "GMT-3", -180},
		{"2026-12-01", "2026-12-01", "", "", 0},
		{"12am UTC", "", "00:00", "UTC 0", 0},
		{"13pm", "", "", "", 0},
		{"no thief or tanner, eat cookies", "", "", "", 0},
		{"Krissy 2k gamez special", "", "", "", 0},
		{"we may play 2 games", "", "", "", 0},
		{"6 pm est", "", "18:00", "EST", -300},
	} {
		w := scan(c.text, testNow, false)
		if w.date != c.date || w.clock != c.clock || w.zone != c.zone || w.offset != c.offset {
			t.Errorf("%q: %+v", c.text, w)
		}
	}
	if w := scan("+2", testNow, true); w.zone != "GMT+2" || w.offset != 120 {
		t.Errorf("+2: %+v", w)
	}
	if w := scan("18 cet", testNow, true); w.clock != "18:00" || w.zone != "CET" {
		t.Errorf("18 cet: %+v", w)
	}
	if w := scan("at 12pm GMT 0 please", testNow, true); w.rest != "at please" {
		t.Errorf("rest %q", w.rest)
	}
}

func TestNice(t *testing.T) {
	for in, want := range map[string]string{"2026-11-24": "24th November 2026", "2026-11-01": "1st November 2026", "2026-11-12": "12th November 2026",
		"2026-11-22": "22nd November 2026", "2026-11-03": "3rd November 2026"} {
		if got := niceDate(in); got != want {
			t.Error(got)
		}
	}
	if niceClock("12:00") != "12pm" || niceClock("18:30") != "6:30pm" || niceClock("00:00") != "12am" {
		t.Error("clock")
	}
}
