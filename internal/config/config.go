// Package config reads the bot's settings from environment variables.
package config

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
)

// Config holds every setting. Only BotToken and SupportChatID are required.
type Config struct {
	BotToken       string
	SupportChatID  int64
	DBPath         string
	TelegramAPIURL string
	NotePrefix     string
	LogLevel       string
	Plugins        []string // optional modules, from PLUGINS=name,other; "all" is every one

	// Credentials for the piccontest plugin's AI checks. Each is optional.
	OpenAIKey             string
	GoogleCredentialsFile string // path of a service account key (JSON)
	GoogleProject         string // only if it isn't the key's own project
	SightengineUser       string
	SightengineSecret     string

	// Groq reads free text in the forms of topgifs and events. Optional.
	GroqKey   string
	GroqModel string // empty for the default

	BWWAPIURL     string            // empty disables stats
	BWWHeaders    map[string]string // auth headers sent with every API request
	StatsCacheTTL time.Duration
	APITimeout    time.Duration
}

// StatsEnabled reports whether a Black Werewolf API URL is configured.
func (c Config) StatsEnabled() bool { return c.BWWAPIURL != "" }

// Load builds a Config from getenv (usually os.Getenv).
func Load(getenv func(string) string) (Config, error) {
	get := func(key, def string) string {
		if v := strings.TrimSpace(getenv(key)); v != "" {
			return v
		}
		return def
	}
	c := Config{
		BotToken:       get("BOT_TOKEN", ""),
		DBPath:         get("DB_PATH", "data/bot.db"),
		TelegramAPIURL: strings.TrimRight(get("TELEGRAM_API_URL", ""), "/"),
		NotePrefix:     get("NOTE_PREFIX", "//"),
		LogLevel:       strings.ToUpper(get("LOG_LEVEL", "INFO")),
		BWWAPIURL:      strings.TrimRight(get("BWW_API_URL", ""), "/"),

		OpenAIKey:             get("OPENAI_API_KEY", ""),
		GoogleCredentialsFile: get("GOOGLE_APPLICATION_CREDENTIALS", ""),
		GoogleProject:         get("GOOGLE_CLOUD_PROJECT", ""),
		SightengineUser:       get("SIGHTENGINE_API_USER", ""),
		SightengineSecret:     get("SIGHTENGINE_API_SECRET", ""),
		GroqKey:               get("GROQ_API_KEY", ""),
		GroqModel:             get("GROQ_MODEL", ""),
	}
	for _, p := range strings.Split(getenv("PLUGINS"), ",") {
		if p = strings.ToLower(strings.TrimSpace(p)); p != "" {
			c.Plugins = append(c.Plugins, p)
		}
	}
	var errs []error
	if c.BotToken == "" {
		errs = append(errs, errors.New("BOT_TOKEN is required"))
	}
	if (c.SightengineUser == "") != (c.SightengineSecret == "") {
		errs = append(errs, errors.New("SIGHTENGINE_API_USER and SIGHTENGINE_API_SECRET are needed together"))
	}
	var err error
	if c.SupportChatID, err = parseInt(get("SUPPORT_CHAT_ID", ""), true); err != nil {
		errs = append(errs, fmt.Errorf("SUPPORT_CHAT_ID: %w", err))
	}
	if c.BWWHeaders, err = ParseHeaders(getenv("BWW_API_HEADERS")); err != nil {
		errs = append(errs, fmt.Errorf("BWW_API_HEADERS: %w", err))
	}
	if c.StatsCacheTTL, err = parseSeconds(get("STATS_CACHE_SECONDS", "60")); err != nil {
		errs = append(errs, fmt.Errorf("STATS_CACHE_SECONDS: %w", err))
	}
	if c.APITimeout, err = parseSeconds(get("BWW_API_TIMEOUT_SECONDS", "5")); err != nil {
		errs = append(errs, fmt.Errorf("BWW_API_TIMEOUT_SECONDS: %w", err))
	}
	return c, errors.Join(errs...)
}

func parseInt(raw string, required bool) (int64, error) {
	if raw == "" {
		if required {
			return 0, errors.New("is required")
		}
		return 0, nil
	}
	v, err := strconv.ParseInt(raw, 10, 64)
	if err != nil {
		return 0, fmt.Errorf("%q is not a number", raw)
	}
	return v, nil
}

func parseSeconds(raw string) (time.Duration, error) {
	v, err := strconv.Atoi(raw)
	if err != nil || v < 0 {
		return 0, fmt.Errorf("%q is not a whole number of seconds", raw)
	}
	return time.Duration(v) * time.Second, nil
}

// ParseHeaders parses "Name=value,Other-Name=value". Values may contain "=".
func ParseHeaders(raw string) (map[string]string, error) {
	out := map[string]string{}
	for _, part := range strings.Split(raw, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		name, value, ok := strings.Cut(part, "=")
		name = strings.TrimSpace(name)
		if !ok || name == "" {
			return nil, fmt.Errorf("entry %q is not Name=value", name)
		}
		out[name] = strings.TrimSpace(value)
	}
	return out, nil
}
