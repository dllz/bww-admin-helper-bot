// Package store keeps tickets, bans and message links in a SQLite file.
package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	_ "modernc.org/sqlite" // pure-Go SQLite driver
)

// Each entry runs once; PRAGMA user_version records how many have run.
var migrations = []string{
	`CREATE TABLE users (
		user_id     INTEGER PRIMARY KEY,
		thread_id   INTEGER UNIQUE,
		card_msg_id INTEGER NOT NULL DEFAULT 0,
		full_name   TEXT NOT NULL DEFAULT '',
		username    TEXT NOT NULL DEFAULT '',
		language    TEXT NOT NULL DEFAULT '',
		closed      INTEGER NOT NULL DEFAULT 0,
		created_at  INTEGER NOT NULL,
		last_seen   INTEGER NOT NULL
	);
	CREATE TABLE bans (
		user_id   INTEGER PRIMARY KEY,
		reason    TEXT NOT NULL DEFAULT '',
		banned_by INTEGER NOT NULL DEFAULT 0,
		banned_at INTEGER NOT NULL
	);
	-- user_msg_id: id in the user's private chat; topic_msg_id: id in the support group.
	CREATE TABLE message_links (
		id           INTEGER PRIMARY KEY AUTOINCREMENT,
		user_id      INTEGER NOT NULL,
		user_msg_id  INTEGER NOT NULL,
		topic_msg_id INTEGER NOT NULL,
		created_at   INTEGER NOT NULL
	);
	CREATE INDEX links_user ON message_links(user_id, user_msg_id);
	CREATE INDEX links_topic ON message_links(topic_msg_id);`,
	// Topics seen in the support group, with their names. Used to take over
	// topics created by another bot (e.g. Livegram): the Bot API can't list topics.
	`CREATE TABLE topics (
		thread_id INTEGER PRIMARY KEY,
		name      TEXT NOT NULL,
		seen_at   INTEGER NOT NULL
	);`,
	// Settings changed from inside Telegram (/setgroup, /setgreeting, ...).
	`CREATE TABLE settings (
		key   TEXT PRIMARY KEY,
		value TEXT NOT NULL
	);`,
	// Private key/value data of optional plugins.
	`CREATE TABLE plugin_data (
		plugin TEXT NOT NULL,
		key    TEXT NOT NULL,
		value  TEXT NOT NULL,
		PRIMARY KEY (plugin, key)
	);`,
	// The "are you human" question for people without games, and their messages until they answer it.
	`CREATE TABLE captchas (
		user_id      INTEGER PRIMARY KEY,
		passed       INTEGER NOT NULL DEFAULT 0,
		answer       INTEGER NOT NULL DEFAULT 0,
		msg_id       INTEGER NOT NULL DEFAULT 0,
		wrong        INTEGER NOT NULL DEFAULT 0,
		asked_at     INTEGER NOT NULL DEFAULT 0,
		locked_until INTEGER NOT NULL DEFAULT 0
	);
	CREATE TABLE held_messages (
		user_id INTEGER NOT NULL,
		msg_id  INTEGER NOT NULL,
		data    TEXT NOT NULL,
		PRIMARY KEY (user_id, msg_id)
	);`,
	// Ticket messages with more than one message of the chat between a user and the bot in them (JSON).
	`CREATE TABLE exchanges (
		topic_msg_id INTEGER PRIMARY KEY,
		data         TEXT NOT NULL
	);`,
}

// Ticket is a user who has written to the bot, and their topic.
type Ticket struct {
	UserID    int64
	ThreadID  int // 0 = no topic yet
	CardMsgID int
	FullName  string
	Username  string
	Language  string
	Closed    bool
}

// Ban is one banned user.
type Ban struct {
	UserID   int64
	Reason   string
	BannedBy int64
	BannedAt time.Time
}

// Counts summarises the tickets table.
type Counts struct{ Total, Open, Banned int }

// Store wraps the database.
type Store struct {
	db  *sql.DB
	now func() time.Time
}

// Open opens (creating if needed) the database at path and runs migrations.
func Open(ctx context.Context, path string) (*Store, error) {
	dsn := "file:" + path + "?_pragma=journal_mode(WAL)&_pragma=busy_timeout(5000)&_pragma=synchronous(NORMAL)"
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1) // SQLite has one writer; this also keeps :memory: databases shared
	s := &Store{db: db, now: time.Now}
	if err := s.migrate(ctx); err != nil {
		_ = db.Close()
		return nil, err
	}
	return s, nil
}

// Close closes the database.
func (s *Store) Close() error { return s.db.Close() }

