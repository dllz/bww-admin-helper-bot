package events

import (
	"errors"
	"fmt"
	"html"
	"regexp"
	"slices"
	"strings"
	"unicode"

	"golang.org/x/text/unicode/norm"

	"github.com/dllz/bww-admin-helper-bot/internal/forms"
)

const (
	maxName  = 32
	maxNames = 90 // Telegram allows 100 buttons on a message
	slot     = "…"
)

var (
	reSlot    = regexp.MustCompile(`(?i)\.{2,}|…|_{2,}|[<\[(](?:your\s+)?(?:name|something|anything|\w+ name)[>\])]|\b(?:something|anything|smth|whatever)\b`)
	reYesOnly = regexp.MustCompile(`(?i)^\W*(yes|yep|yeah|ya|sure|ok|okay|they do)\W*$`)
	// a sentence that points to a list, without the list
	reNoList = regexp.MustCompile(`(?i)\b(?:(?:below|following|attached|this|the)\s+list|list\s+(?:below|of\s+names)|names?\s+below)\b`)
	reRename = regexp.MustCompile(`(?i)\b(?:chang\w*|set|renam\w*|put)\b[^.\n]{0,20}?\bnames?\s+(?:to|as|into)\s+([^\n]+)`)
)

var (
	errNoList   = errors.New("That mentions a list, but the names themselves aren't in it. Send them one per line, at least 3.")
	reAboutName = regexp.MustCompile(`(?i)\b(?:nick|user)?names?\b`)
)

// underHeading takes a list of short lines from under a sentence that announces it.
func underHeading(text string) (heading string, names []string) {
	var lines []string
	for _, l := range strings.Split(text, "\n") {
		if l = strings.TrimSpace(l); l != "" {
			lines = append(lines, l)
		}
	}
	if len(lines) < 4 || !reNoList.MatchString(lines[0]) {
		return "", nil
	}
	for _, l := range lines[1:] {
		if m := reItem.FindStringSubmatch(l); m != nil {
			l = m[1]
		}
		if len(strings.Fields(l)) > 4 || len([]rune(l)) > maxName {
			return "", nil
		}
		names = append(names, l)
	}
	return lines[0], names
}

// isTheme reports whether the names are only described, not a pattern or a list.
func (d *Details) isTheme() bool { return d.Names != "" && !strings.Contains(d.Names, slot) }

// setNames reads a pattern, a theme or a list of names.
func (d *Details) setNames(value string) error {
	if list, _ := listItems(value, true); list != nil {
		return d.setList(list)
	}
	value = strings.Join(strings.Fields(value), " ")
	if reYesOnly.MatchString(value) {
		return errors.New("Which names? Send a pattern like <code>Krissy's ...</code>, a theme like <code>any movie villain</code>, or the list of names.")
	}
	if reNoList.MatchString(value) {
		return errNoList
	}
	if len([]rune(value)) > 100 {
		return errors.New("That's too long. Send a pattern like <code>Krissy's ...</code>, or a short theme.")
	}
	if loc := reSlot.FindStringIndex(value); loc != nil {
		before, after := strings.TrimSpace(value[:loc[0]]), strings.TrimSpace(value[loc[1]:])
		if key(before)+key(after) == "" {
			return errors.New("That has only the player's part. What do the names have in common?")
		}
		value = strings.TrimSpace(before + " " + slot + " " + after)
	}
	d.Names, d.List = value, nil
	return nil
}

func (d *Details) setList(list []string) error {
	seen, out := map[string]bool{}, []string{}
	for _, n := range list {
		n = strings.Join(strings.Fields(n), " ")
		if len([]rune(n)) > maxName {
			return fmt.Errorf("<b>%s</b> is too long: names can be up to %d characters.", html.EscapeString(n), maxName)
		}
		if k := exactKey(n); k != "" && !seen[k] {
			seen[k] = true
			out = append(out, n)
		}
	}
	if len(out) > maxNames {
		return fmt.Errorf("That's %d names, I can handle up to %d.", len(out), maxNames)
	}
	if len(out) == 0 {
		return errors.New("I couldn't find names in that list.")
	}
	d.Names, d.List = "", out
	return nil
}

