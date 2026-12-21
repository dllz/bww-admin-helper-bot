package app

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/go-telegram/bot"
	"github.com/go-telegram/bot/models"

	"github.com/dllz/bww-admin-helper-bot/internal/plugin"
)

func pluginEnv(t *testing.T) (*env, plugin.Host) {
	t.Helper()
	e, p := newEnv(t, false), &testPlugin{}
	if err := e.app.EnablePlugins(p); err != nil {
		t.Fatal(err)
	}
	return e, p.h
}

func TestPluginTopic(t *testing.T) {
	e, h := pluginEnv(t)
	ctx := context.Background()
	if id, err := h.CreateTopic(ctx, "📸 Best wolf 2026"); err != nil || id != 101 {
		t.Fatalf("got %d %v", id, err)
	}
	for _, name := range []string{"by @ann_w", "player 12345678"} {
		if _, err := h.CreateTopic(ctx, name); err == nil {
			t.Errorf("%q would be taken for a user's topic", name)
		}
	}
	if len(e.tg.topics) != 1 {
		t.Fatalf("topics: %d", len(e.tg.topics))
	}
}

func TestPluginPictures(t *testing.T) {
	e, h := pluginEnv(t)
	ctx := context.Background()
	id, err := h.PostPicture(ctx, 5, plugin.Picture{FileID: "ph"}, "<b>x</b>",
		plugin.Button{Text: "1", Data: "a"}, plugin.Button{Text: "2", Data: "b"}, plugin.Button{Text: "3", Data: "c", NewRow: true})
	if err != nil || id == 0 {
		t.Fatal(id, err)
	}
	p := e.tg.photos[0]
	kb := p.ReplyMarkup.(*models.InlineKeyboardMarkup).InlineKeyboard
	if p.ChatID != support || p.MessageThreadID != 5 || p.Photo.(*models.InputFileString).Data != "ph" ||
		len(kb) != 2 || len(kb[0]) != 2 || kb[1][0].CallbackData != "test:c" {
		t.Fatalf("photo: %+v %+v", p, kb)
	}
	if _, err := h.PostPicture(ctx, 5, plugin.Picture{FileID: "doc", AsFile: true}, "x"); err != nil || len(e.tg.documents) != 1 {
		t.Fatal("a file must stay a file", err)
	}
	e.tg.pictureErr = fmt.Errorf("%w, Bad Request: message thread not found", bot.ErrorBadRequest)
	if _, err := h.PostPicture(ctx, 5, plugin.Picture{FileID: "ph"}, "x"); !errors.Is(err, plugin.ErrTopicGone) {
		t.Fatalf("got %v", err)
	}
	if err := h.EditCaption(ctx, id, "new"); err != nil || len(e.tg.captions) != 1 || e.tg.captions[0].Caption != "new" {
		t.Fatal("caption not edited", err)
	}
}

func TestPluginDownload(t *testing.T) {
	e, h := pluginEnv(t)
	ctx := context.Background()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/file/botSECRET/photos/1.jpg" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		_, _ = w.Write([]byte("pixels"))
	}))
	e.tg.fileServer, e.tg.filePath = srv.URL, "photos/1.jpg"
	if b, err := h.Download(ctx, "f"); err != nil || string(b) != "pixels" {
		t.Fatalf("got %q %v", b, err)
	}
	e.tg.filePath = "gone"
	if _, err := h.Download(ctx, "f"); err == nil {
		t.Fatal("expected HTTP 404")
	}
	srv.Close()
	if _, err := h.Download(ctx, "f"); err == nil || strings.Contains(err.Error(), "SECRET") {
		t.Fatalf("an error must not contain the bot token: %v", err)
	}
	e.tg.filePath = filepath.Join(t.TempDir(), "local.jpg") // Bot API server in --local mode
	if err := os.WriteFile(e.tg.filePath, []byte("local"), 0o600); err != nil {
		t.Fatal(err)
	}
	if b, err := h.Download(ctx, "f"); err != nil || string(b) != "local" {
		t.Fatalf("got %q %v", b, err)
	}
}

func TestReplaceAndDeletePictures(t *testing.T) {
	e := newEnv(t, false)
	h := &pluginHost{app: e.app, name: "x"}
	ctx := context.Background()
	for _, asFile := range []bool{false, true} {
		if err := h.ReplacePicture(ctx, 5, plugin.Picture{FileID: "f", AsFile: asFile}, "<b>x</b>"); err != nil {
			t.Fatal(err)
		}
		if _, doc := e.tg.media[len(e.tg.media)-1].Media.(*models.InputMediaDocument); doc != asFile {
			t.Fatalf("as file %v: %+v", asFile, e.tg.media)
		}
	}
	if err := h.DeletePost(ctx, 5); err != nil {
		t.Fatal(err)
	}
}
