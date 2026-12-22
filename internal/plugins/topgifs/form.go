package topgifs

import (
	"context"
	"errors"
	"fmt"
	"html"
	"regexp"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/go-telegram/bot/models"

	"github.com/dllz/bww-admin-helper-bot/internal/extract"
	"github.com/dllz/bww-admin-helper-bot/internal/forms"
	"github.com/dllz/bww-admin-helper-bot/internal/plugin"
)

// The form for a GIF's purpose and hash. Players can send them together or one by one, in any
// order, with brackets, labels or a copied /addgif around them.

const (
	draftTime = time.Hour // how long the bot expects an answer to its last question
	maxReads  = 6         // messages the model reads per form
	maxMisses = 2         // failed tries before the bot offers the team's help
)

// draft is a half-filled form.
type draft struct {
	Purpose string    `json:"purpose,omitempty"`
	Hash    string    `json:"hash,omitempty"`
	Asked   string    `json:"asked,omitempty"` // "purpose", "hash" or "confirm"
	At      time.Time `json:"at"`
	Misses  int       `json:"misses,omitempty"`
	Reads   int       `json:"reads,omitempty"` // messages the model read for this form
}

// typed is what a message says about the GIF.
type typed struct {
	purpose, hash string
	exact         bool // "<Purpose> <hash>" and nothing else
	shortID       bool // they sent the file's short ID instead of the hash
	manyHashes    bool
	command       bool // /gif or /addgif
}

func (t typed) attempt() bool {
	return t.purpose != "" || t.hash != "" || t.shortID || t.manyHashes || t.command
}

var (
	reCommand = regexp.MustCompile(`(?i)^/(gif|addgif)(@\w+)?(\s|$)`)
	reYes     = regexp.MustCompile(`(?i)^(yes|yep|yeah|ya|correct|right|ok|okay)[.! ]*$`)
	// labels are words around a purpose or hash that are neither.
	labels = map[string]bool{"addgif": true, "gif": true, "hash": true, "purpose": true, "id": true, "file": true,
		"fileid": true, "unique": true, "for": true, "the": true, "my": true, "is": true, "and": true, "here": true}
)

// looksLikeHash accepts file IDs. The usual ones start with CgA; others need a mix of characters.
func looksLikeHash(s string) bool {
	return reHash.MatchString(s) && (strings.HasPrefix(s, "CgA") ||
		strings.ContainsAny(s, "0123456789") && strings.ToLower(s) != s && strings.ToUpper(s) != s)
}

// looksLikePurpose accepts names written like StartGame.
func looksLikePurpose(s string) bool {
	if !rePurpose.MatchString(s) || !unicode.IsUpper(rune(s[0])) {
		return false
	}
	return strings.ToUpper(s[1:]) != s[1:] && strings.ToLower(s[1:]) != s[1:]
}

// readTyped reads a message without help. asked is what the bot last asked for.
func readTyped(text, asked string) typed {
	var t typed
	if f := strings.Fields(text); len(f) == 2 && rePurpose.MatchString(f[0]) && reHash.MatchString(f[1]) {
		return typed{purpose: f[0], hash: f[1], exact: true}
	}
	t.command = reCommand.MatchString(text)
	var words []string
	camel := ""
	for _, tok := range forms.Tokens(reCommand.ReplaceAllString(text, " ")) {
		switch {
		case looksLikeHash(tok):
			if t.hash != "" && t.hash != tok {
				t.manyHashes = true
			}
			t.hash = tok
		case strings.HasPrefix(tok, "AgAD"):
			t.shortID = true
		case rePurpose.MatchString(tok) && !labels[strings.ToLower(tok)]:
			words = append(words, tok)
			if camel == "" && looksLikePurpose(tok) {
				camel = tok
			}
		}
	}
	inContext := t.hash != "" || t.shortID || t.command || asked == "purpose" || asked == "confirm"
	switch {
	case camel != "" && (inContext || len(words) == 1):
		t.purpose = camel
	case len(words) == 1 && (t.hash != "" || t.command || asked == "purpose"):
		t.purpose = words[0]
	}
	if t.hash != "" && !strings.HasPrefix(t.hash, "CgA") && t.purpose == "" && asked != "hash" {
		t.hash = "" // more likely part of a link or something else
	}
	if t.manyHashes {
		t.hash = ""
	}
	t.shortID = t.shortID && t.hash == ""
	return t
}