func (s *Store) migrate(ctx context.Context) error {
	var version int
	if err := s.db.QueryRowContext(ctx, "PRAGMA user_version").Scan(&version); err != nil {
		return fmt.Errorf("read schema version: %w", err)
	}
	for i := version; i < len(migrations); i++ {
		tx, err := s.db.BeginTx(ctx, nil)
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, migrations[i]); err != nil {
			_ = tx.Rollback()
			return fmt.Errorf("migration %d: %w", i+1, err)
		}
		if _, err := tx.ExecContext(ctx, fmt.Sprintf("PRAGMA user_version = %d", i+1)); err != nil {
			_ = tx.Rollback()
			return err
		}
		if err := tx.Commit(); err != nil {
			return err
		}
	}
	return nil
}

const ticketCols = "user_id, COALESCE(thread_id, 0), card_msg_id, full_name, username, language, closed"

func scanTicket(row *sql.Row) (*Ticket, error) {
	var t Ticket
	err := row.Scan(&t.UserID, &t.ThreadID, &t.CardMsgID, &t.FullName, &t.Username, &t.Language, &t.Closed)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &t, nil
}

// UpsertUser records the user's current profile and returns their ticket.
func (s *Store) UpsertUser(ctx context.Context, userID int64, fullName, username, language string) (*Ticket, error) {
	now := s.now().Unix()
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO users (user_id, full_name, username, language, created_at, last_seen)
		VALUES (?, ?, ?, ?, ?, ?)
		ON CONFLICT(user_id) DO UPDATE SET
			full_name = excluded.full_name,
			username  = excluded.username,
			language  = CASE WHEN excluded.language = '' THEN users.language ELSE excluded.language END,
			last_seen = excluded.last_seen`,
		userID, fullName, username, language, now, now)
	if err != nil {
		return nil, err
	}
	return s.TicketByUser(ctx, userID)
}

// TicketByUser returns the ticket for a user, or nil.
func (s *Store) TicketByUser(ctx context.Context, userID int64) (*Ticket, error) {
	return scanTicket(s.db.QueryRowContext(ctx, "SELECT "+ticketCols+" FROM users WHERE user_id = ?", userID))
}

// TicketByThread returns the ticket that owns a forum topic, or nil.
func (s *Store) TicketByThread(ctx context.Context, threadID int) (*Ticket, error) {
	if threadID == 0 {
		return nil, nil
	}
	return scanTicket(s.db.QueryRowContext(ctx, "SELECT "+ticketCols+" FROM users WHERE thread_id = ?", threadID))
}

// Settings returns every stored setting.
func (s *Store) Settings(ctx context.Context) (map[string]string, error) {
	rows, err := s.db.QueryContext(ctx, "SELECT key, value FROM settings")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var k, v string
		if err := rows.Scan(&k, &v); err != nil {
			return nil, err
		}
		out[k] = v
	}
	return out, rows.Err()
}

// SetSetting stores a setting; an empty value removes it.
func (s *Store) SetSetting(ctx context.Context, key, value string) error {
	if value == "" {
		_, err := s.db.ExecContext(ctx, "DELETE FROM settings WHERE key = ?", key)
		return err
	}
	_, err := s.db.ExecContext(ctx,
		"INSERT INTO settings (key, value) VALUES (?, ?) ON CONFLICT(key) DO UPDATE SET value = excluded.value", key, value)
	return err
}

// PluginGet reads one plugin value.
func (s *Store) PluginGet(ctx context.Context, plugin, key string) (string, bool, error) {
	var v string
	err := s.db.QueryRowContext(ctx, "SELECT value FROM plugin_data WHERE plugin = ? AND key = ?", plugin, key).Scan(&v)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	return v, err == nil, err
}

// PluginSet writes one plugin value.
func (s *Store) PluginSet(ctx context.Context, plugin, key, value string) error {
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO plugin_data (plugin, key, value) VALUES (?, ?, ?)
		ON CONFLICT(plugin, key) DO UPDATE SET value = excluded.value`, plugin, key, value)
	return err
}

// PluginDelete removes one plugin value.
func (s *Store) PluginDelete(ctx context.Context, plugin, key string) error {
	_, err := s.db.ExecContext(ctx, "DELETE FROM plugin_data WHERE plugin = ? AND key = ?", plugin, key)
	return err
}

// PluginList returns a plugin's values whose key starts with prefix.
func (s *Store) PluginList(ctx context.Context, plugin, prefix string) (map[string]string, error) {
	rows, err := s.db.QueryContext(ctx,
		"SELECT key, value FROM plugin_data WHERE plugin = ? AND substr(key, 1, ?) = ?", plugin, len(prefix), prefix)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var k, v string
		if err := rows.Scan(&k, &v); err != nil {
			return nil, err
		}
		out[k] = v
	}
	return out, rows.Err()
}

