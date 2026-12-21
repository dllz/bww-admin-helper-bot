package events

import (
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"
	"unicode"

	"github.com/dllz/bww-admin-helper-bot/internal/extract"
	"github.com/dllz/bww-admin-helper-bot/internal/forms"
)

// The fields of a special.
const (
	fTitle    = "title"
	fDate     = "date"
	fTime     = "time"
	fZone     = "zone"
	fMode     = "mode"
	fLanguage = "language"
	fDisabled = "disabled"
	fWhere    = "where"
	fNotes    = "notes"
	fNames    = "names"
	fText     = "text"
	fWhen     = "when" // date, time and zone in one
)

// Details is what players get to see of a special.
type Details struct {
	Title    string   `json:"title,omitempty"`
	Date     string   `json:"date,omitempty"`   // 2006-01-02
	Clock    string   `json:"clock,omitempty"`  // 15:04
	Zone     string   `json:"zone,omitempty"`   // as people know it, e.g. "GMT 0"
	Offset   int      `json:"offset,omitempty"` // the zone's minutes east of UTC
	Mode     string   `json:"mode,omitempty"`
	Language string   `json:"language,omitempty"`
	Disabled string   `json:"disabled,omitempty"`
	Where    string   `json:"where,omitempty"`
	Notes    string   `json:"notes,omitempty"`
	Names    string   `json:"names,omitempty"` // "Krissy's …" (… is the player's part) or a theme; "" if names stay
	List     []string `json:"list,omitempty"`  // names to choose from
	Text     string   `json:"text,omitempty"`  // staff's own text above the channel post

	Icons map[string]string `json:"icons,omitempty"` // field -> the sender's emojis before its label
	Tails map[string]string `json:"tails,omitempty"` // the same, after the date and time

	Premium map[string][]premium `json:"premium,omitempty"` // field -> custom emojis on its line, in order
}

// start is when the special begins; ok is false while the date, time or zone is missing.
func (d *Details) start() (t time.Time, ok bool) {
	if d.Date == "" || d.Clock == "" || d.Zone == "" {
		return t, false
	}
	t, err := time.ParseInLocation(dateLayout+" 15:04", d.Date+" "+d.Clock, time.FixedZone("", d.Offset*60))
	return t.UTC(), err == nil
}

// hasNames reports whether players book a name for the special.
func (d *Details) hasNames() bool { return d.Names != "" || len(d.List) > 0 }

func (d *Details) filled(field string) bool {
	switch field {
	case fTitle:
		return d.Title != ""
	case fDate:
		return d.Date != ""
	case fTime:
		return d.Clock != ""
	case fZone:
		return d.Zone != ""
	case fMode:
		return d.Mode != ""
	case fLanguage:
		return d.Language != ""
	case fDisabled:
		return d.Disabled != ""
	case fWhere:
		return d.Where != ""
	case fNotes:
		return d.Notes != ""
	case fNames:
		return d.hasNames()
	case fText:
		return d.Text != ""
	}
	return false
}

var required = map[string]bool{fTitle: true, fDate: true, fTime: true, fZone: true}

// clear empties an optional field.
func (d *Details) clear(field string) {
	switch field {
	case fMode:
		d.Mode = ""
	case fLanguage:
		d.Language = ""
	case fDisabled:
		d.Disabled = ""
	case fWhere:
		d.Where = ""
	case fNotes:
		d.Notes = ""
	case fNames:
		d.Names, d.List = "", nil
	case fText:
		d.Text = ""
	}
}

var reNo = regexp.MustCompile(`(?i)^\W*(no|none|nope|nothing|nah|n/?a|skip|off|no change|they don'?t|-)\W*$`)

