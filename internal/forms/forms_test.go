package forms

import (
	"encoding/json"
	"testing"

	"github.com/go-telegram/bot/models"
)

func TestTextOfRichList(t *testing.T) {
	var m models.Message
	raw := `{"message_id":1,"date":1,"chat":{"id":1,"type":"private"},"rich_message":{"blocks":[
		{"type":"paragraph","text":["Pick ",{"type":"bold","text":"one"}]},
		{"type":"list","items":[{"label":"1.","blocks":[{"type":"paragraph","text":"Nicholas"}]},{"label":"2.","blocks":[{"type":"paragraph","text":"Noel"}]}]}]}}`
	if err := json.Unmarshal([]byte(raw), &m); err != nil {
		t.Fatal(err)
	}
	if got := Text(&m); got != "Pick one\n1. Nicholas\n2. Noel" {
		t.Fatalf("%q", got)
	}
	if Text(&models.Message{Text: "hi"}) != "hi" || Text(&models.Message{}) != "" {
		t.Fatal("plain text")
	}
}

func TestDistanceAndMatch(t *testing.T) {
	for _, c := range []struct {
		a, b string
		want int
	}{{"", "", 0}, {"fox", "fox", 0}, {"fox", "foxy", 1}, {"kitten", "sitting", 3}, {"", "ab", 2}} {
		if got := Distance(c.a, c.b); got != c.want {
			t.Errorf("Distance(%q, %q) = %d", c.a, c.b, got)
		}
	}
	labels := map[string]string{"disabled roles": "disabled", "mode": "mode", "language": "language"}
	for in, want := range map[string]string{"Disabled Roles": "disabled", "disable role": "disabled", "Mode": "mode", "more": "",
		"langauge": "language", "🎮 mode": "mode"} {
		if got, _ := Match(labels, in); got != want {
			t.Errorf("Match(%q) = %q, want %q", in, got, want)
		}
	}
}