// SaveTopic records (or renames) a topic seen in the support group.
func (s *Store) SaveTopic(ctx context.Context, threadID int, name string) error {
	if threadID == 0 || name == "" {
		return nil
	}
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO topics (thread_id, name, seen_at) VALUES (?, ?, ?)
		ON CONFLICT(thread_id) DO UPDATE SET name = excluded.name, seen_at = excluded.seen_at`,
		threadID, name, s.now().Unix())
	return err
}

// MaxOldTopicID returns the highest seen topic ID that no user is linked to (0 if none).
func (s *Store) MaxOldTopicID(ctx context.Context) (int, error) {
	var id int
	err := s.db.QueryRowContext(ctx, `SELECT COALESCE(MAX(t.thread_id), 0) FROM topics t
		WHERE NOT EXISTS (SELECT 1 FROM users u WHERE u.thread_id = t.thread_id)`).Scan(&id)
	return id, err
}

// IsKnownBotMessage reports whether msgID is a card or a relayed copy the bot keeps track of.
func (s *Store) IsKnownBotMessage(ctx context.Context, msgID int) (bool, error) {
	var n int
	err := s.db.QueryRowContext(ctx, `SELECT
		(SELECT COUNT(*) FROM users WHERE card_msg_id = ?) + (SELECT COUNT(*) FROM message_links WHERE topic_msg_id = ?)`,
		msgID, msgID).Scan(&n)
	return n > 0, err
}

// TopicName returns a seen topic's name, or "".
func (s *Store) TopicName(ctx context.Context, threadID int) (string, error) {
	var name string
	err := s.db.QueryRowContext(ctx, "SELECT name FROM topics WHERE thread_id = ?", threadID).Scan(&name)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return name, err
}

// UnclaimedTopic returns the most recently seen topic that no user is linked to
// and for which match(name) is true. 0 if none.
func (s *Store) UnclaimedTopic(ctx context.Context, match func(name string) bool) (int, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT t.thread_id, t.name FROM topics t
		WHERE NOT EXISTS (SELECT 1 FROM users u WHERE u.thread_id = t.thread_id)
		ORDER BY t.thread_id DESC`)
	if err != nil {
		return 0, err
	}
	defer rows.Close()
	for rows.Next() {
		var id int
		var name string
		if err := rows.Scan(&id, &name); err != nil {
			return 0, err
		}
		if match(name) {
			return id, nil
		}
	}
	return 0, rows.Err()
}

// TicketByUsername finds a user who has written to the bot by @username (case-insensitive).
func (s *Store) TicketByUsername(ctx context.Context, username string) (*Ticket, error) {
	if username == "" {
		return nil, nil
	}
	return scanTicket(s.db.QueryRowContext(ctx,
		"SELECT "+ticketCols+" FROM users WHERE username = ? COLLATE NOCASE ORDER BY last_seen DESC LIMIT 1", username))
}

// ClaimThread links userID to threadID, unlinking any other user from that topic,
// and marks the ticket open with no card yet.
func (s *Store) ClaimThread(ctx context.Context, userID int64, threadID int) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx,
		"UPDATE users SET thread_id = NULL, card_msg_id = 0 WHERE thread_id = ? AND user_id <> ?", threadID, userID); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx,
		"UPDATE users SET thread_id = ?, card_msg_id = 0, closed = 0 WHERE user_id = ?", threadID, userID); err != nil {
		return err
	}
	return tx.Commit()
}

// SetThread links a user to a (new) topic and marks the ticket open.
func (s *Store) SetThread(ctx context.Context, userID int64, threadID int) error {
	_, err := s.db.ExecContext(ctx,
		"UPDATE users SET thread_id = ?, card_msg_id = 0, closed = 0 WHERE user_id = ?", threadID, userID)
	return err
}

// SetCardMsg records the pinned player card message in the user's topic.
func (s *Store) SetCardMsg(ctx context.Context, userID int64, msgID int) error {
	_, err := s.db.ExecContext(ctx, "UPDATE users SET card_msg_id = ? WHERE user_id = ?", msgID, userID)
	return err
}

// SetClosed opens or closes a ticket.
func (s *Store) SetClosed(ctx context.Context, userID int64, closed bool) error {
	_, err := s.db.ExecContext(ctx, "UPDATE users SET closed = ? WHERE user_id = ?", closed, userID)
	return err
}