// set fills in a field from what someone typed. The error is a hint for them (HTML).
func (d *Details) set(field, value string, now time.Time) error {
	value = strings.TrimSpace(value)
	if field == fEmojis {
		return d.setEmojis(value)
	}
	if !required[field] && field != fWhen && (reNo.MatchString(value) || value == "" || value == "-") {
		d.clear(field)
		return nil
	}
	text := func(to *string, limit int) error {
		s := strings.Join(strings.Fields(value), " ")
		if field == fNotes || field == fText {
			s = value
		}
		if s == "" {
			return errors.New("That's empty.")
		}
		if n := len([]rune(s)); n > limit {
			return fmt.Errorf("That's %d characters, please keep it under %d.", n, limit)
		}
		*to = s
		return nil
	}
	switch field {
	case fTitle:
		return text(&d.Title, 100)
	case fMode:
		return text(&d.Mode, 60)
	case fLanguage:
		return text(&d.Language, 60)
	case fDisabled:
		return text(&d.Disabled, 200)
	case fWhere:
		return text(&d.Where, 100)
	case fNotes:
		return text(&d.Notes, 600)
	case fText:
		return text(&d.Text, 800)
	case fNames:
		return d.setNames(value)
	case fDate, fTime, fZone, fWhen:
		return d.setWhen(field, value, now)
	}
	return errors.New("I don't know that field.")
}

func (d *Details) setWhen(field, value string, now time.Time) error {
	w := scan(value, now, true)
	if field == fDate || field == fWhen {
		if w.date == "" {
			return errors.New("I couldn't read that date. Send it like <code>24 November</code> or <code>24/11/2026</code>.")
		}
		t, _ := time.Parse(dateLayout, w.date)
		if t.Before(now.UTC().Add(-36 * time.Hour)) { // it may still be that day somewhere
			return errors.New(niceDate(w.date) + " has already passed.")
		}
		if t.After(now.Add(maxAhead)) {
			return errors.New(niceDate(w.date) + " is more than a year away.")
		}
	}
	if (field == fTime || field == fWhen) && w.clock == "" {
		return errors.New("I couldn't read that time. Send it like <code>6pm GMT</code> or <code>18:30 IST</code>.")
	}
	if field == fZone && w.zone == "" {
		return errors.New("I don't know that time zone. Send it like <code>GMT+2</code>, <code>IST</code> or <code>CET</code>.")
	}
	if field == fDate || field == fWhen {
		d.Date = w.date
	}
	if field == fTime || field == fWhen {
		d.Clock = w.clock
	}
	if field != fDate && w.zone != "" {
		d.Zone, d.Offset = w.zone, w.offset
	}
	return nil
}

// --- reading messages without help ---------------------------------------------------

var labels = map[string]string{
	"title": fTitle, "name of event": fTitle, "event name": fTitle, "event title": fTitle, "special title": fTitle, "event": fTitle, "special": fTitle,
	"date": fDate, "day": fDate, "time": fTime, "start time": fTime, "date and time": fWhen, "when": fWhen,
	"time zone": fZone, "timezone": fZone, "zone": fZone,
	"mode": fMode, "game mode": fMode, "gamemode": fMode, "language": fLanguage, "lang": fLanguage,
	"disabled roles": fDisabled, "disabled role": fDisabled, "disabled": fDisabled, "roles disabled": fDisabled, "banned roles": fDisabled,
	"where": fWhere, "place": fWhere, "group": fWhere, "location": fWhere,
	"side notes": fNotes, "side note": fNotes, "sidenotes": fNotes, "notes": fNotes, "note": fNotes,
	"names": fNames, "name": fNames, "name theme": fNames, "name change": fNames, "name list": fNames,
	"text": fText, "announcement": fText, "announcement text": fText,
}

// label splits "🎮 Mode : chaos" into its field and value.
func label(line string, loose bool) (field, value string, ok bool) {
	s := strings.TrimLeftFunc(line, func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) })
	if i := strings.IndexAny(s, ":="); i > 0 && len(strings.Fields(s[:i])) <= 4 && !strings.ContainsAny(s[:i], "0123456789") {
		if field, ok = forms.Match(labels, s[:i]); ok {
			return field, strings.TrimSpace(s[i+1:]), true
		}
	}
	if !loose {
		return "", "", false
	}
	words := strings.Fields(s) // without a colon: "Mode chaos"
	for n := min(3, len(words)-1); n > 0; n-- {
		if field, ok = labels[strings.ToLower(strings.Join(words[:n], " "))]; ok {
			return field, strings.TrimLeft(strings.Join(words[n:], " "), "-– "), true
		}
	}
	return "", "", false
}