// readFree asks the model for what the rules didn't find, and keeps only what is really in the message.
func (p *Plugin) readFree(ctx context.Context, userID int64, text string, d *draft, t *typed) {
	d.Reads++
	found, err := p.reader.Read(ctx, extract.Request{
		Form: "A player of the Werewolf game chooses a GIF for one moment of the game. The form needs the moment (purpose) and the GIF's hash.",
		Fields: []extract.Field{
			{Name: "purpose", Desc: "the moment's name, one word in CamelCase without spaces, e.g. StartGame, StartMighty, WolvesWin"},
			{Name: "hash", Desc: "the GIF's file ID, a long code that usually starts with CgA. Not the short code after 'ID:', which starts with AgAD"},
		},
		Waiting: func() { _, _ = p.h.Send(ctx, userID, 0, "⏳ One moment, I'm still reading that.") },
		Known:   map[string]string{"purpose": d.Purpose, "hash": d.Hash}, Asked: d.Asked, Now: p.h.Now(), Text: text,
	})
	if err != nil {
		if !errors.Is(err, extract.ErrPaused) {
			p.h.Log().Warn("read gif form", "err", err)
		}
		return
	}
	squash := func(s string) string { return strings.ToLower(strings.Join(forms.Tokens(s), "")) }
	if v := strings.ReplaceAll(found["purpose"], " ", ""); t.purpose == "" && rePurpose.MatchString(v) && strings.Contains(squash(text), squash(v)) {
		t.purpose = v
	}
	if v := found["hash"]; t.hash == "" && looksLikeHash(v) && strings.Contains(text, v) {
		t.hash, t.manyHashes, t.shortID = v, false, false
	}
}

// readChoice handles a text message from a player whose GIF is still open. false means it isn't about the GIF.
func (p *Plugin) readChoice(ctx context.Context, inv *Invite, m *models.Message) bool {
	text := strings.TrimSpace(forms.Text(m))
	if text == "" {
		return false
	}
	now := p.h.Now()
	d := inv.Draft
	if d == nil {
		d = &draft{}
	} else if now.Sub(d.At) > draftTime {
		d.Asked, d.Misses = "", 0
	}
	if strings.HasPrefix(text, "/") && !reCommand.MatchString(text) {
		return false
	}
	t, reads := readTyped(text, d.Asked), d.Reads
	if t.exact {
		p.h.Relay(ctx, m) // show their message in the ticket, as with a GIF
		p.accept(ctx, inv, t.purpose, t.hash)
		return true
	}
	complete := t.hash != "" && t.purpose != ""
	bare := reCommand.ReplaceAllString(text, "") == ""
	if p.reader != nil && d.Reads < maxReads && !complete && !bare && (t.attempt() || d.Asked != "") && strings.ContainsAny(text, " \n") {
		p.readFree(ctx, inv.UserID, text, d, &t)
	}
	if !t.attempt() {
		if d.Asked == "confirm" && reYes.MatchString(text) {
			p.h.Relay(ctx, m)
			p.accept(ctx, inv, d.Purpose, d.Hash)
			return true
		}
		if d.Asked == "" || d.Asked == "confirm" || d.Misses > maxMisses {
			if inv.Draft != nil && d.Reads != reads {
				_ = p.save(ctx, inv) // remember how much was read
			}
			return false
		}
		d.Misses++
		d.At = now
		inv.Draft = d
		_ = p.save(ctx, inv)
		p.h.RelayToTeam(ctx, m)
		p.askNext(ctx, m, d, "🤔 I couldn't find the "+missing(d)+" in that, so I passed your message on to the team.")
		return true
	}

	p.h.Relay(ctx, m)
	if bare && d.Purpose == "" && d.Hash == "" {
		_, _ = p.h.SendPrivate(ctx, inv.UserID, formatHelp)
		return true
	}
	note := ""
	switch {
	case t.manyHashes:
		note = "🤔 There's more than one hash in that. Send me only the one you want."
	case t.shortID && d.Hash == "":
		note = "🤔 The code after <b>ID:</b> is the short one. I need the long hash, it usually starts with <code>CgA</code>."
	}
	if t.purpose != "" {
		d.Purpose = t.purpose
	}
	if t.hash != "" {
		d.Hash = t.hash
	}
	d.At = now
	if note == "" {
		d.Misses = 0
	} else {
		d.Misses++
	}
	d.Asked = missing(d)
	inv.Draft = d
	if err := p.save(ctx, inv); err != nil {
		_, _ = p.h.SendPrivate(ctx, inv.UserID, "⚠️ Something went wrong, please try again.")
		return true
	}
	p.askNext(ctx, m, d, note)
	return true
}

