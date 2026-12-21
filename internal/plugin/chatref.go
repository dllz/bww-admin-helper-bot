package plugin

import (
	"errors"
	"regexp"
	"strings"
)

var (
	reChatID      = regexp.MustCompile(`^-\d{5,20}$`)
	rePrivateLink = regexp.MustCompile(`^c/(\d{5,20})(?:/.*)?$`)
	reUsername    = regexp.MustCompile(`^@?([A-Za-z][A-Za-z0-9_]{3,31})(?:/.*)?$`)
)

// ChatRef turns what people send to point at a chat into its ID or @username: either of those, or a link
// to the chat or to any message in it. The error is fit to show to staff.
func ChatRef(text string) (string, error) {
	s := strings.TrimSpace(text)
	if reChatID.MatchString(s) {
		return s, nil
	}
	link := false
	for _, p := range []string{"https://", "http://"} {
		s = strings.TrimPrefix(s, p)
	}
	for _, p := range []string{"t.me/", "telegram.me/"} {
		if strings.HasPrefix(s, p) {
			s, link = strings.TrimPrefix(s, p), true
		}
	}
	if i := strings.IndexByte(s, '?'); i >= 0 {
		s = s[:i]
	}
	if link && (strings.HasPrefix(s, "+") || strings.HasPrefix(s, "joinchat/")) {
		return "", errors.New("Telegram doesn't let bots look up invite links. Send the link of any message in that chat instead: press the message and choose Copy Link")
	}
	if m := rePrivateLink.FindStringSubmatch(s); link && m != nil {
		return "-100" + m[1], nil
	}
	if m := reUsername.FindStringSubmatch(s); m != nil {
		return "@" + m[1], nil
	}
	return "", errors.New("I can't tell which chat that is. Send its @username, or the link of any message in it")
}