// reading is what a message says about a special.
type reading struct {
	found   map[string]string
	labels  int  // how many fields were labelled
	certain bool // nothing in it is left unexplained
}

var (
	reFiller     = regexp.MustCompile(`(?i)^(at|on|the|please|pls|is|it|its|in|around|and|of|for|from|start|starts|starting|time|date|o|clock|\W+)$`)
	reCorrection = regexp.MustCompile(`(?i)^(no|nope|not|actually|change|make|wait|sorry|can|could|what|how|why|when|who|i|hi|hello|hey)\b`)
	reItem       = regexp.MustCompile(`^\s*(?:\d{1,3}\s*[.):-]|[-•*–])\s*(\S.*)$`)
)

// listItems takes a list of names out of a message. plain also accepts lines without numbers or bullets.
func listItems(text string, plain bool) (names []string, rest string) {
	var items, lines, other []string
	for _, l := range strings.Split(text, "\n") {
		l = strings.TrimSpace(l)
		if l == "" {
			continue
		}
		lines = append(lines, l)
		_, _, isLabel := label(l, false)
		if m := reItem.FindStringSubmatch(l); m != nil && !isLabel && len([]rune(m[1])) <= maxName {
			items = append(items, m[1])
		} else {
			other = append(other, l)
		}
	}
	if len(items) >= 3 {
		return items, strings.Join(other, "\n")
	}
	if !plain {
		return nil, text
	}
	if heading, names := underHeading(text); names != nil {
		return names, heading
	}
	short := func(parts []string, words int) bool {
		for _, s := range parts {
			if len(strings.Fields(s)) > words || len([]rune(s)) > maxName {
				return false
			}
		}
		return len(parts) >= 3
	}
	if short(lines, 4) {
		return lines, ""
	}
	if len(lines) == 1 {
		parts := strings.FieldsFunc(lines[0], func(r rune) bool { return r == ',' || r == ';' })
		for i := range parts {
			parts[i] = strings.TrimSpace(parts[i])
		}
		if short(parts, 2) {
			return parts, ""
		}
	}
	return nil, text
}

// read finds fields in a message. asked is the field the person was asked for, or "".
func read(text, asked string, now time.Time) reading {
	r := reading{found: map[string]string{}}
	names, rest := listItems(text, asked == fNames)
	if names != nil {
		r.found[fNames] = strings.Join(names, "\n")
		if strings.TrimSpace(rest) == "" {
			r.certain = true
			return r
		}
	}
	left, last := []string{}, ""
	for _, line := range splitLabelled(rest) {
		field, value, ok := label(line, r.labels > 0 || startsWithSymbol(line))
		switch {
		case ok:
			r.labels++
			last = field
			if field == fDate || field == fTime {
				r.addWhen(field, value, now)
			} else {
				r.found[field] = value
			}
		case strings.TrimSpace(line) == "":
		case last == fNotes || last == fText:
			r.found[last] += "\n" + line
		default:
			left = append(left, strings.TrimSpace(line))
		}
	}
	if heading, list := underHeading(r.found[fNotes]); list != nil && r.found[fNames] == "" {
		r.found[fNotes], r.found[fNames] = heading, strings.Join(list, "\n")
	}
	if r.labels > 0 {
		if r.labels >= 3 && r.found[fTitle] == "" && len(left) > 0 {
			r.found[fTitle], left = left[0], left[1:]
		}
		r.certain = len(left) == 0
		return r
	}
	rest = strings.TrimSpace(rest)
	w := scan(rest, now, asked == fDate || asked == fTime || asked == fZone)
	switch asked {
	case fDate, fTime, fZone, "":
		r.takeWhen(w)
		_, r.certain = r.found[asked]
		for _, word := range strings.Fields(w.rest) {
			r.certain = r.certain && reFiller.MatchString(word)
		}
	default:
		if names != nil {
			r.certain = reNoList.MatchString(rest) // only a sentence announcing the list
			break
		}
		correction := reCorrection.MatchString(rest) && !reNo.MatchString(rest)
		if correction && w.found() {
			r.takeWhen(w)
			break
		}
		r.found[asked] = rest
		long := asked != fNotes && asked != fText
		r.certain = !correction && (!long || w.clock == "" && len(strings.Fields(rest)) <= 6)
	}
	return r
}