// missing is what the form still needs: "purpose", "hash" or "confirm".
func missing(d *draft) string {
	switch {
	case d.Hash == "":
		return "hash"
	case d.Purpose == "":
		return "purpose"
	}
	return "confirm"
}

// askNext asks for what's missing, or shows what the bot understood.
func (p *Plugin) askNext(ctx context.Context, m *models.Message, d *draft, note string) {
	text := ""
	var buttons []plugin.Button
	switch missing(d) {
	case "hash":
		if d.Purpose != "" {
			text = "👍 Purpose: <b>" + html.EscapeString(d.Purpose) + "</b>.\n"
		}
		text += "Now send me the GIF's <b>hash</b>, the long code that usually starts with <code>CgA</code>. Join " + gifGroup +
			" and follow the pinned instructions to get it."
	case "purpose":
		text = "👍 Got the hash.\nNow send me the <b>purpose</b>, for example <code>StartGame</code> or <code>StartMighty</code>. " +
			"The Werewolf bot lists every purpose in its /addgif help."
	default:
		note = ""
		text = fmt.Sprintf("Is this right?\n\n<b>Purpose:</b> %s\n<b>Hash:</b> <code>%s</code>", html.EscapeString(d.Purpose), html.EscapeString(d.Hash))
		buttons = []plugin.Button{{Text: "✅ Correct", Style: plugin.Green, Data: "gifok"}, {Text: "✏️ Change", Style: plugin.Blue, Data: "gifchange"}}
	}
	if note != "" {
		text = note + "\n\n" + text
	}
	if d.Misses >= maxMisses {
		buttons = append(buttons, plugin.Button{Text: "🙋 Ask the team", Style: plugin.Blue, Data: "gifhelp", NewRow: true})
	}
	_, _ = p.h.ReplyPrivate(ctx, m, text, buttons...)
}

// OpenForm implements plugin.FormHolder.
func (p *Plugin) OpenForm(ctx context.Context, userID int64, staff bool) string {
	inv := p.invite(ctx, userID)
	if staff || inv == nil || !inv.open() || inv.Draft == nil || inv.Draft.Asked == "" || p.h.Now().Sub(inv.Draft.At) > draftTime {
		return ""
	}
	return "the form for their GIF"
}

// formPressed handles the form's buttons.
func (p *Plugin) formPressed(ctx context.Context, c *plugin.Callback, action string) string {
	inv := p.invite(ctx, c.UserID)
	if inv == nil || !inv.open() || inv.Draft == nil {
		return "This form is closed."
	}
	d := inv.Draft
	switch action {
	case "gifok":
		if missing(d) != "confirm" {
			return "Something is still missing."
		}
		purpose, hash := d.Purpose, d.Hash
		if !p.accept(ctx, inv, purpose, hash) {
			return ""
		}
		_ = p.h.Edit(ctx, c.ChatID, c.MessageID, fmt.Sprintf("✅ <b>Purpose:</b> %s\n<b>Hash:</b> <code>%s</code>",
			html.EscapeString(purpose), html.EscapeString(hash)))
	case "gifchange":
		inv.Draft = &draft{Asked: "hash", At: p.h.Now(), Reads: d.Reads}
		if p.save(ctx, inv) != nil {
			return "⚠️ Could not save, please try again."
		}
		_ = p.h.Edit(ctx, c.ChatID, c.MessageID, "✏️ OK, let's start over. "+formatHelp)
	case "gifhelp":
		_ = p.h.Post(ctx, p.ticketThread(ctx, inv.UserID), fmt.Sprintf("🙋 %s (<code>%d</code>) needs help with the form for their %s.\n"+
			"Purpose: %s\nHash: %s", mention(inv.UserID, inv.Name), inv.UserID, inv.what(), orMissing(d.Purpose), orMissing(d.Hash)))
		_ = p.h.Edit(ctx, c.ChatID, c.MessageID, "🙋 I asked the team to help you. What you sent so far is saved, so you can also just continue here.")
		return "The team knows"
	}
	return ""
}

func orMissing(s string) string {
	if s == "" {
		return "<i>missing</i>"
	}
	return "<code>" + html.EscapeString(s) + "</code>"
}

// lock makes sure one message or button press of a player is handled at a time.
func (p *Plugin) lock(userID int64) (unlock func()) {
	v, _ := p.users.LoadOrStore(userID, &sync.Mutex{})
	mu := v.(*sync.Mutex)
	mu.Lock()
	return mu.Unlock
}