// guessNames finds the name change in the side notes: "change name to krissy's something".
func guessNames(notes string) string {
	m := reRename.FindStringSubmatch(notes)
	if m == nil {
		return ""
	}
	var d Details
	if d.setNames(strings.TrimRight(m[1], ". ")) != nil || !strings.Contains(d.Names, slot) {
		return ""
	}
	r := []rune(d.Names)
	return string(unicode.ToUpper(r[0])) + string(r[1:])
}

// lookalikes maps characters people swap to make a taken name pass as a new one.
var lookalikes = map[rune]rune{
	'0': 'o', '1': 'i', 'l': 'i', '|': 'i', '!': 'i', '3': 'e', '4': 'a', '@': 'a', '5': 's', '$': 's', '7': 't',
	'а': 'a', 'е': 'e', 'о': 'o', 'р': 'p', 'с': 'c', 'х': 'x', 'у': 'y', 'і': 'i', 'к': 'k', 'м': 'm', 'т': 't', 'в': 'b', 'н': 'h',
	'ı': 'i', 'ø': 'o', 'ł': 'i',
}

// key is what is left of a name for comparing: no case, accents, emoji, spaces or look-alikes.
func key(name string) string { return fold(name, true) }

// exactKey is key without the look-alikes, so names in a list stay apart.
func exactKey(name string) string { return fold(name, false) }

func fold(name string, alike bool) string {
	var b strings.Builder
	for _, r := range norm.NFKD.String(name) {
		r = unicode.ToLower(r)
		if to, ok := lookalikes[r]; ok && alike {
			r = to
		}
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			b.WriteRune(r)
		}
	}
	return b.String()
}

// tooSimilar compares two keys. One different letter is too close, or two in longer names.
func tooSimilar(a, b string) bool {
	if a == b {
		return true
	}
	n := min(len([]rune(a)), len([]rune(b)))
	switch {
	case n <= 2:
		return false
	case n <= 5:
		return forms.Distance(a, b) <= 1
	}
	return forms.Distance(a, b) <= 2
}

// ownPart is the player's part of a name: what's left without the pattern's fixed text.
func (d *Details) ownPart(name string) string {
	before, after, ok := strings.Cut(d.Names, slot)
	if !ok {
		return strings.TrimSpace(name)
	}
	name = trimKey(name, key(before))
	return reversed(trimKey(reversed(name), reversed(key(after))))
}

// trimKey removes the start of name that matches fixed, a key.
func trimKey(name, fixed string) string {
	name = strings.TrimSpace(name)
	if fixed == "" {
		return name
	}
	for i, r := range name {
		end := i + len(string(r))
		if k := key(name[:end]); len(k) >= len(fixed) {
			if k != fixed {
				return name
			}
			return strings.TrimLeftFunc(name[end:], func(r rune) bool { return unicode.IsSpace(r) || r == '\'' || r == '’' })
		}
	}
	return name
}

func reversed(s string) string {
	r := []rune(s)
	for i, j := 0, len(r)-1; i < j; i, j = i+1, j-1 {
		r[i], r[j] = r[j], r[i]
	}
	return string(r)
}

// fullName puts a player's part into the pattern.
func (d *Details) fullName(own string) string {
	if !strings.Contains(d.Names, slot) {
		return own
	}
	return strings.TrimSpace(strings.Replace(d.Names, slot, own, 1))
}

// Booking is one player's name for a special.
type Booking struct {
	UserID int64  `json:"user_id"`
	Player string `json:"player"`
	Name   string `json:"name"`
}

