package plugin

import "testing"

func TestChatRef(t *testing.T) {
	for in, want := range map[string]string{
		"-1001277936116":                 "-1001277936116",
		"@news":                          "@news",
		"news_2":                         "@news_2",
		"https://t.me/news":              "@news",
		"t.me/news/45?single":            "@news",
		"https://t.me/c/1277936116/45":   "-1001277936116",
		"https://t.me/c/1277936116/7/45": "-1001277936116",
		"https://t.me/+AbCdEf123":        "",
		"https://t.me/joinchat/AbCdEf":   "",
		"":                               "",
		"our cool channel":               "",
		"12":                             "",
	} {
		if got, err := ChatRef(in); got != want || (err == nil) != (want != "") {
			t.Errorf("%q: %q %v", in, got, err)
		}
	}
}
