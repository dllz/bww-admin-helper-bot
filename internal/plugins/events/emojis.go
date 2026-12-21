package events

import (
	"errors"
	"strings"
	"unicode"
)

// fEmojis isn't a field of the form: staff use it to give a special the emojis of a message.
const fEmojis = "emojis"

const (
	maxEmojis = 20     // characters, some emojis have several
	joiner    = 0x200d // makes one emoji out of several
	variation = 0xfe0f // asks for the coloured version
)

// defaultIcons go before the lines of a post, unless the sender used their own.
var defaultIcons = map[string]string{fDate: "📅", fTime: "🕙", fMode: "🎮", fLanguage: "🧸", fDisabled: "🚫", fNotes: "📝", fNames: "🎭"}

// keepEmojis remembers the emojis someone put before the labels, and after the date and time. Those
// after other values are part of the value. It reports whether there were any.
func (d *Details) keepEmojis(text string) bool {
	found := false
	keep := func(to *map[string]string, field, emojis string) {
		if emojis == "" || len([]rune(emojis)) > maxEmojis {
			return
		}
		if *to == nil {
			*to = map[string]string{}
		}
		(*to)[field], found = emojis, true
	}
	plain := func(r rune) bool { return unicode.IsLetter(r) || unicode.IsDigit(r) }
	for _, line := range splitLabelled(text) {
		field, value, ok := label(line, startsWithSymbol(line))
		if !ok || field == fText || field == fZone {
			continue
		}
		if field == fWhen {
			field = fDate
		}
		if i := strings.IndexFunc(line, plain); i > 0 {
			keep(&d.Icons, field, onlyEmojis(line[:i]))
		}
		if i := strings.LastIndexFunc(value, plain); i >= 0 && (field == fDate || field == fTime) {
			keep(&d.Tails, field, onlyEmojis(value[i:]))
		}
	}
	return found
}

// onlyEmojis drops everything but emojis from the text around a label or value.
func onlyEmojis(s string) string {
	symbols := false
	s = strings.Map(func(r rune) rune {
		switch {
		case r > unicode.MaxLatin1 && unicode.In(r, unicode.So, unicode.Sk):
			symbols = true
			return r
		case r == joiner || r == variation:
			return r
		}
		return -1
	}, s)
	if !symbols {
		return ""
	}
	return s
}

// icon is what goes before a line of the post.
func (d *Details) icon(field string) string {
	s := d.Icons[field]
	if s == "" {
		s = defaultIcons[field]
	}
	if s == "" {
		return ""
	}
	return s + " "
}

func (d *Details) setEmojis(value string) error {
	if reNo.MatchString(value) {
		d.Icons, d.Tails, d.Premium = nil, nil, nil
		return nil
	}
	if !d.keepEmojis(value) {
		return errors.New("I found no emojis there. Paste the whole message, with lines like <code>🎄 Mode : Mighty</code>.")
	}
	d.Premium = nil // those of the new message are added after this
	return nil
}