// book gives a player a name, instead of the one they had. The error says why not (HTML).
func (s *Special) book(userID int64, player, typed string) (string, error) {
	typed = strings.Join(strings.Fields(typed), " ")
	name := ""
	if len(s.List) > 0 {
		want := exactKey(reItem.ReplaceAllString(typed, "$1"))
		for i, n := range s.List {
			if exactKey(n) == want || typed == fmt.Sprint(i+1) {
				name = n
				break
			}
		}
		if name == "" {
			return "", errors.New("That name isn't on the list. Pick one of the free names.")
		}
	} else {
		own := s.ownPart(typed)
		if key(own) == "" {
			return "", errors.New("That needs some letters or numbers. Which name do you want?")
		}
		name = s.fullName(own)
		if len([]rune(name)) > maxName {
			return "", fmt.Errorf("<b>%s</b> is too long: names can be up to %d characters.", html.EscapeString(name), maxName)
		}
	}
	for _, b := range s.Booked {
		if b.UserID == userID {
			continue
		}
		if len(s.List) > 0 {
			if exactKey(b.Name) == exactKey(name) {
				return "", fmt.Errorf("<b>%s</b> is already taken. Pick another one.", html.EscapeString(b.Name))
			}
			continue
		}
		if tooSimilar(key(s.ownPart(b.Name)), key(s.ownPart(name))) {
			return "", fmt.Errorf("That's too close to <b>%s</b>, which is taken. Try another one.", html.EscapeString(b.Name))
		}
	}
	s.unbook(userID)
	s.Booked = append(s.Booked, Booking{UserID: userID, Player: player, Name: name})
	return name, nil
}

// bookedBy returns the booking of a name on the list, or nil if it's free.
func (s *Special) bookedBy(name string) *Booking {
	for i := range s.Booked {
		if exactKey(s.Booked[i].Name) == exactKey(name) {
			return &s.Booked[i]
		}
	}
	return nil
}

// mentioned returns which names of the list are in a text, by their place in the list. A name that is
// part of a longer one that is also there doesn't count: "Santa" in "Santa Claus".
func (s *Special) mentioned(text string) []int {
	keys := func(t string) string {
		var out []string
		for _, w := range strings.FieldsFunc(t, func(r rune) bool { return unicode.IsSpace(r) || strings.ContainsRune(",;:!?()\"/", r) }) {
			if k := exactKey(w); k != "" {
				out = append(out, k)
			}
		}
		return " " + strings.Join(out, " ") + " "
	}
	in := keys(text)
	order := make([]int, len(s.List))
	for i := range order {
		order[i] = i
	}
	slices.SortStableFunc(order, func(a, b int) int { return len(s.List[b]) - len(s.List[a]) })
	var out []int
	for _, i := range order {
		if k := keys(s.List[i]); strings.TrimSpace(k) != "" && strings.Contains(in, k) {
			in = strings.ReplaceAll(in, k, " | ")
			out = append(out, i)
		}
	}
	return out
}

func (s *Special) booking(userID int64) *Booking {
	for i := range s.Booked {
		if s.Booked[i].UserID == userID {
			return &s.Booked[i]
		}
	}
	return nil
}

func (s *Special) unbook(userID int64) bool {
	for i := range s.Booked {
		if s.Booked[i].UserID == userID {
			s.Booked = append(s.Booked[:i], s.Booked[i+1:]...)
			return true
		}
	}
	return false
}

// freeLines is the part of a message with the names that can still be booked. It's empty without a list.
func (s *Special) freeLines() []string {
	names, _ := s.free()
	if len(names) == 0 {
		return nil
	}
	lines := []string{"", "Still free:"}
	for _, n := range names {
		lines = append(lines, "• "+esc(n))
	}
	return lines
}

// free lists the names of a list nobody has booked, with their place in it.
func (s *Special) free() (names []string, at []int) {
	taken := map[string]bool{}
	for _, b := range s.Booked {
		taken[exactKey(b.Name)] = true
	}
	for i, n := range s.List {
		if !taken[exactKey(n)] {
			names, at = append(names, n), append(at, i)
		}
	}
	return names, at
}
