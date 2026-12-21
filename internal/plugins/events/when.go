package events

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/dllz/bww-admin-helper-bot/internal/forms"
)

const (
	dateLayout = "2006-01-02"
	maxAhead   = 366 * 24 * time.Hour
)

// when is what a text says about a moment. Each part may be missing.
type when struct {
	date   string // 2006-01-02
	clock  string // 15:04
	zone   string // as people know it, e.g. "GMT 0" or "IST"
	offset int    // minutes east of UTC, if zone is set
	rest   string // the text without the date, time and zone
}

func (w when) found() bool { return w.date != "" || w.clock != "" || w.zone != "" }

var months = []string{"january", "february", "march", "april", "may", "june", "july", "august", "september", "october", "november", "december"}

// month reads a month's name, its first letters, or a misspelling. 0 if it isn't one.
func month(s string) time.Month {
	s = strings.ToLower(s)
	if len(s) < 3 {
		return 0
	}
	for i, m := range months {
		if strings.HasPrefix(m, s) || s == "sept" && m == "september" {
			return time.Month(i + 1)
		}
	}
	for i, m := range months {
		allowed := 1
		if len(m) >= 7 {
			allowed = 2
		}
		if len(s) >= 5 && len(m) >= 5 && s[0] == m[0] && forms.Distance(s, m) <= allowed {
			return time.Month(i + 1)
		}
	}
	return 0
}

var weekdays = map[string]time.Weekday{
	"sunday": time.Sunday, "monday": time.Monday, "tuesday": time.Tuesday, "wednesday": time.Wednesday,
	"thursday": time.Thursday, "friday": time.Friday, "saturday": time.Saturday,
	"sun": time.Sunday, "mon": time.Monday, "tue": time.Tuesday, "tues": time.Tuesday, "wed": time.Wednesday,
	"thu": time.Thursday, "thur": time.Thursday, "thurs": time.Thursday, "fri": time.Friday, "sat": time.Saturday,
}

var (
	reISO      = regexp.MustCompile(`\b(\d{4})-(\d{1,2})-(\d{1,2})\b`)
	reNumeric  = regexp.MustCompile(`\b(\d{1,2})(?:/(\d{1,2})(?:/(\d{4}|\d{2}))?|[.-](\d{1,2})[.-](\d{4}|\d{2}))\b`)
	reDayMonth = regexp.MustCompile(`(?i)\b(\d{1,2})(?:st|nd|rd|th)?\s*(?:of\s+)?([a-z]{3,9})\b\.?,?(?:\s*(\d{4})\b)?`)
	reMonthDay = regexp.MustCompile(`(?i)\b([a-z]{3,9})\.?\s+(\d{1,2})(?:st|nd|rd|th)?\b(?:,?\s+(\d{4})\b)?`)
	reRelative = regexp.MustCompile(`(?i)\b(today|tonight|tomorrow|tmrw|tmr)\b`)
	reWeekday  = regexp.MustCompile(`(?i)\b(?:(?:on|this|next|coming)\s+)*(sun|mon|tues?|wed|thu|thurs?|fri|sat|sunday|monday|tuesday|wednesday|thursday|friday|saturday)\b,?`)

	reClock12 = regexp.MustCompile(`(?i)\b(\d{1,2})(?:[:.](\d{2}))?\s*([ap])\.?\s?m\b\.?`)
	reClock24 = regexp.MustCompile(`(?i)\b([01]?\d|2[0-3])[:.h]([0-5]\d)\b`)
	reNoon    = regexp.MustCompile(`(?i)\b(?:12\s+)?(noon|midday|midnight)\b`)
	reHour    = regexp.MustCompile(`\b(1[3-9]|2[0-3])\b`)

	reGMT    = regexp.MustCompile(`(?i)\b(gmt|utc)\b\s*(?:([+−–-])\s*)?(\d{1,2})?(?::?(30|45|00))?\b`)
	reOffset = regexp.MustCompile(`^\s*\(?([+-])(\d{1,2})(?::?(30|45|00))?\b\)?`)
	reZone   = regexp.MustCompile(`(?i)^\s*\(?([a-z]{3,4})\b\)?`)
	reWord   = regexp.MustCompile(`[A-Za-z]+`)
)

// zones are the abbreviations people use, in minutes east of UTC. IST is India's.
var zones = map[string]int{
	"IST": 330, "PKT": 300, "NPT": 345, "BDT": 360, "ICT": 420, "WIB": 420, "SGT": 480, "MYT": 480, "PHT": 480, "HKT": 480,
	"AWST": 480, "JST": 540, "KST": 540, "ACST": 570, "AEST": 600, "AEDT": 660, "NZST": 720, "NZDT": 780,
	"GST": 240, "IRST": 210, "MSK": 180, "TRT": 180, "EAT": 180, "EET": 120, "EEST": 180, "CAT": 120, "SAST": 120,
	"CET": 60, "CEST": 120, "WAT": 60, "BST": 60, "WET": 0, "WEST": 60,
	"BRT": -180, "ART": -180, "EST": -300, "EDT": -240, "CST": -360, "CDT": -300, "MST": -420, "MDT": -360, "PST": -480, "PDT": -420,
}

