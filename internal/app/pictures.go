package app

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"time"

	"github.com/go-telegram/bot"
	"github.com/go-telegram/bot/models"

	"github.com/dllz/bww-admin-helper-bot/internal/plugin"
)

// Topics and pictures for plugins (the rest of plugin.Host is in plugins.go).

const maxDownload = 20 << 20 // Telegram's limit for bots

func (h *pluginHost) CreateTopic(ctx context.Context, name string) (int, error) {
	if p := parseTopicName(name); p.Username != "" || p.UserID != 0 {
		return 0, errors.New("the name looks like a ticket's: it has an @username or a user ID in it")
	}
	topic, err := withRetry(ctx, func() (*models.ForumTopic, error) {
		return h.app.tg.CreateForumTopic(ctx, &bot.CreateForumTopicParams{ChatID: h.app.cfg.SupportChatID, Name: name})
	})
	if err != nil {
		return 0, err
	}
	return topic.MessageThreadID, nil
}

func (h *pluginHost) PostPicture(ctx context.Context, threadID int, pic plugin.Picture, caption string, buttons ...plugin.Button) (int, error) {
	file := &models.InputFileString{Data: pic.FileID}
	msg, err := withRetry(ctx, func() (*models.Message, error) {
		if pic.AsFile {
			return h.app.tg.SendDocument(ctx, &bot.SendDocumentParams{
				ChatID: h.app.cfg.SupportChatID, MessageThreadID: threadID, Document: file,
				Caption: caption, ParseMode: models.ParseModeHTML, ReplyMarkup: h.markup(buttons),
			})
		}
		return h.app.tg.SendPhoto(ctx, &bot.SendPhotoParams{
			ChatID: h.app.cfg.SupportChatID, MessageThreadID: threadID, Photo: file,
			Caption: caption, ParseMode: models.ParseModeHTML, ReplyMarkup: h.markup(buttons),
		})
	})
	if topicGone(err) {
		return 0, plugin.ErrTopicGone
	}
	if err != nil {
		return 0, err
	}
	return msg.ID, nil
}

func (h *pluginHost) EditCaption(ctx context.Context, messageID int, caption string, buttons ...plugin.Button) error {
	_, err := withRetry(ctx, func() (*models.Message, error) {
		return h.app.tg.EditMessageCaption(ctx, &bot.EditMessageCaptionParams{
			ChatID: h.app.cfg.SupportChatID, MessageID: messageID, Caption: caption,
			ParseMode: models.ParseModeHTML, ReplyMarkup: h.markup(buttons),
		})
	})
	if notModified(err) {
		return nil
	}
	return err
}

func (h *pluginHost) ReplacePicture(ctx context.Context, messageID int, pic plugin.Picture, caption string, buttons ...plugin.Button) error {
	var media models.InputMedia = &models.InputMediaPhoto{Media: pic.FileID, Caption: caption, ParseMode: models.ParseModeHTML}
	if pic.AsFile {
		media = &models.InputMediaDocument{Media: pic.FileID, Caption: caption, ParseMode: models.ParseModeHTML}
	}
	_, err := withRetry(ctx, func() (*models.Message, error) {
		return h.app.tg.EditMessageMedia(ctx, &bot.EditMessageMediaParams{
			ChatID: h.app.cfg.SupportChatID, MessageID: messageID, Media: media, ReplyMarkup: h.markup(buttons),
		})
	})
	if notModified(err) {
		return nil
	}
	return err
}

func (h *pluginHost) DeletePost(ctx context.Context, messageID int) error {
	_, err := withRetry(ctx, func() (bool, error) {
		return h.app.tg.DeleteMessage(ctx, &bot.DeleteMessageParams{ChatID: h.app.cfg.SupportChatID, MessageID: messageID})
	})
	if errContains(err, "message to delete not found") { // someone was faster
		return nil
	}
	return err
}

func (h *pluginHost) Download(ctx context.Context, fileID string) ([]byte, error) {
	f, err := withRetry(ctx, func() (*models.File, error) {
		return h.app.tg.GetFile(ctx, &bot.GetFileParams{FileID: fileID})
	})
	if err != nil {
		return nil, err
	}
	if filepath.IsAbs(f.FilePath) { // a self-hosted Bot API server in --local mode gives a path on disk
		return os.ReadFile(f.FilePath)
	}
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	// The link contains the bot token, so it must never end up in an error or the log.
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, h.app.tg.FileDownloadLink(f), nil)
	if err != nil {
		return nil, errors.New("download: bad file link")
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		var ue *url.Error
		if errors.As(err, &ue) {
			err = ue.Err
		}
		return nil, fmt.Errorf("download: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("download: HTTP %d", resp.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxDownload+1))
	if err != nil {
		return nil, fmt.Errorf("download: %w", err)
	}
	if len(data) > maxDownload {
		return nil, errors.New("download: file is too big")
	}
	return data, nil
}