// Ban bans a user by ID. The user doesn't need a ticket. Banning again updates the reason.
func (s *Store) Ban(ctx context.Context, userID int64, reason string, by int64) error {
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO bans (user_id, reason, banned_by, banned_at) VALUES (?, ?, ?, ?)
		ON CONFLICT(user_id) DO UPDATE SET reason = excluded.reason, banned_by = excluded.banned_by`,
		userID, reason, by, s.now().Unix())
	return err
}

// Unban removes a ban and reports whether there was one.
func (s *Store) Unban(ctx context.Context, userID int64) (bool, error) {
	res, err := s.db.ExecContext(ctx, "DELETE FROM bans WHERE user_id = ?", userID)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n > 0, err
}

// GetBan returns the user's ban, or nil.
func (s *Store) GetBan(ctx context.Context, userID int64) (*Ban, error) {
	var b Ban
	var at int64
	err := s.db.QueryRowContext(ctx,
		"SELECT user_id, reason, banned_by, banned_at FROM bans WHERE user_id = ?", userID).
		Scan(&b.UserID, &b.Reason, &b.BannedBy, &at)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	b.BannedAt = time.Unix(at, 0).UTC()
	return &b, nil
}

// Bans lists bans, newest first, with the user's name when known.
func (s *Store) Bans(ctx context.Context, limit int) ([]Ban, []string, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT b.user_id, b.reason, b.banned_by, b.banned_at, COALESCE(u.full_name, '')
		FROM bans b LEFT JOIN users u ON u.user_id = b.user_id
		ORDER BY b.banned_at DESC LIMIT ?`, limit)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	var bans []Ban
	var names []string
	for rows.Next() {
		var b Ban
		var at int64
		var name string
		if err := rows.Scan(&b.UserID, &b.Reason, &b.BannedBy, &at, &name); err != nil {
			return nil, nil, err
		}
		b.BannedAt = time.Unix(at, 0).UTC()
		bans = append(bans, b)
		names = append(names, name)
	}
	return bans, names, rows.Err()
}

// Counts returns ticket totals.
func (s *Store) Counts(ctx context.Context) (Counts, error) {
	var c Counts
	err := s.db.QueryRowContext(ctx, `
		SELECT
			(SELECT COUNT(*) FROM users),
			(SELECT COUNT(*) FROM users u WHERE u.closed = 0 AND u.thread_id IS NOT NULL
				AND NOT EXISTS (SELECT 1 FROM bans b WHERE b.user_id = u.user_id)),
			(SELECT COUNT(*) FROM bans)`).Scan(&c.Total, &c.Open, &c.Banned)
	return c, err
}

// Link records that userMsgID (private chat) and topicMsgID (support group) are the same message.
func (s *Store) Link(ctx context.Context, userID int64, userMsgID, topicMsgID int) error {
	_, err := s.db.ExecContext(ctx,
		"INSERT INTO message_links (user_id, user_msg_id, topic_msg_id, created_at) VALUES (?, ?, ?, ?)",
		userID, userMsgID, topicMsgID, s.now().Unix())
	return err
}

// Unlink forgets which user message a support-group message is a copy of.
func (s *Store) Unlink(ctx context.Context, topicMsgID int) error {
	_, err := s.db.ExecContext(ctx, "DELETE FROM message_links WHERE topic_msg_id = ?", topicMsgID)
	return err
}

// TopicMsgFor maps a message in the user's chat to its copy in the support group (0 if unknown).
func (s *Store) TopicMsgFor(ctx context.Context, userID int64, userMsgID int) (int, error) {
	var id int
	err := s.db.QueryRowContext(ctx,
		"SELECT topic_msg_id FROM message_links WHERE user_id = ? AND user_msg_id = ? ORDER BY id DESC LIMIT 1",
		userID, userMsgID).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil
	}
	return id, err
}

// SaveExchange stores what is in a ticket message that shows more than one message.
func (s *Store) SaveExchange(ctx context.Context, topicMsgID int, data string) error {
	_, err := s.db.ExecContext(ctx, "INSERT INTO exchanges (topic_msg_id, data) VALUES (?, ?) "+
		"ON CONFLICT(topic_msg_id) DO UPDATE SET data = excluded.data", topicMsgID, data)
	return err
}

// Exchange returns what SaveExchange stored, or "".
func (s *Store) Exchange(ctx context.Context, topicMsgID int) (string, error) {
	var data string
	err := s.db.QueryRowContext(ctx, "SELECT data FROM exchanges WHERE topic_msg_id = ?", topicMsgID).Scan(&data)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return data, err
}

// UserMsgsFor returns every message in a user's chat that a support-group message shows, oldest first.
func (s *Store) UserMsgsFor(ctx context.Context, userID int64, topicMsgID int) ([]int, error) {
	rows, err := s.db.QueryContext(ctx,
		"SELECT user_msg_id FROM message_links WHERE user_id = ? AND topic_msg_id = ? ORDER BY id", userID, topicMsgID)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var ids []int
	for rows.Next() {
		var id int
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

// UserMsgFor maps a support-group message to the user and message id in their chat.
func (s *Store) UserMsgFor(ctx context.Context, topicMsgID int) (userID int64, userMsgID int, err error) {
	err = s.db.QueryRowContext(ctx,
		"SELECT user_id, user_msg_id FROM message_links WHERE topic_msg_id = ? ORDER BY id DESC LIMIT 1",
		topicMsgID).Scan(&userID, &userMsgID)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, 0, nil
	}
	return userID, userMsgID, err
}
