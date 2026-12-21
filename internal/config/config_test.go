package config

import (
	"testing"
	"time"
)

func env(m map[string]string) func(string) string { return func(k string) string { return m[k] } }

func TestRequired(t *testing.T) {
	if _, err := Load(env(map[string]string{})); err == nil {
		t.Fatal("expected error for missing BOT_TOKEN and SUPPORT_CHAT_ID")
	}
}

func TestLoad(t *testing.T) {
	c, err := Load(env(map[string]string{
		"BOT_TOKEN":       "1:abc",
		"SUPPORT_CHAT_ID": "-1001",
		"BWW_API_URL":     "https://api.example/",
		"BWW_API_HEADERS": "X-API-Key=a=b, X-Other = c",
		"PLUGINS":         " CheckGames, ",
	}))
	if err != nil {
		t.Fatal(err)
	}
	if c.SupportChatID != -1001 || c.BWWAPIURL != "https://api.example" {
		t.Fatalf("bad config: %+v", c)
	}
	if len(c.Plugins) != 1 || c.Plugins[0] != "checkgames" {
		t.Fatalf("plugins: %v", c.Plugins)
	}
	if c.BWWHeaders["X-API-Key"] != "a=b" || c.BWWHeaders["X-Other"] != "c" {
		t.Fatalf("bad headers: %v", c.BWWHeaders)
	}
	if !c.StatsEnabled() || c.StatsCacheTTL != time.Minute || c.NotePrefix != "//" {
		t.Fatalf("bad defaults: %+v", c)
	}
}

func TestAICheckCredentials(t *testing.T) {
	c, err := Load(env(map[string]string{"BOT_TOKEN": "x", "SUPPORT_CHAT_ID": "-1001", "OPENAI_API_KEY": " k ",
		"GOOGLE_APPLICATION_CREDENTIALS": "/data/google.json"}))
	if err != nil || c.OpenAIKey != "k" || c.GoogleCredentialsFile != "/data/google.json" || c.GoogleProject != "" {
		t.Fatalf("%+v %v", c, err)
	}
}

func TestGroq(t *testing.T) {
	c, err := Load(env(map[string]string{"BOT_TOKEN": "x", "SUPPORT_CHAT_ID": "-1001", "GROQ_API_KEY": " k "}))
	if err != nil || c.GroqKey != "k" || c.GroqModel != "" {
		t.Fatalf("%+v %v", c, err)
	}
}

func TestBadValues(t *testing.T) {
	_, err := Load(env(map[string]string{"BOT_TOKEN": "x", "SUPPORT_CHAT_ID": "abc", "BWW_API_HEADERS": "nope"}))
	if err == nil {
		t.Fatal("expected error")
	}
}

func TestSightengine(t *testing.T) {
	vars := map[string]string{"BOT_TOKEN": "x", "SUPPORT_CHAT_ID": "-1001", "SIGHTENGINE_API_USER": "1"}
	if _, err := Load(env(vars)); err == nil {
		t.Fatal("the secret is missing")
	}
	vars["SIGHTENGINE_API_SECRET"] = "s"
	if c, err := Load(env(vars)); err != nil || c.SightengineUser != "1" || c.SightengineSecret != "s" {
		t.Fatalf("%+v %v", c, err)
	}
}
