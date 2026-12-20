package telegram

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"path/filepath"
	"strings"

	"github.com/go-telegram/bot"
	"github.com/go-telegram/bot/models"
	"yt_dw/internal/downloader"
	"yt_dw/internal/stats"
)

func uploadCode(err error, fallback string) string {
	switch {
	case bot.IsTooManyRequestsError(err):
		return "telegram_rate_limit"
	case errors.Is(err, context.DeadlineExceeded):
		return "telegram_timeout"
	case errors.Is(err, bot.ErrorForbidden):
		return "telegram_forbidden"
	}
	return fallback
}

func (h *Handler) sendSelection(ctx context.Context, b BotClient, msg int, e stats.Event, ids []int) {
	if len(ids) == 1 {
		ClearKeyboard(ctx, b, e.ChatID, msg, "Downloading...")
		h.sendItem(ctx, b, e.ChatID, msg, e.URL, ids[0], e)
		return
	}
	select {
	case h.albums <- struct{}{}:
		defer func() { <-h.albums }()
	default:
		EditMessage(ctx, b, e.ChatID, msg, "All download slots are busy. Please send the link again later.")
		return
	}
	ClearKeyboard(ctx, b, e.ChatID, msg, "Downloading album...")
	total := len(ids)
	var failed []string
	for len(ids) > 0 && ctx.Err() == nil {
		n := min(len(ids), 10)
		if len(ids) == 11 {
			n = 9
		}
		bad, pause := h.sendBatch(ctx, b, msg, e, ids[:n], total-len(ids), total)
		failed = append(failed, bad...)
		ids = ids[n:]
		if pause != "" {
			EditMessage(ctx, b, e.ChatID, msg, fmt.Sprintf("Sent %d of %d. %s", total-len(ids)-len(failed), total, pause))
			return
		}
	}
	if ctx.Err() != nil {
		return
	}
	text := fmt.Sprintf("Sent %d of %d.", total-len(failed), total)
	if len(failed) > 0 {
		text += "\nCouldn't send: " + strings.Join(failed, ", ")
	}
	EditMessage(ctx, b, e.ChatID, msg, text)
}

type attachment struct {
	reason     string
	index      int
	name, kind string
	file       io.ReadCloser
}

func (h *Handler) openItem(ctx context.Context, e stats.Event, index int) (attachment, string) {
	r, err := h.downloader.Download(ctx, e.URL, index, nil)
	if err != nil {
		stage := "download"
		var se *downloader.ScriptError
		if errors.As(err, &se) && se.Stage != "" {
			stage = se.Stage
		}
		h.failed(e, stage, downloadErrorCode(err))
		if downloadErrorCode(err) == "rate_limit" {
			return attachment{}, downloadErrorMessage(err)
		}
		return attachment{}, ""
	}
	// В Linux открытый дескриптор остаётся доступным после удаления каталога задания.
	if r.Cleanup != nil {
		defer r.Cleanup()
	}
	if !filepath.IsLocal(r.Name) || !isImageFile(r.Name) && filepath.Ext(r.Name) != ".mp4" {
		h.failed(e, "verification", "invalid_output")
		return attachment{}, ""
	}
	f, err := h.store.Open(r.Name)
	if err != nil {
		h.failed(e, "storage", "open_error")
		return attachment{}, ""
	}
	return attachment{r.Reason, index, fmt.Sprintf("media%d%s", index, filepath.Ext(r.Name)), r.Processing, f}, ""
}
func (h *Handler) sendBatch(ctx context.Context, b BotClient, msg int, e stats.Event, ids []int, offset, total int) ([]string, string) {
	var pause string
	var files []attachment
	var failed []string
	for i, id := range ids {
		if ctx.Err() != nil {
			return failed, ""
		}
		EditMessage(ctx, b, e.ChatID, msg, fmt.Sprintf("Downloading item %d of %d...", offset+i+1, total))
		a, reason := h.openItem(ctx, e, id)
		if reason != "" {
			pause = reason
			for _, remaining := range ids[i:] {
				failed = append(failed, fmt.Sprint(remaining))
			}
			break
		}
		if a.file == nil {
			failed = append(failed, fmt.Sprint(id))
			continue
		}
		defer a.file.Close()
		files = append(files, a)
	}
	if len(files) == 0 {
		return failed, pause
	}
	EditMessage(ctx, b, e.ChatID, msg, "Sending album...")
	err := uploadBatch(ctx, b, e.ChatID, files)
	if err != nil {
		slog.ErrorContext(ctx, "Отправка альбома", "error", err, "chatID", e.ChatID)
	}
	for _, a := range files {
		if err != nil {
			h.failed(e, "upload", uploadCode(err, "send_album_error"))
			failed = append(failed, fmt.Sprint(a.index))
			continue
		}
		e.Processing = a.kind
		e.Reason = a.reason
		h.stats.Record(e)
	}
	return failed, pause
}
func uploadBatch(ctx context.Context, b BotClient, chat int64, files []attachment) error {
	if len(files) == 1 {
		a := files[0]
		file := &models.InputFileUpload{Filename: a.name, Data: a.file}
		if isImageFile(a.name) {
			_, err := b.SendPhoto(ctx, &bot.SendPhotoParams{ChatID: chat, Photo: file})
			return err
		}
		_, err := b.SendVideo(ctx, &bot.SendVideoParams{ChatID: chat, Video: file})
		return err
	}
	media := make([]models.InputMedia, 0, len(files))
	for _, a := range files {
		ref := "attach://" + a.name
		if isImageFile(a.name) {
			media = append(media, &models.InputMediaPhoto{Media: ref, MediaAttachment: a.file})
		} else {
			media = append(media, &models.InputMediaVideo{Media: ref, MediaAttachment: a.file})
		}
	}
	_, err := b.SendMediaGroup(ctx, &bot.SendMediaGroupParams{ChatID: chat, Media: media})
	return err
}
