package app

import (
	"context"
	"strconv"
	"strings"

	"github.com/go-telegram/bot"
	"github.com/go-telegram/bot/models"
)

// changes is what's new for the admins, oldest first. Add an entry with the next number when an update has
// something they will notice, in a few short lines. It's posted once, after the update.
var changes = []change{
	{1, []string{
		"picture contests with /startcontest, can end by itself when a special starts",
		"pics get checked for AI, its only a hint so still have a look yourself",
		"players get 3 pics max, one in at a time",
		"Eliminate button takes a pic out, /contestentries goes through whats left",
		"players can request a special with /special, you approve it in the specials topic",
		"players can book a name by just messaging the bot",
		"/booked in the game group posts who booked which name, use it when the special starts",
		"reply /process to an old message to run it through the bot again",
		"typo in a command gets you a did you mean",
	}},
	{2, []string{
		"/booked and /specialnames also show the names that are still free, if the special has a list of names",
	}},
	{3, []string{
		"tickets now show everything the bot says to a player and what they answer, also when they book a name or fill in the form for a special",
		"no more notifications when a player is just talking to the bot, only when its for us",
	}},
	{4, []string{
		"a players chat with the bot is now one message in the ticket that gets edited, so you only get a notification for the first one",
		"that one comes without sound, telegram doesnt let bots skip it completely. careful, /delete on it removes the whole chat for the player",
	}},
	{5, []string{
		"reply /autopin to a message in the game group or admin chat and it stays pinned for as long as you pick, like 2h, 3d, until a special starts or till the contest ends",
		"if something else gets pinned it comes back after. player list goes when joining ends, other stuff after the game or an hour",
		"30 min before a special i tag you all in the admin chat, 25 min before the players get a pinned reminder in the group",
	}},
	{6, []string{
		"if a bot message gets pinned over yours and i cant see if its for a game, i ask in the group how long it should stay. only we can click it, no answer is an hour max",
	}},
}

type change struct {
	N     int
	Lines []string // HTML
}

const keyChanges = "changes_posted" // number of the last entry that was posted

// AnnounceChanges posts what's new since the last update in the admin chats, or in General if there are none.
func (a *App) AnnounceChanges(ctx context.Context) {
	m, err := a.st.Settings(ctx)
	if err != nil {
		a.log.Error("read settings", "err", err)
		return
	}
	last := changes[len(changes)-1].N
	seen, err := strconv.Atoi(m[keyChanges])
	if err != nil { // the first time only the newest
		seen = last - 1
	}
	var lines []string
	for _, c := range changes {
		if c.N > seen {
			lines = append(lines, c.Lines...)
		}
	}
	if len(lines) == 0 {
		return
	}
	chats := a.AdminChats()
	if len(chats) == 0 {
		chats = []int64{a.cfg.SupportChatID}
	}
	sent := false
	for _, id := range chats {
		p := &bot.SendMessageParams{ChatID: id, Text: "🆕 <b>New in the bot</b>\n• " + strings.Join(lines, "\n• "), ParseMode: models.ParseModeHTML}
		if _, err := withRetry(ctx, func() (*models.Message, error) { return a.tg.SendMessage(ctx, p) }); err != nil {
			a.log.Warn("post what's new", "chat", id, "err", err)
			continue
		}
		sent = true
	}
	if !sent {
		return // tried again at the next start
	}
	if err := a.saveSetting(ctx, keyChanges, strconv.Itoa(last)); err != nil {
		a.log.Error("save setting", "err", err)
	}
}
