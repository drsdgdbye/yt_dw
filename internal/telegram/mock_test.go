package telegram

import (
	"context"
	"io"
	"strings"

	"yt_dw/internal/downloader"

	"github.com/go-telegram/bot"
	"github.com/go-telegram/bot/models"
)

type mockBot struct {
	groupFn           func(*bot.SendMediaGroupParams) error
	document          *bot.SendDocumentParams
	sendMessageFn     func(ctx context.Context, params *bot.SendMessageParams) (*models.Message, error)
	editMessageTextFn func(ctx context.Context, params *bot.EditMessageTextParams) (*models.Message, error)
	sendVideoFn       func(ctx context.Context, params *bot.SendVideoParams) (*models.Message, error)
	sendPhotoFn       func(ctx context.Context, params *bot.SendPhotoParams) (*models.Message, error)
	answerCallbackFn  func(ctx context.Context, params *bot.AnswerCallbackQueryParams) (bool, error)
}

func (m *mockBot) SendMediaGroup(_ context.Context, p *bot.SendMediaGroupParams) ([]*models.Message, error) {
	return nil, m.groupFn(p)
}

func (m *mockBot) SendDocument(_ context.Context, p *bot.SendDocumentParams) (*models.Message, error) {
	m.document = p
	return &models.Message{}, nil
}
func (m *mockBot) SendMessage(ctx context.Context, params *bot.SendMessageParams) (*models.Message, error) {
	if m.sendMessageFn != nil {
		return m.sendMessageFn(ctx, params)
	}
	return &models.Message{ID: 1, Chat: models.Chat{ID: 123}}, nil
}

func (m *mockBot) EditMessageText(ctx context.Context, params *bot.EditMessageTextParams) (*models.Message, error) {
	if m.editMessageTextFn != nil {
		return m.editMessageTextFn(ctx, params)
	}
	return &models.Message{}, nil
}

func (m *mockBot) SendVideo(ctx context.Context, params *bot.SendVideoParams) (*models.Message, error) {
	if m.sendVideoFn != nil {
		return m.sendVideoFn(ctx, params)
	}
	return &models.Message{}, nil
}

func (m *mockBot) SendPhoto(ctx context.Context, params *bot.SendPhotoParams) (*models.Message, error) {
	if m.sendPhotoFn != nil {
		return m.sendPhotoFn(ctx, params)
	}
	return &models.Message{}, nil
}

func (m *mockBot) AnswerCallbackQuery(ctx context.Context, params *bot.AnswerCallbackQueryParams) (bool, error) {
	if m.answerCallbackFn != nil {
		return m.answerCallbackFn(ctx, params)
	}
	return true, nil
}

type mockDownloader struct {
	cleanup        func()
	downloadFn     func(ctx context.Context, link string, progress func(string)) (string, error)
	listFn         func(ctx context.Context, link string) ([]downloader.Media, error)
	downloadItemFn func(ctx context.Context, link string, index int, progress func(string)) (string, error)
}

func (m *mockDownloader) Download(ctx context.Context, link string, index int, progress func(string)) (downloader.Result, error) {
	name := "video.mp4"
	var err error
	if index > 0 && m.downloadItemFn != nil {
		name, err = m.downloadItemFn(ctx, link, index, progress)
	} else if index == 0 && m.downloadFn != nil {
		name, err = m.downloadFn(ctx, link, progress)
	}
	return downloader.Result{Name: name, Processing: "original", Cleanup: m.cleanup}, err
}

func (m *mockDownloader) List(ctx context.Context, link string) ([]downloader.Media, error) {
	if m.listFn != nil {
		return m.listFn(ctx, link)
	}
	return []downloader.Media{{Index: 1, Kind: "video"}}, nil
}

type mockFileStore struct {
	openFn func(name string) (io.ReadCloser, error)
}

func (m *mockFileStore) Open(name string) (io.ReadCloser, error) {
	if m.openFn != nil {
		return m.openFn(name)
	}
	return io.NopCloser(strings.NewReader("data")), nil
}