// ordinary are abbreviations that are also words, so they only count as a zone in capitals.
var ordinary = map[string]bool{"EAT": true, "CAT": true, "WET": true, "WEST": true, "EST": true, "ART": true, "WAT": true, "MST": true}

// scan finds a date, time and time zone in text. whole says the text is an answer to a question about
// them, so weaker hints count too.
func scan(text string, now time.Time, whole bool) when {
	w := when{rest: text}
	w.scanDate(now.UTC())
	after := w.scanClock(whole)
	w.scanZone(after, whole)
	w.rest = strings.Join(strings.Fields(w.rest), " ")
	return w
}

// cut removes rest[i:j] and returns where the text after it now starts.
func (w *when) cut(i, j int) int {
	w.rest = w.rest[:i] + " " + w.rest[j:]
	return i + 1
}

func (w *when) scanDate(now time.Time) {
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC)
	set := func(y, m, d string, mon time.Month) bool {
		day, _ := strconv.Atoi(d)
		if m != "" {
			n, _ := strconv.Atoi(m)
			mon = time.Month(n)
		}
		year, _ := strconv.Atoi(y)
		if len(y) == 2 {
			year += 2000
		}
		if y == "" {
			year = today.Year()
			if t := time.Date(year, mon, day, 0, 0, 0, 0, time.UTC); t.Before(today) {
				year++
			}
		}
		t := time.Date(year, mon, day, 0, 0, 0, 0, time.UTC)
		if mon < 1 || mon > 12 || t.Day() != day || t.Month() != mon {
			return false
		}
		w.date = t.Format(dateLayout)
		return true
	}
	group := func(ix []int, n int) string {
		if ix[2*n] < 0 {
			return ""
		}
		return w.rest[ix[2*n]:ix[2*n+1]]
	}
	if ix := reISO.FindStringSubmatchIndex(w.rest); ix != nil && set(group(ix, 1), group(ix, 2), group(ix, 3), 0) {
		w.cut(ix[0], ix[1])
		return
	}
	if ix := reNumeric.FindStringSubmatchIndex(w.rest); ix != nil {
		m, y := group(ix, 2), group(ix, 3)
		if m == "" {
			m, y = group(ix, 4), group(ix, 5)
		}
		if set(y, m, group(ix, 1), 0) {
			w.cut(ix[0], ix[1])
			return
		}
	}
	for _, ix := range reDayMonth.FindAllStringSubmatchIndex(w.rest, -1) {
		if mon := month(group(ix, 2)); mon != 0 && set(group(ix, 3), "", group(ix, 1), mon) {
			w.cut(ix[0], ix[1])
			return
		}
	}
	// Go doesn't return overlapping matches, so look again from every word.
	for _, at := range reWord.FindAllStringIndex(w.rest, -1) {
		ix := reMonthDay.FindStringSubmatchIndex(w.rest[at[0]:])
		if ix == nil || ix[0] != 0 {
			continue
		}
		for i := range ix {
			if ix[i] >= 0 {
				ix[i] += at[0]
			}
		}
		if mon := month(group(ix, 1)); mon != 0 && set(group(ix, 3), "", group(ix, 2), mon) {
			w.cut(ix[0], ix[1])
			return
		}
	}
	if ix := reRelative.FindStringSubmatchIndex(w.rest); ix != nil {
		day := today
		if strings.HasPrefix(strings.ToLower(group(ix, 1)), "tom") || strings.HasPrefix(strings.ToLower(group(ix, 1)), "tm") {
			day = day.AddDate(0, 0, 1)
		}
		w.date = day.Format(dateLayout)
		w.cut(ix[0], ix[1])
		return
	}
	if ix := reWeekday.FindStringSubmatchIndex(w.rest); ix != nil {
		days := (int(weekdays[strings.ToLower(group(ix, 1))]) - int(today.Weekday()) + 7) % 7
		if days == 0 {
			days = 7
		}
		w.date = today.AddDate(0, 0, days).Format(dateLayout)
		w.cut(ix[0], ix[1])
	}
}

