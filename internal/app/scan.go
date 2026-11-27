package app

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"time"

	"github.com/go-telegram/bot"
	"github.com/go-telegram/bot/models"
)

// The topic scan finds topics that another bot (e.g. Livegram) created before this bot took over.
//
// The Bot API can't list topics, and a topic's ID is the ID of the message that created it.
// So the scan walks message IDs from newest to oldest:
//  1. a "typing…" action tells cheaply whether an ID is a topic (nothing is posted);
//  2. for topics it posts a short note. Telegram's answer includes the topic's name, which is saved.
//     Notes in topics that don't look like tickets (no @username or ID in the name) are deleted again.
//
// Progress is saved, so a restart continues where it stopped. With the names saved, a user's
// first message is matched to their old topic straight away (see findOldTopic).

const (
	keyScanNext = "topic_scan_next" // next message ID to check
	keyScanDone = "topic_scan_done" // "1" when finished

	scanPace         = 40 * time.Millisecond // ~25 checks per second
	scanSaveEvery    = 250
	scanMaxAnomalies = 3
)

// scanTiming can be shortened in tests.
var scanTiming = struct{ pace, statusEvery time.Duration }{scanPace, 30 * time.Second}

// StartTopicScan runs the scan in the background unless it has already finished.
func (a *App) StartTopicScan(ctx context.Context) {
	m, err := a.st.Settings(ctx)
	if err != nil || m[keyScanDone] == "1" {
		return
	}
	a.bgWG.Add(1)
	go func() {
		defer a.bgWG.Done()
		if err := a.scanTopics(ctx); err != nil && !errors.Is(err, context.Canceled) {
			a.log.Warn("topic scan stopped", "err", err)
		}
	}()
}

func (a *App) scanTopics(ctx context.Context) error {
	if !a.scanning.CompareAndSwap(false, true) {
		return errors.New("a scan is already running")
	}
	defer a.scanning.Store(false)

	status := a.send(ctx, a.cfg.SupportChatID, 0,
		"🔍 Looking for old ticket topics so they link to users automatically. This runs in the background.", false)
	if status == nil {
		return errors.New("can't post in the support group")
	}
	settingsMap, err := a.st.Settings(ctx)
	if err != nil {
		return err
	}
	next := status.ID - 1
	if v, err := strconv.Atoi(settingsMap[keyScanNext]); err == nil && v > 0 && v < next {
		next = v
	}
	total := next
	found, anomalies := 0, 0
	lastStatus := time.Now()

	for id := next; id >= 2; id-- {
		if err := ctx.Err(); err != nil {
			_ = a.st.SetSetting(context.Background(), keyScanNext, strconv.Itoa(id))
			return err
		}
		if (next-id)%scanSaveEvery == 0 {
			_ = a.st.SetSetting(ctx, keyScanNext, strconv.Itoa(id))
		}
		if time.Since(lastStatus) > scanTiming.statusEvery {
			lastStatus = time.Now()
			a.editStatus(ctx, status.ID, fmt.Sprintf("🔍 Looking for old ticket topics… %d%% done, %d found so far.",
				100*(total-id)/max(total, 1), found))
		}
		ticket, isTicket, err := a.probeTopic(ctx, id)
		switch {
		case errors.Is(err, errNotATopicAnswer):
			anomalies++
			if anomalies >= scanMaxAnomalies {
				a.editStatus(ctx, status.ID, "⚠️ Stopped looking for old topics: Telegram answered in an unexpected way. "+
					"Old topics still link when staff reply to a forwarded message or use /link.")
				_ = a.st.SetSetting(ctx, keyScanDone, "1")
				return err
			}
		case err != nil:
			return err
		case isTicket:
			found++
			_ = ticket
		}
	}
	_ = a.st.SetSetting(ctx, keyScanDone, "1")
	_ = a.st.SetSetting(ctx, keyScanNext, "")
	a.editStatus(ctx, status.ID, fmt.Sprintf("✅ Found %d old ticket topics. They link to their users automatically "+
		"when those users write to the bot again. /link links one by hand.", found))
	return nil
}

var errNotATopicAnswer = errors.New("message was not posted in a topic")

