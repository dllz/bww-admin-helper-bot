package app

import (
	"context"
	"errors"
	"strings"
	"time"
	"unicode"

	"github.com/go-telegram/bot"
	"github.com/go-telegram/bot/models"
)

// Telegram is the subset of *bot.Bot the app uses, so tests can fake it.
type Telegram interface {
	SendMessage(ctx context.Context, p *bot.SendMessageParams) (*models.Message, error)
	CopyMessage(ctx context.Context, p *bot.CopyMessageParams) (*models.MessageID, error)
	EditMessageText(ctx context.Context, p *bot.EditMessageTextParams) (*models.Message, error)
	EditMessageCaption(ctx context.Context, p *bot.EditMessageCaptionParams) (*models.Message, error)
	EditMessageMedia(ctx context.Context, p *bot.EditMessageMediaParams) (*models.Message, error)
	CreateForumTopic(ctx context.Context, p *bot.CreateForumTopicParams) (*models.ForumTopic, error)
	CloseForumTopic(ctx context.Context, p *bot.CloseForumTopicParams) (bool, error)
	ReopenForumTopic(ctx context.Context, p *bot.ReopenForumTopicParams) (bool, error)
	PinChatMessage(ctx context.Context, p *bot.PinChatMessageParams) (bool, error)
	UnpinChatMessage(ctx context.Context, p *bot.UnpinChatMessageParams) (bool, error)
	GetChatAdministrators(ctx context.Context, p *bot.GetChatAdministratorsParams) ([]models.ChatMember, error)
	ID() int64
	SetMyCommands(ctx context.Context, p *bot.SetMyCommandsParams) (bool, error)
	DeleteMyCommands(ctx context.Context, p *bot.DeleteMyCommandsParams) (bool, error)
	GetChat(ctx context.Context, p *bot.GetChatParams) (*models.ChatFullInfo, error)
	GetChatMember(ctx context.Context, p *bot.GetChatMemberParams) (*models.ChatMember, error)
	SendChatAction(ctx context.Context, p *bot.SendChatActionParams) (bool, error)
	DeleteMessage(ctx context.Context, p *bot.DeleteMessageParams) (bool, error)
	EditMessageReplyMarkup(ctx context.Context, p *bot.EditMessageReplyMarkupParams) (*models.Message, error)
	SendPhoto(ctx context.Context, p *bot.SendPhotoParams) (*models.Message, error)
	SendDocument(ctx context.Context, p *bot.SendDocumentParams) (*models.Message, error)
	GetFile(ctx context.Context, p *bot.GetFileParams) (*models.File, error)
	FileDownloadLink(f *models.File) string
	AnswerInlineQuery(ctx context.Context, p *bot.AnswerInlineQueryParams) (bool, error)
	AnswerCallbackQuery(ctx context.Context, p *bot.AnswerCallbackQueryParams) (bool, error)
}

// withRetry runs a Telegram call, waiting out flood control (HTTP 429) up to twice.
func withRetry[T any](ctx context.Context, call func() (T, error)) (T, error) {
	var zero T
	for attempt := 0; ; attempt++ {
		v, err := call()
		var tooMany *bot.TooManyRequestsError
		if err == nil || !errors.As(err, &tooMany) || attempt == 2 {
			return v, err
		}
		select {
		case <-time.After(time.Duration(tooMany.RetryAfter)*time.Second + 500*time.Millisecond):
		case <-ctx.Done():
			return zero, ctx.Err()
		}
	}
}

func errContains(err error, parts ...string) bool {
	if err == nil {
		return false
	}
	s := strings.ToLower(err.Error())
	for _, p := range parts {
		if strings.Contains(s, p) {
			return true
		}
	}
	return false
}

// topicGone reports whether Telegram rejected a call because the topic was deleted.
func topicGone(err error) bool {
	return errContains(err, "message thread not found", "topic_deleted", "topic_id_invalid", "thread not found")
}

func notModified(err error) bool {
	return errContains(err, "message is not modified", "topic_not_modified")
}

// copyable reports whether a message has content copyMessage can relay (not a service message).
func copyable(m *models.Message) bool {
	return m.Text != "" || len(m.Photo) > 0 || m.Animation != nil || m.Audio != nil || m.Document != nil ||
		m.Sticker != nil || m.Video != nil || m.VideoNote != nil || m.Voice != nil || m.Contact != nil ||
		m.Dice != nil || m.Poll != nil || m.Venue != nil || m.Location != nil || m.RichMessage != nil
}

// command splits "/cmd@bot args" into ("cmd", "args"). ok=false if the text isn't a
// command or is addressed to another bot.
func command(text, botUsername string) (name, args string, ok bool) {
	if !strings.HasPrefix(text, "/") {
		return "", "", false
	}
	head, rest := text[1:], ""
	if i := strings.IndexFunc(head, unicode.IsSpace); i >= 0 {
		head, rest = head[:i], head[i+1:]
	}
	name, target, addressed := strings.Cut(head, "@")
	if addressed && !strings.EqualFold(target, botUsername) {
		return "", "", false
	}
	return strings.ToLower(name), strings.TrimSpace(rest), name != ""
}

func fullName(u *models.User) string {
	name := strings.TrimSpace(u.FirstName + " " + u.LastName)
	if name == "" {
		name = u.Username
	}
	return name
}
