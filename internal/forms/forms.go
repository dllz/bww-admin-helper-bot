// Package forms has the parts plugins share to read what people type into a form, however messy it is.
package forms

import (
	"encoding/json"
	"regexp"
	"strings"
	"unicode"

	"github.com/go-telegram/bot/models"
)

// Text is the text of a message. Telegram sends formatted messages, such as a numbered list,
// as blocks; those come back as one line per paragraph or list item.
func Text(m *models.Message) string {
	if m.Text != "" || m.RichMessage == nil {
		return m.Text
	}
	raw, err := json.Marshal(m.RichMessage)
	if err != nil {
		return ""
	}
	var v map[string]any
	if json.Unmarshal(raw, &v) != nil {
		return ""
	}
	return strings.Join(blockLines(v), "\n")
}

func blockLines(block map[string]any) []string {
	var out []string
	if s := strings.TrimSpace(inline(block["text"])); s != "" {
		out = append(out, s)
	}
	if blocks, ok := block["blocks"].([]any); ok {
		for _, b := range blocks {
			if m, ok := b.(map[string]any); ok {
				out = append(out, blockLines(m)...)
			}
		}
	}
	if items, ok := block["items"].([]any); ok {
		for _, it := range items {
			if m, ok := it.(map[string]any); ok {
				label, _ := m["label"].(string)
				out = append(out, strings.TrimSpace(label+" "+strings.Join(blockLines(m), " ")))
			}
		}
	}
	return out
}

// inline flattens formatted text: a string, a list of texts, or a style around a text.
func inline(v any) string {
	switch v := v.(type) {
	case string:
		return v
	case []any:
		var b strings.Builder
		for _, x := range v {
			b.WriteString(inline(x))
		}
		return b.String()
	case map[string]any:
		return inline(v["text"])
	}
	return ""
}

var reToken = regexp.MustCompile(`[A-Za-z0-9_-]+`)

// Tokens splits text into its words, IDs and hashes, without brackets and other punctuation.
func Tokens(s string) []string { return reToken.FindAllString(s, -1) }

// Distance is how many letters have to be added, removed or changed to turn a into b.
func Distance(a, b string) int {
	x, y := []rune(a), []rune(b)
	row := make([]int, len(y)+1)
	for j := range row {
		row[j] = j
	}
	for i := range x {
		prev := row[0]
		row[0] = i + 1
		for j := range y {
			cost := prev
			if x[i] != y[j] {
				cost++
			}
			prev = row[j+1]
			row[j+1] = min(cost, row[j+1]+1, row[j]+1)
		}
	}
	return row[len(y)]
}

// Match finds the field a label stands for, forgiving small typos in longer ones. labels maps
// each accepted spelling (lower case) to its field.
func Match(labels map[string]string, label string) (field string, ok bool) {
	label = strings.Join(strings.FieldsFunc(strings.ToLower(label), func(r rune) bool { return !unicode.IsLetter(r) }), " ")
	if field, ok = labels[label]; ok || len(label) < 5 {
		return field, ok
	}
	allowed, best := 1, 0
	if len(label) >= 8 {
		allowed = 2
	}
	for l, f := range labels {
		if len(l) < 5 {
			continue
		}
		if d := Distance(l, label); d <= allowed && (field == "" || d < best) {
			field, best = f, d
		}
	}
	return field, field != ""
}