// addWhen reads a labelled date or time, which may have the other one in it too.
func (r *reading) addWhen(field, value string, now time.Time) {
	w := scan(value, now, true)
	r.found[field] = value
	if field == fDate && w.clock != "" && r.found[fTime] == "" {
		r.found[fTime] = strings.TrimSpace(w.clock + " " + w.zone)
	}
	if field == fTime && w.date != "" && r.found[fDate] == "" {
		r.found[fDate] = w.date
	}
}

func (r *reading) takeWhen(w when) {
	if w.date != "" {
		r.found[fDate] = w.date
	}
	if w.clock != "" {
		r.found[fTime] = w.clock
	}
	if w.zone != "" {
		r.found[fZone] = w.zone
	}
}

// splitLabelled splits text into lines, and "mode: chaos, language: regular" into one line each.
func splitLabelled(text string) []string {
	var out []string
	for _, line := range strings.Split(text, "\n") {
		parts := strings.Split(line, ",")
		all := len(parts) > 1
		for _, s := range parts {
			_, _, ok := label(s, false)
			all = all && ok
		}
		if all {
			out = append(out, parts...)
		} else {
			out = append(out, line)
		}
	}
	return out
}

func startsWithSymbol(line string) bool {
	for _, r := range strings.TrimSpace(line) {
		return unicode.IsSymbol(r)
	}
	return false
}

// --- for the language model ----------------------------------------------------------

// fDoubt is not a field of the form: it's what the model finds wrong with the names.
const fDoubt = "names_problem"

const formAbout = "Someone plans a special: an event game of the Werewolf game in a Telegram group."

func modelFields(staff bool) []extract.Field {
	fs := []extract.Field{
		{Name: fTitle, Desc: "a short title for the special"},
		{Name: fDate, Desc: "the day, as YYYY-MM-DD. Numeric dates are day first. 'next friday' is the first Friday after today"},
		{Name: fTime, Desc: "the start time, as HH:MM in 24 hours, in the zone they name. Null if it isn't clear whether it's am or pm"},
		{Name: fZone, Desc: "the time zone, only if they name one: as written (GMT, IST, CET) or as GMT+h:mm. If they name a city or country, its offset on that date as GMT+h:mm"},
		{Name: fMode, Desc: "the game mode, e.g. chaos, mighty"},
		{Name: fLanguage, Desc: "the bot's language pack, e.g. regular, secret amnesia"},
		{Name: fDisabled, Desc: "roles that are switched off, separated by commas, e.g. thief, tanner. 'none' if they say no roles are off"},
		{Name: fWhere, Desc: "the group it is played in, e.g. @bworigin"},
		{Name: fNames, Desc: "how players change their name for it: a pattern with ... for the player's own part, e.g. Krissy's ..., or a short theme, e.g. any movie villain. 'no' if they say names stay the same"},
		{Name: fDoubt, Desc: "only if this message says how names change: 'list' if it points to a list of names that isn't in the message, " +
			"'mismatch' if it contradicts the side notes, 'unclear' if players couldn't tell which names fit. Null if it's fine"},
		{Name: fNotes, Desc: "other instructions for the players, including the one about changing names"},
	}
	if staff {
		fs = append(fs, extract.Field{Name: fText, Desc: "extra text for the announcement, only if they say it is meant for that"})
	}
	return fs
}