// probeTopic checks whether message ID id is a topic and, if so, learns its name.
func (a *App) probeTopic(ctx context.Context, id int) (name string, isTicket bool, err error) {
	if t, _ := a.st.TicketByThread(ctx, id); t != nil {
		return "", false, nil // already ours
	}
	if n, _ := a.st.TopicName(ctx, id); n != "" {
		return n, false, nil // already known
	}
	time.Sleep(scanTiming.pace)
	if _, err := waitFlood(ctx, func() (bool, error) {
		return a.tg.SendChatAction(ctx, &bot.SendChatActionParams{
			ChatID: a.cfg.SupportChatID, MessageThreadID: id, Action: models.ChatActionTyping,
		})
	}); err != nil {
		return "", false, ignoreProbeError(err)
	}
	note := "🔄 This ticket is now handled by @" + a.botUsername + ". It links to the user automatically when they " +
		"write again. To link it now, reply to one of their forwarded messages or use /link."
	msg, err := waitFlood(ctx, func() (*models.Message, error) {
		return a.tg.SendMessage(ctx, &bot.SendMessageParams{
			ChatID: a.cfg.SupportChatID, MessageThreadID: id, Text: note, DisableNotification: true,
		})
	})
	if err != nil {
		return "", false, ignoreProbeError(err)
	}
	created := msg.ReplyToMessage
	if !msg.IsTopicMessage || msg.MessageThreadID != id || created == nil || created.ForumTopicCreated == nil {
		a.deleteQuietly(ctx, msg.ID)
		return "", false, errNotATopicAnswer
	}
	name = created.ForumTopicCreated.Name
	if err := a.st.SaveTopic(ctx, id, name); err != nil {
		return "", false, err
	}
	p := parseTopicName(name)
	if p.Username == "" && p.UserID == 0 {
		a.deleteQuietly(ctx, msg.ID) // a team topic, not a ticket: leave no trace
		return name, false, nil
	}
	return name, true, nil
}

// ignoreProbeError turns "not a topic" answers into nil and keeps real failures.
func ignoreProbeError(err error) error {
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return err
	}
	if errors.Is(err, bot.ErrorBadRequest) || errors.Is(err, bot.ErrorForbidden) || errors.Is(err, bot.ErrorNotFound) {
		return nil // e.g. "message thread not found", or a topic the bot can't post in
	}
	return err
}

// waitFlood runs a call, sleeping out flood control as long as it takes.
func waitFlood[T any](ctx context.Context, call func() (T, error)) (T, error) {
	for {
		v, err := call()
		var tooMany *bot.TooManyRequestsError
		if !errors.As(err, &tooMany) {
			return v, err
		}
		select {
		case <-time.After(time.Duration(tooMany.RetryAfter)*time.Second + 500*time.Millisecond):
		case <-ctx.Done():
			return v, ctx.Err()
		}
	}
}

func (a *App) deleteQuietly(ctx context.Context, msgID int) {
	if _, err := a.tg.DeleteMessage(ctx, &bot.DeleteMessageParams{ChatID: a.cfg.SupportChatID, MessageID: msgID}); err != nil {
		a.log.Info("delete probe message", "err", err)
	}
}

func (a *App) editStatus(ctx context.Context, msgID int, text string) {
	if _, err := a.tg.EditMessageText(ctx, &bot.EditMessageTextParams{
		ChatID: a.cfg.SupportChatID, MessageID: msgID, Text: text,
	}); err != nil && !notModified(err) {
		a.log.Info("scan status", "err", err)
	}
}

// rescan handles /scan: forget progress and look for old topics again.
func (a *App) rescan(ctx context.Context, m *models.Message) {
	if !a.isAdmin(ctx, m) {
		a.reply(ctx, m, "Only admins of this group can start a scan.", false)
		return
	}
	if a.scanning.Load() {
		a.reply(ctx, m, "A scan is already running.", false)
		return
	}
	_ = a.st.SetSetting(ctx, keyScanDone, "")
	_ = a.st.SetSetting(ctx, keyScanNext, "")
	a.StartTopicScan(a.lifetime)
}