// scanClock returns where the text after the time starts, or -1 if there's no time.
func (w *when) scanClock(whole bool) int {
	if ix := reClock12.FindStringSubmatchIndex(w.rest); ix != nil {
		h, _ := strconv.Atoi(w.rest[ix[2]:ix[3]])
		m := 0
		if ix[4] >= 0 {
			m, _ = strconv.Atoi(w.rest[ix[4]:ix[5]])
		}
		if h >= 1 && h <= 12 && m < 60 {
			h %= 12
			if strings.EqualFold(w.rest[ix[6]:ix[7]], "p") {
				h += 12
			}
			w.clock = fmt.Sprintf("%02d:%02d", h, m)
			return w.cut(ix[0], ix[1])
		}
	}
	if ix := reClock24.FindStringSubmatchIndex(w.rest); ix != nil {
		h, _ := strconv.Atoi(w.rest[ix[2]:ix[3]])
		w.clock = fmt.Sprintf("%02d:%s", h, w.rest[ix[4]:ix[5]])
		return w.cut(ix[0], ix[1])
	}
	if ix := reNoon.FindStringSubmatchIndex(w.rest); ix != nil {
		w.clock = "12:00"
		if strings.EqualFold(w.rest[ix[2]:ix[3]], "midnight") {
			w.clock = "00:00"
		}
		return w.cut(ix[0], ix[1])
	}
	if whole {
		if ix := reHour.FindStringIndex(w.rest); ix != nil {
			w.clock = w.rest[ix[0]:ix[1]] + ":00"
			return w.cut(ix[0], ix[1])
		}
	}
	return -1
}

func (w *when) scanZone(after int, whole bool) {
	if ix := reGMT.FindStringSubmatchIndex(w.rest); ix != nil {
		name, sign := strings.ToUpper(w.rest[ix[2]:ix[3]]), 1
		end, minutes := ix[3], 0
		if ix[6] >= 0 {
			h, _ := strconv.Atoi(w.rest[ix[6]:ix[7]])
			if ix[4] >= 0 && w.rest[ix[4]:ix[5]] != "+" {
				sign = -1
			}
			if h <= 14 {
				minutes, end = h*60, ix[1]
				if ix[8] >= 0 {
					m, _ := strconv.Atoi(w.rest[ix[8]:ix[9]])
					minutes += m
				}
			}
		}
		w.offset = sign * minutes
		w.zone = zoneName(name, w.offset)
		w.cut(ix[0], end)
		return
	}
	if after >= 0 {
		tail := w.rest[after:]
		if ix := reOffset.FindStringSubmatchIndex(tail); ix != nil {
			h, _ := strconv.Atoi(tail[ix[4]:ix[5]])
			m := 0
			if ix[6] >= 0 {
				m, _ = strconv.Atoi(tail[ix[6]:ix[7]])
			}
			if h <= 14 {
				w.offset = h*60 + m
				if tail[ix[2]:ix[3]] == "-" {
					w.offset = -w.offset
				}
				w.zone = zoneName("GMT", w.offset)
				w.cut(after+ix[0], after+ix[1])
				return
			}
		}
		if ix := reZone.FindStringSubmatchIndex(tail); ix != nil {
			if off, ok := zones[strings.ToUpper(tail[ix[2]:ix[3]])]; ok {
				w.zone, w.offset = strings.ToUpper(tail[ix[2]:ix[3]]), off
				w.cut(after+ix[0], after+ix[1])
				return
			}
		}
	}
	for _, ix := range reWord.FindAllStringIndex(w.rest, -1) {
		word := w.rest[ix[0]:ix[1]]
		up := strings.ToUpper(word)
		if off, ok := zones[up]; ok && (word == up || whole && !ordinary[up]) {
			w.zone, w.offset = up, off
			w.cut(ix[0], ix[1])
			return
		}
	}
	if whole && after < 0 && !w.found() {
		if ix := reOffset.FindStringSubmatchIndex(w.rest); ix != nil { // just "+2"
			g := scan("gmt"+strings.TrimSpace(w.rest), time.Now(), false)
			w.zone, w.offset, w.rest = g.zone, g.offset, g.rest
		}
	}
}

// zoneName writes an offset like the specials do: "GMT 0", "GMT+5:30".
func zoneName(name string, minutes int) string {
	if minutes == 0 {
		return name + " 0"
	}
	sign := "+"
	if minutes < 0 {
		sign, minutes = "-", -minutes
	}
	s := fmt.Sprintf("%s%s%d", name, sign, minutes/60)
	if minutes%60 != 0 {
		s += fmt.Sprintf(":%02d", minutes%60)
	}
	return s
}

// niceDate writes "24th November 2026".
func niceDate(date string) string {
	t, err := time.Parse(dateLayout, date)
	if err != nil {
		return date
	}
	suffix := "th"
	if d := t.Day(); d < 11 || d > 13 {
		switch d % 10 {
		case 1:
			suffix = "st"
		case 2:
			suffix = "nd"
		case 3:
			suffix = "rd"
		}
	}
	return fmt.Sprintf("%d%s %s", t.Day(), suffix, t.Format("January 2006"))
}

// niceClock writes "12pm" or "6:30pm".
func niceClock(clock string) string {
	t, err := time.Parse("15:04", clock)
	if err != nil {
		return clock
	}
	if t.Minute() == 0 {
		return t.Format("3pm")
	}
	return t.Format("3:04pm")
}
