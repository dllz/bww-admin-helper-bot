package store

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

// Captcha is the "are you human" question a user got.
type Captcha struct {
	UserID      int64
	Passed      bool
	Answer      int
	MsgID       int // the question, in the user's chat
	Wrong       int
	AskedAt     time.Time
	LockedUntil time.Time // zero = not locked
}

// Captcha returns the user's captcha, or nil if they never got one.
func (s *Store) Captcha(ctx context.Context, userID int64) (*Captcha, error) {
	c := Captcha{UserID: userID}
	var asked, locked int64
	err := s.db.QueryRowContext(ctx,
		"SELECT passed, answer, msg_id, wrong, asked_at, locked_until FROM captchas WHERE user_id = ?", userID).
		Scan(&c.Passed, &c.Answer, &c.MsgID, &c.Wrong, &asked, &locked)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	c.AskedAt = time.Unix(asked, 0)
	if locked != 0 {
		c.LockedUntil = time.Unix(locked, 0)
	}
	return &c, nil
}

// SaveCaptcha stores an open question, replacing the user's previous one.
func (s *Store) SaveCaptcha(ctx context.Context, c *Captcha) error {
	var locked int64
	if !c.LockedUntil.IsZero() {
		locked = c.LockedUntil.Unix()
	}
	_, err := s.db.ExecContext(ctx, `
		INSERT OR REPLACE INTO captchas (user_id, passed, answer, msg_id, wrong, asked_at, locked_until)
		VALUES (?, 0, ?, ?, ?, ?, ?)`, c.UserID, c.Answer, c.MsgID, c.Wrong, c.AskedAt.Unix(), locked)
	return err
}

// PassCaptcha remembers that the user is human and forgets their held messages.
func (s *Store) PassCaptcha(ctx context.Context, userID int64) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, "INSERT OR REPLACE INTO captchas (user_id, passed) VALUES (?, 1)", userID); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, "DELETE FROM held_messages WHERE user_id = ?", userID); err != nil {
		return err
	}
	return tx.Commit()
}

// HoldMessage keeps a message until the user passes the captcha, at most limit per user.
func (s *Store) HoldMessage(ctx context.Context, userID int64, msgID int, data string, limit int) error {
	_, err := s.db.ExecContext(ctx, `
		INSERT OR IGNORE INTO held_messages (user_id, msg_id, data)
		SELECT ?, ?, ? WHERE (SELECT COUNT(*) FROM held_messages WHERE user_id = ?) < ?`,
		userID, msgID, data, userID, limit)
	return err
}

// HeldMessages returns the user's held messages in the order they were sent.
func (s *Store) HeldMessages(ctx context.Context, userID int64) ([]string, error) {
	rows, err := s.db.QueryContext(ctx, "SELECT data FROM held_messages WHERE user_id = ? ORDER BY msg_id", userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var data string
		if err := rows.Scan(&data); err != nil {
			return nil, err
		}
		out = append(out, data)
	}
	return out, rows.Err()
}
