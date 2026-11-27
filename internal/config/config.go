// Package config reads the bot's settings from environment variables.
package config

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
)

const DefaultGreeting = "Hi! 👋 Send your message here and the group's admins will get back to you as soon as they can."

// Config holds every setting. Only BotToken and SupportChatID are required.
type Config struct {
	BotToken       string
	SupportChatID  int64
	DBPath         string
	TelegramAPIURL string
	Greeting       string
	AutoReply      string
	NotePrefix     string
	LogLevel       string

	BWWAPIURL     string            // empty disables stats
	BWWHeaders    map[string]string // auth headers sent with every API request
	BWWGroupID    int64             // Werewolf group used for top players and stats in the support group / DMs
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
		Greeting:       get("GREETING", DefaultGreeting),
		AutoReply:      get("AUTO_REPLY", ""),
		NotePrefix:     get("NOTE_PREFIX", "//"),
		LogLevel:       strings.ToUpper(get("LOG_LEVEL", "INFO")),
		BWWAPIURL:      strings.TrimRight(get("BWW_API_URL", ""), "/"),
	}
	var errs []error
	if c.BotToken == "" {
		errs = append(errs, errors.New("BOT_TOKEN is required"))
	}
	var err error
	if c.SupportChatID, err = parseInt(get("SUPPORT_CHAT_ID", ""), true); err != nil {
		errs = append(errs, fmt.Errorf("SUPPORT_CHAT_ID: %w", err))
	}
	if c.BWWGroupID, err = parseInt(get("BWW_GROUP_ID", ""), false); err != nil {
		errs = append(errs, fmt.Errorf("BWW_GROUP_ID: %w", err))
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
