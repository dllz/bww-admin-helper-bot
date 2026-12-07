package app

import (
	"context"
	"errors"
	"strconv"
	"strings"

	"github.com/go-telegram/bot/models"

	"github.com/dllz/bww-admin-helper-bot/internal/bww"
	"github.com/dllz/bww-admin-helper-bot/internal/format"
)

const statsDown = "⚠️ Black Werewolf stats are unavailable right now. Try again in a bit."

// statsCommand answers /stats, /groupstats, /topplayers and /live.
// groupID is the Werewolf group to report on; target, if set, is the player for /stats.
func (a *App) statsCommand(ctx context.Context, m *models.Message, name, args string, groupID, target int64) {
	switch name {
	case "stats", "groupstats", "topplayers", "live":
	default:
		return
	}
	if a.stats == nil {
		a.answer(ctx, m, "Stats are not configured on this bot.", false)
		return
	}
	if name != "stats" && groupID == 0 {
		a.answer(ctx, m, "Use this in a Werewolf group.", false)
		return
	}

	var text string
	var err error
	switch name {
	case "stats":
		text, err = a.playerStatsText(ctx, m, args, target)
	case "groupstats":
		text, err = a.groupStatsText(ctx, groupID)
	case "topplayers":
		var g *bww.Group
		if g, err = a.stats.Group(ctx, groupID); err == nil {
			text = "No Black Werewolf games found for this group."
			if g != nil {
				text = format.TopPlayers(g)
			}
		}
	case "live":
		var g *bww.LiveGame
		if g, err = a.stats.LiveGame(ctx, groupID); err == nil {
			text = format.LiveGame(g)
		}
	}
	if err != nil {
		if !errors.Is(err, bww.ErrUnavailable) {
			a.log.Warn("stats command", "cmd", name, "err", err)
		}
		text = statsDown
	}
	if text != "" {
		a.answer(ctx, m, text, true)
	}
}

func (a *App) playerStatsText(ctx context.Context, m *models.Message, args string, target int64) (string, error) {
	userID, name := target, ""
	if userID != 0 {
		if t, _ := a.st.TicketByUser(ctx, userID); t != nil {
			name = t.FullName
		}
	} else {
		switch {
		case args != "":
			id, err := strconv.ParseInt(strings.Fields(args)[0], 10, 64)
			if err != nil {
				return "Usage: /stats, /stats <user id>, or reply to someone with /stats.", nil
			}
			userID = id
		case m.ReplyToMessage != nil && m.ReplyToMessage.From != nil && !m.ReplyToMessage.From.IsBot &&
			m.ReplyToMessage.ID != m.MessageThreadID:
			userID, name = m.ReplyToMessage.From.ID, fullName(m.ReplyToMessage.From)
		case m.From != nil:
			userID, name = m.From.ID, fullName(m.From)
		default:
			return "", nil
		}
	}
	st, err := a.stats.PlayerStats(ctx, userID)
	if err != nil {
		return "", err
	}
	if st == nil {
		return "No Black Werewolf stats for that player yet.", nil
	}
	if p, _ := a.stats.Player(ctx, userID); p != nil && p.Name != "" {
		name = p.Name
	}
	if name == "" {
		name = strconv.FormatInt(userID, 10)
	}
	return format.PlayerStats(name, st), nil
}

func (a *App) groupStatsText(ctx context.Context, groupID int64) (string, error) {
	g, err := a.stats.Group(ctx, groupID)
	if err != nil {
		return "", err
	}
	if g == nil {
		return "No Black Werewolf games found for this group.", nil
	}
	games := int64(-1)
	if n, ok, err := a.stats.GamesPlayed(ctx, groupID); err == nil && ok {
		games = n
	}
	return format.GroupStats(g, games), nil
}
