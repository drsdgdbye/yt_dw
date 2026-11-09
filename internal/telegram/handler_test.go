package telegram

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"yt_dw/internal/bans"
	"yt_dw/internal/downloader"
	"yt_dw/internal/filestore"
	"yt_dw/internal/stats"

	"github.com/go-telegram/bot"
	"github.com/go-telegram/bot/models"
)

type mockFileInfo struct {
	name    string
	size    int64
	mode    os.FileMode
	modTime time.Time
	isDir   bool
}

func (m *mockFileInfo) Name() string       { return m.name }
func (m *mockFileInfo) Size() int64        { return m.size }
func (m *mockFileInfo) Mode() os.FileMode  { return m.mode }
func (m *mockFileInfo) ModTime() time.Time { return m.modTime }
func (m *mockFileInfo) IsDir() bool        { return m.isDir }
func (m *mockFileInfo) Sys() interface{}   { return nil }

type statReadCloser struct {
	io.ReadCloser
	size int64
}

func (s *statReadCloser) Stat() (os.FileInfo, error) {
	return &mockFileInfo{size: s.size}, nil
}

func newTestHandler(t *testing.T, d downloader.Downloader, s filestore.FileStore) *Handler {
	t.Helper()
	st := stats.New(filepath.Join(t.TempDir(), "stats.json"))
	return NewHandler(d, s, st, nil, nil)
}

func TestHandler_Start_NilMessage(t *testing.T) {
	h := newTestHandler(t, &mockDownloader{}, &mockFileStore{})
	h.Start(context.Background(), nil, &models.Update{})
}

func TestHandler_Default_NilMessage(t *testing.T) {
	b := &mockBot{
		sendMessageFn: func(ctx context.Context, params *bot.SendMessageParams) (*models.Message, error) {
			t.Error("unexpected call for nil message")
			return nil, nil
		},
	}
	h := newTestHandler(t, &mockDownloader{}, &mockFileStore{})
	h.Default(context.Background(), b, &models.Update{})
}

func TestHandler_Default_SendsMessage(t *testing.T) {
	var called bool
	b := &mockBot{
		sendMessageFn: func(ctx context.Context, params *bot.SendMessageParams) (*models.Message, error) {
			called = true
			if params.ChatID != int64(42) {
				t.Errorf("got chatID %v, want 42", params.ChatID)
			}
			return &models.Message{}, nil
		},
	}
	h := newTestHandler(t, &mockDownloader{}, &mockFileStore{})
	h.Default(context.Background(), b, &models.Update{
		Message: &models.Message{Chat: models.Chat{ID: 42}},
	})
	if !called {
		t.Fatal("SendMessage was not called")
	}
}

func TestHandler_Start_Success(t *testing.T) {
	var called bool
	b := &mockBot{
		sendMessageFn: func(ctx context.Context, params *bot.SendMessageParams) (*models.Message, error) {
			called = true
			if params.ChatID != int64(42) {
				t.Errorf("got chatID %v, want 42", params.ChatID)
			}
			if params.Text != "Стартуем 🚀" {
				t.Errorf("got text %q", params.Text)
			}
			return &models.Message{}, nil
		},
	}
	h := newTestHandler(t, &mockDownloader{}, &mockFileStore{})
	h.Start(context.Background(), b, &models.Update{
		Message: &models.Message{Chat: models.Chat{ID: 42}},
	})
	if !called {
		t.Fatal("SendMessage was not called")
	}
}

func TestHandler_Link_NilMessage(t *testing.T) {
	h := newTestHandler(t, &mockDownloader{}, &mockFileStore{})
	h.Link(context.Background(), nil, &models.Update{})
}

func TestHandler_Link_SendMessageFails(t *testing.T) {
	b := &mockBot{
		sendMessageFn: func(ctx context.Context, params *bot.SendMessageParams) (*models.Message, error) {
			return nil, errors.New("send error")
		},
	}
	h := newTestHandler(t, &mockDownloader{}, &mockFileStore{})
	h.Link(context.Background(), b, &models.Update{
		Message: &models.Message{Text: "https://youtube.com/watch?v=test"},
	})
}

func TestHandler_Link_NilMessageResponse(t *testing.T) {
	b := &mockBot{
		sendMessageFn: func(ctx context.Context, params *bot.SendMessageParams) (*models.Message, error) {
			return nil, nil
		},
	}
	h := newTestHandler(t, &mockDownloader{}, &mockFileStore{})
	h.Link(context.Background(), b, &models.Update{
		Message: &models.Message{Text: "https://youtube.com/watch?v=test"},
	})
}

func TestHandler_Link_InvalidURL(t *testing.T) {
	var errorEdit string
	b := &mockBot{
		sendMessageFn: func(ctx context.Context, params *bot.SendMessageParams) (*models.Message, error) {
			return &models.Message{ID: 1, Chat: models.Chat{ID: 100}}, nil
		},
		editMessageTextFn: func(ctx context.Context, params *bot.EditMessageTextParams) (*models.Message, error) {
			errorEdit = params.Text
			return &models.Message{}, nil
		},
	}
	h := newTestHandler(t, &mockDownloader{}, &mockFileStore{})
	h.Link(context.Background(), b, &models.Update{
		Message: &models.Message{Text: "not a url"},
	})
	if errorEdit != "Ссылка не валидна 😔" {
		t.Errorf("got edit %q", errorEdit)
	}
}

func TestHandler_Link_DownloadFails(t *testing.T) {
	var edits []string
	b := &mockBot{
		sendMessageFn: func(ctx context.Context, params *bot.SendMessageParams) (*models.Message, error) {
			return &models.Message{ID: 1, Chat: models.Chat{ID: 100}}, nil
		},
		editMessageTextFn: func(ctx context.Context, params *bot.EditMessageTextParams) (*models.Message, error) {
			edits = append(edits, params.Text)
			return &models.Message{}, nil
		},
	}
	dl := &mockDownloader{
		downloadFn: func(ctx context.Context, link string, progress func(string)) (string, error) {
			return "", errors.New("download failed")
		},
	}
	h := newTestHandler(t, dl, &mockFileStore{})
	h.Link(context.Background(), b, &models.Update{
		Message: &models.Message{Text: "https://youtube.com/watch?v=test"},
	})
	if len(edits) != 1 || edits[0] != "Что-то пошло не так" {
		t.Errorf("expected 'Что-то пошло не так', got %v", edits)
	}
}

func TestHandler_Link_PartFile(t *testing.T) {
	var edits []string
	b := &mockBot{
		sendMessageFn: func(ctx context.Context, params *bot.SendMessageParams) (*models.Message, error) {
			return &models.Message{ID: 1, Chat: models.Chat{ID: 100}}, nil
		},
		editMessageTextFn: func(ctx context.Context, params *bot.EditMessageTextParams) (*models.Message, error) {
			edits = append(edits, params.Text)
			return &models.Message{}, nil
		},
	}
	dl := &mockDownloader{
		downloadFn: func(ctx context.Context, link string, progress func(string)) (string, error) {
			return "video.part", nil
		},
	}
	h := newTestHandler(t, dl, &mockFileStore{})
	h.Link(context.Background(), b, &models.Update{
		Message: &models.Message{Text: "https://youtube.com/watch?v=test"},
	})
	if len(edits) < 1 || edits[len(edits)-1] != "Не удалось скачать медиа 😢" {
		t.Errorf("expected 'Не удалось скачать видео', got %v", edits)
	}
}

func TestHandler_Link_Success(t *testing.T) {
	var edits []string
	b := &mockBot{
		sendMessageFn: func(ctx context.Context, params *bot.SendMessageParams) (*models.Message, error) {
			return &models.Message{ID: 1, Chat: models.Chat{ID: 100}}, nil
		},
		editMessageTextFn: func(ctx context.Context, params *bot.EditMessageTextParams) (*models.Message, error) {
			edits = append(edits, params.Text)
			return &models.Message{}, nil
		},
		sendVideoFn: func(ctx context.Context, params *bot.SendVideoParams) (*models.Message, error) {
			return &models.Message{}, nil
		},
	}
	dl := &mockDownloader{
		downloadFn: func(ctx context.Context, link string, progress func(string)) (string, error) {
			return "result.mp4", nil
		},
	}
	h := newTestHandler(t, dl, &mockFileStore{})
	h.Link(context.Background(), b, &models.Update{
		Message: &models.Message{Text: "https://youtube.com/watch?v=test"},
	})
	if len(edits) < 1 || edits[len(edits)-1] != "🎉" {
		t.Errorf("expected success flow, got edits %v", edits)
	}
}

func TestHandler_sendMedia_EmptyFileName(t *testing.T) {
	b := &mockBot{
		editMessageTextFn: func(ctx context.Context, params *bot.EditMessageTextParams) (*models.Message, error) {
			if params.Text != "Не удалось скачать медиа 😢" {
				t.Errorf("got text %q", params.Text)
			}
			return &models.Message{}, nil
		},
	}
	h := newTestHandler(t, &mockDownloader{}, &mockFileStore{})
	h.sendMedia(context.Background(), b, 100, 1, "", "")
}

func TestHandler_sendMedia_PartFile(t *testing.T) {
	b := &mockBot{
		editMessageTextFn: func(ctx context.Context, params *bot.EditMessageTextParams) (*models.Message, error) {
			if params.Text != "Не удалось скачать медиа 😢" {
				t.Errorf("got text %q", params.Text)
			}
			return &models.Message{}, nil
		},
	}
	h := newTestHandler(t, &mockDownloader{}, &mockFileStore{})
	h.sendMedia(context.Background(), b, 100, 1, "video.part", "")
}

func TestHandler_sendMedia_FileNotFound(t *testing.T) {
	b := &mockBot{
		editMessageTextFn: func(ctx context.Context, params *bot.EditMessageTextParams) (*models.Message, error) {
			if params.Text != "Не удалось открыть видео 😢" {
				t.Errorf("got text %q", params.Text)
			}
			return &models.Message{}, nil
		},
	}
	fs := &mockFileStore{
		openFn: func(name string) (io.ReadCloser, error) {
			return nil, errors.New("not found")
		},
	}
	h := newTestHandler(t, &mockDownloader{}, fs)
	h.sendMedia(context.Background(), b, 100, 1, "video.mp4", "")
}

func TestHandler_sendMedia_SendFails(t *testing.T) {
	var edits []string
	b := &mockBot{
		editMessageTextFn: func(ctx context.Context, params *bot.EditMessageTextParams) (*models.Message, error) {
			edits = append(edits, params.Text)
			return &models.Message{}, nil
		},
		sendVideoFn: func(ctx context.Context, params *bot.SendVideoParams) (*models.Message, error) {
			if len(edits) == 0 || edits[len(edits)-1] != "Отправляю..." {
				t.Error("expected 'Отправляю...' edit before SendVideo")
			}
			return nil, errors.New("send error")
		},
	}
	fs := &mockFileStore{}
	h := newTestHandler(t, &mockDownloader{}, fs)
	h.sendMedia(context.Background(), b, 100, 1, "video.mp4", "")

	if len(edits) < 2 || edits[len(edits)-1] != "Не удалось отправить видео 😢" {
		t.Errorf("expected error edit, got %v", edits)
	}
}

func TestHandler_sendMedia_Success(t *testing.T) {
	var edits []string
	var removed bool
	b := &mockBot{
		editMessageTextFn: func(ctx context.Context, params *bot.EditMessageTextParams) (*models.Message, error) {
			edits = append(edits, params.Text)
			return &models.Message{}, nil
		},
		sendVideoFn: func(ctx context.Context, params *bot.SendVideoParams) (*models.Message, error) {
			return &models.Message{}, nil
		},
	}
	fs := &mockFileStore{
		openFn: func(name string) (io.ReadCloser, error) {
			if name != "video.mp4" {
				t.Errorf("got name %q, want %q", name, "video.mp4")
			}
			return io.NopCloser(strings.NewReader("data")), nil
		},
		removeFn: func(name string) error {
			removed = true
			if name != "video.mp4" {
				t.Errorf("got name %q for remove", name)
			}
			return nil
		},
	}
	h := newTestHandler(t, &mockDownloader{}, fs)
	h.sendMedia(context.Background(), b, 100, 1, "video.mp4", "")

	if len(edits) < 2 || edits[len(edits)-1] != "🎉" {
		t.Errorf("expected 🎉 as last edit, got %v", edits)
	}
	if !removed {
		t.Error("expected file to be removed")
	}
}

func TestHandler_sendMedia_RemoveError(t *testing.T) {
	b := &mockBot{
		editMessageTextFn: func(ctx context.Context, params *bot.EditMessageTextParams) (*models.Message, error) {
			return &models.Message{}, nil
		},
		sendVideoFn: func(ctx context.Context, params *bot.SendVideoParams) (*models.Message, error) {
			return &models.Message{}, nil
		},
	}
	fs := &mockFileStore{
		openFn: func(name string) (io.ReadCloser, error) {
			return io.NopCloser(strings.NewReader("data")), nil
		},
		removeFn: func(name string) error {
			return errors.New("remove error")
		},
	}
	h := newTestHandler(t, &mockDownloader{}, fs)
	h.sendMedia(context.Background(), b, 100, 1, "video.mp4", "")
}

func TestHandler_downloadByLink_Success(t *testing.T) {
	b := &mockBot{}
	dl := &mockDownloader{
		downloadFn: func(ctx context.Context, link string, progress func(string)) (string, error) {
			return "result.mp4", nil
		},
	}
	h := newTestHandler(t, dl, &mockFileStore{})
	fn, err := h.downloadByLink(context.Background(), b, 100, 1, "https://example.com/video", 0)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if fn != "result.mp4" {
		t.Errorf("got %q, want %q", fn, "result.mp4")
	}
}

func TestHandler_downloadByLink_Error(t *testing.T) {
	var errorEdit string
	b := &mockBot{
		editMessageTextFn: func(ctx context.Context, params *bot.EditMessageTextParams) (*models.Message, error) {
			errorEdit = params.Text
			return &models.Message{}, nil
		},
	}
	dl := &mockDownloader{
		downloadFn: func(ctx context.Context, link string, progress func(string)) (string, error) {
			return "", errors.New("script failed")
		},
	}
	h := newTestHandler(t, dl, &mockFileStore{})
	fn, err := h.downloadByLink(context.Background(), b, 100, 1, "https://example.com/video", 0)
	if err == nil {
		t.Fatal("expected error")
	}
	if fn != "" {
		t.Errorf("got %q, want empty", fn)
	}
	if errorEdit != "Что-то пошло не так" {
		t.Errorf("got edit %q", errorEdit)
	}
}

func TestHandler_Stats_NilMessage(t *testing.T) {
	b := &mockBot{
		sendMessageFn: func(ctx context.Context, params *bot.SendMessageParams) (*models.Message, error) {
			t.Error("unexpected call")
			return nil, nil
		},
	}
	h := newTestHandler(t, &mockDownloader{}, &mockFileStore{})
	h.Stats(context.Background(), b, &models.Update{})
}

func TestHandler_Stats_NilFrom(t *testing.T) {
	b := &mockBot{
		sendMessageFn: func(ctx context.Context, params *bot.SendMessageParams) (*models.Message, error) {
			t.Error("unexpected call")
			return nil, nil
		},
	}
	h := newTestHandler(t, &mockDownloader{}, &mockFileStore{})
	h.Stats(context.Background(), b, &models.Update{
		Message: &models.Message{},
	})
}

func TestHandler_Stats_AccessDenied(t *testing.T) {
	var sentText string
	b := &mockBot{
		sendMessageFn: func(ctx context.Context, params *bot.SendMessageParams) (*models.Message, error) {
			sentText = params.Text
			return &models.Message{}, nil
		},
	}
	h := newTestHandler(t, &mockDownloader{}, &mockFileStore{})
	h.Stats(context.Background(), b, &models.Update{
		Message: &models.Message{
			From: &models.User{ID: 999},
			Chat: models.Chat{ID: 1},
		},
	})
	if sentText != "Access denied." {
		t.Errorf("got %q, want 'Access denied.'", sentText)
	}
}

func TestHandler_Stats_Success(t *testing.T) {
	var sentText string
	b := &mockBot{
		sendMessageFn: func(ctx context.Context, params *bot.SendMessageParams) (*models.Message, error) {
			sentText = params.Text
			return &models.Message{}, nil
		},
	}
	h := newTestHandler(t, &mockDownloader{}, &mockFileStore{})
	h.adminIDs = []int64{42}
	h.Stats(context.Background(), b, &models.Update{
		Message: &models.Message{
			From: &models.User{ID: 42},
			Chat: models.Chat{ID: 1},
		},
	})
	if !strings.Contains(sentText, "Статистика бота") {
		t.Errorf("expected report, got %q", sentText)
	}
}

func TestExtractDomain_Valid(t *testing.T) {
	got := extractDomain("https://www.youtube.com/watch?v=test")
	if got != "www.youtube.com" {
		t.Errorf("got %q, want %q", got, "www.youtube.com")
	}
}

func TestExtractDomain_Invalid(t *testing.T) {
	got := extractDomain("://invalid")
	if got != "" {
		t.Errorf("expected empty, got %q", got)
	}
}

func TestHandler_sendMedia_Success_WithFileSize(t *testing.T) {
	var edits []string
	b := &mockBot{
		editMessageTextFn: func(ctx context.Context, params *bot.EditMessageTextParams) (*models.Message, error) {
			edits = append(edits, params.Text)
			return &models.Message{}, nil
		},
		sendVideoFn: func(ctx context.Context, params *bot.SendVideoParams) (*models.Message, error) {
			return &models.Message{}, nil
		},
	}
	fs := &mockFileStore{
		openFn: func(name string) (io.ReadCloser, error) {
			if name != "video.mp4" {
				t.Errorf("got name %q, want %q", name, "video.mp4")
			}
			return &statReadCloser{ReadCloser: io.NopCloser(strings.NewReader("data")), size: 42}, nil
		},
		removeFn: func(name string) error { return nil },
	}
	h := newTestHandler(t, &mockDownloader{}, fs)
	h.sendMedia(context.Background(), b, 100, 1, "video.mp4", "")

	if len(edits) < 2 || edits[len(edits)-1] != "🎉" {
		t.Errorf("expected 🎉 as last edit, got %v", edits)
	}
}

func TestHandler_downloadByLink_Progress(t *testing.T) {
	var progressEdits []string
	b := &mockBot{
		editMessageTextFn: func(ctx context.Context, params *bot.EditMessageTextParams) (*models.Message, error) {
			progressEdits = append(progressEdits, params.Text)
			return &models.Message{}, nil
		},
	}
	dl := &mockDownloader{
		downloadFn: func(ctx context.Context, link string, progress func(string)) (string, error) {
			progress("Загружаю...")
			progress("Конвертирую...")
			return "done.mp4", nil
		},
	}
	h := newTestHandler(t, dl, &mockFileStore{})
	fn, err := h.downloadByLink(context.Background(), b, 100, 1, "https://example.com/video", 0)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if fn != "done.mp4" {
		t.Errorf("got %q, want %q", fn, "done.mp4")
	}
	if len(progressEdits) != 2 || progressEdits[0] != "Загружаю..." || progressEdits[1] != "Конвертирую..." {
		t.Errorf("got progress edits %v", progressEdits)
	}
}

func TestHandler_Link_SizeLimit(t *testing.T) {
	var edits []string
	b := &mockBot{
		sendMessageFn: func(ctx context.Context, params *bot.SendMessageParams) (*models.Message, error) {
			return &models.Message{ID: 1, Chat: models.Chat{ID: 100}}, nil
		},
		editMessageTextFn: func(ctx context.Context, params *bot.EditMessageTextParams) (*models.Message, error) {
			edits = append(edits, params.Text)
			return &models.Message{}, nil
		},
	}
	reason := "Видео не влезет в лимит 50MB: оценка ~284.1MB."
	dl := &mockDownloader{
		downloadFn: func(ctx context.Context, link string, progress func(string)) (string, error) {
			return "", &downloader.ScriptError{Code: "size_limit", Reason: reason}
		},
	}
	st := stats.New(filepath.Join(t.TempDir(), "stats.json"))
	h := NewHandler(dl, &mockFileStore{}, st, nil, nil)
	h.Link(context.Background(), b, &models.Update{
		Message: &models.Message{Text: "https://de.pornhub.org/view_video.php?viewkey=6a9db14a3c652"},
	})

	if len(edits) == 0 || edits[len(edits)-1] != reason {
		t.Errorf("expected reason edit %q, got %v", reason, edits)
	}
	if st.ErrorStats["size_limit"] != 1 {
		t.Errorf("got size_limit stat %d, want 1", st.ErrorStats["size_limit"])
	}
}

func TestHandler_Link_TracksUsername(t *testing.T) {
	b := &mockBot{
		sendMessageFn: func(ctx context.Context, params *bot.SendMessageParams) (*models.Message, error) {
			return &models.Message{ID: 1, Chat: models.Chat{ID: 100}}, nil
		},
		editMessageTextFn: func(ctx context.Context, params *bot.EditMessageTextParams) (*models.Message, error) {
			return &models.Message{}, nil
		},
		sendVideoFn: func(ctx context.Context, params *bot.SendVideoParams) (*models.Message, error) {
			return &models.Message{}, nil
		},
	}
	st := stats.New(filepath.Join(t.TempDir(), "stats.json"))
	h := NewHandler(&mockDownloader{}, &mockFileStore{}, st, nil, nil)
	h.Link(context.Background(), b, &models.Update{
		Message: &models.Message{
			Chat: models.Chat{ID: 100},
			From: &models.User{ID: 42, Username: "vasya"},
			Text: "https://youtube.com/watch?v=test",
		},
	})

	cs := st.PerChat[100]
	if cs == nil || cs.Username != "vasya" {
		t.Fatalf("expected username tracked, got %v", cs)
	}
	if got := st.UserDomains["@vasya"]; len(got) != 1 || got[0] != "youtube.com" {
		t.Errorf("expected [youtube.com] for @vasya, got %v", got)
	}
}

func TestHandler_Link_InstagramPicker(t *testing.T) {
	var markup *models.InlineKeyboardMarkup
	b := &mockBot{
		sendMessageFn: func(ctx context.Context, params *bot.SendMessageParams) (*models.Message, error) {
			return &models.Message{ID: 1, Chat: models.Chat{ID: 100}}, nil
		},
		editMessageTextFn: func(ctx context.Context, params *bot.EditMessageTextParams) (*models.Message, error) {
			if m, ok := params.ReplyMarkup.(*models.InlineKeyboardMarkup); ok {
				markup = m
			}
			return &models.Message{}, nil
		},
	}
	dl := &mockDownloader{
		listFn: func(ctx context.Context, link string) ([]downloader.Media, error) {
			return []downloader.Media{
				{Index: 1, Kind: "photo"},
				{Index: 2, Kind: "video"},
				{Index: 3, Kind: "photo"},
			}, nil
		},
		downloadFn: func(ctx context.Context, link string, progress func(string)) (string, error) {
			t.Error("unexpected Download call for carousel")
			return "", nil
		},
	}
	h := newTestHandler(t, dl, &mockFileStore{})
	h.Link(context.Background(), b, &models.Update{
		Message: &models.Message{Text: "https://www.instagram.com/p/DdJM-xIE2Lx/"},
	})

	if markup == nil {
		t.Fatal("expected inline keyboard")
	}
	if len(markup.InlineKeyboard) != 2 || len(markup.InlineKeyboard[0]) != 3 {
		t.Fatalf("expected 3 number buttons and an All row, got %v", markup.InlineKeyboard)
	}
	wantText := []string{"1", "2", "3"}
	wantData := []string{"ig:DdJM-xIE2Lx:1", "ig:DdJM-xIE2Lx:2", "ig:DdJM-xIE2Lx:3"}
	for i, btn := range markup.InlineKeyboard[0] {
		if btn.Text != wantText[i] || btn.CallbackData != wantData[i] {
			t.Errorf("button %d: got %q/%q, want %q/%q", i, btn.Text, btn.CallbackData, wantText[i], wantData[i])
		}
	}
	all := markup.InlineKeyboard[1]
	if len(all) != 1 || all[0].Text != "All" || all[0].CallbackData != "ig:DdJM-xIE2Lx:all" {
		t.Errorf("expected All button, got %v", all)
	}
}

func TestHandler_Link_InstagramSinglePhoto(t *testing.T) {
	var photoName string
	b := &mockBot{
		sendMessageFn: func(ctx context.Context, params *bot.SendMessageParams) (*models.Message, error) {
			return &models.Message{ID: 1, Chat: models.Chat{ID: 100}}, nil
		},
		editMessageTextFn: func(ctx context.Context, params *bot.EditMessageTextParams) (*models.Message, error) {
			return &models.Message{}, nil
		},
		sendPhotoFn: func(ctx context.Context, params *bot.SendPhotoParams) (*models.Message, error) {
			if upload, ok := params.Photo.(*models.InputFileUpload); ok {
				photoName = upload.Filename
			}
			return &models.Message{}, nil
		},
	}
	dl := &mockDownloader{
		listFn: func(ctx context.Context, link string) ([]downloader.Media, error) {
			return []downloader.Media{{Index: 1, Kind: "photo"}}, nil
		},
		downloadItemFn: func(ctx context.Context, link string, index int, progress func(string)) (string, error) {
			if index != 1 {
				t.Errorf("got item %d, want 1", index)
			}
			return "DdJM874TnLA.jpg", nil
		},
	}
	fs := &mockFileStore{
		openFn: func(name string) (io.ReadCloser, error) {
			if name != "DdJM874TnLA.jpg" {
				t.Errorf("got name %q, want %q", name, "DdJM874TnLA.jpg")
			}
			return io.NopCloser(strings.NewReader("data")), nil
		},
	}
	h := newTestHandler(t, dl, fs)
	h.Link(context.Background(), b, &models.Update{
		Message: &models.Message{Text: "https://www.instagram.com/p/DdJM-xIE2Lx/"},
	})

	if photoName != "DdJM874TnLA.jpg" {
		t.Errorf("got photo %q, want %q", photoName, "DdJM874TnLA.jpg")
	}
}

func TestHandler_PickMedia(t *testing.T) {
	var (
		answered  bool
		gotLink   string
		gotIndex  int
		sentVideo bool
	)
	b := &mockBot{
		answerCallbackFn: func(ctx context.Context, params *bot.AnswerCallbackQueryParams) (bool, error) {
			answered = true
			return true, nil
		},
		editMessageTextFn: func(ctx context.Context, params *bot.EditMessageTextParams) (*models.Message, error) {
			return &models.Message{}, nil
		},
		sendVideoFn: func(ctx context.Context, params *bot.SendVideoParams) (*models.Message, error) {
			sentVideo = true
			return &models.Message{}, nil
		},
	}
	dl := &mockDownloader{
		downloadItemFn: func(ctx context.Context, link string, index int, progress func(string)) (string, error) {
			gotLink = link
			gotIndex = index
			return "video.mp4", nil
		},
	}
	h := newTestHandler(t, dl, &mockFileStore{})
	h.PickMedia(context.Background(), b, &models.Update{
		CallbackQuery: &models.CallbackQuery{
			ID:   "cb1",
			From: models.User{ID: 42, Username: "vasya"},
			Data: "ig:DdJM-xIE2Lx:2",
			Message: models.MaybeInaccessibleMessage{
				Type:    models.MaybeInaccessibleMessageTypeMessage,
				Message: &models.Message{ID: 55, Chat: models.Chat{ID: 100}},
			},
		},
	})

	if !answered {
		t.Error("expected callback to be answered")
	}
	if gotIndex != 2 {
		t.Errorf("got index %d, want 2", gotIndex)
	}
	if gotLink != "https://www.instagram.com/p/DdJM-xIE2Lx/" {
		t.Errorf("got link %q", gotLink)
	}
	if !sentVideo {
		t.Error("expected video to be sent")
	}
}

func TestHandler_PickMedia_All(t *testing.T) {
	var (
		indices []int
		edits   []string
		sent    int
	)
	b := &mockBot{
		answerCallbackFn: func(ctx context.Context, params *bot.AnswerCallbackQueryParams) (bool, error) {
			return true, nil
		},
		editMessageTextFn: func(ctx context.Context, params *bot.EditMessageTextParams) (*models.Message, error) {
			edits = append(edits, params.Text)
			return &models.Message{}, nil
		},
		sendVideoFn: func(ctx context.Context, params *bot.SendVideoParams) (*models.Message, error) {
			sent++
			return &models.Message{}, nil
		},
	}
	dl := &mockDownloader{
		listFn: func(ctx context.Context, link string) ([]downloader.Media, error) {
			return []downloader.Media{
				{Index: 1, Kind: "photo"},
				{Index: 2, Kind: "video"},
			}, nil
		},
		downloadItemFn: func(ctx context.Context, link string, index int, progress func(string)) (string, error) {
			indices = append(indices, index)
			return "video.mp4", nil
		},
	}
	h := newTestHandler(t, dl, &mockFileStore{})
	h.PickMedia(context.Background(), b, &models.Update{
		CallbackQuery: &models.CallbackQuery{
			ID:   "cb1",
			From: models.User{ID: 42, Username: "vasya"},
			Data: "ig:DdJM-xIE2Lx:all",
			Message: models.MaybeInaccessibleMessage{
				Type:    models.MaybeInaccessibleMessageTypeMessage,
				Message: &models.Message{ID: 55, Chat: models.Chat{ID: 100}},
			},
		},
	})

	if len(indices) != 2 || indices[0] != 1 || indices[1] != 2 {
		t.Errorf("got indices %v, want [1 2]", indices)
	}
	if sent != 2 {
		t.Errorf("got %d sent media, want 2", sent)
	}
	if len(edits) == 0 || edits[len(edits)-1] != "Готово: 2 из 2" {
		t.Errorf("expected final summary, got %v", edits)
	}
}

func TestParsePickData(t *testing.T) {
	tests := []struct {
		name     string
		data     string
		wantCode string
		wantIdx  int
		wantAll  bool
		wantOK   bool
	}{
		{"number", "ig:abc:3", "abc", 3, false, true},
		{"all", "ig:abc:all", "abc", 0, true, true},
		{"zero", "ig:abc:0", "", 0, false, false},
		{"bad prefix", "xx:abc:1", "", 0, false, false},
		{"too many parts", "ig:abc:1:2", "", 0, false, false},
		{"not a number", "ig:abc:one", "", 0, false, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			code, idx, all, ok := parsePickData(tt.data)
			if code != tt.wantCode || idx != tt.wantIdx || all != tt.wantAll || ok != tt.wantOK {
				t.Errorf("parsePickData(%q) = %q,%d,%v,%v; want %q,%d,%v,%v",
					tt.data, code, idx, all, ok, tt.wantCode, tt.wantIdx, tt.wantAll, tt.wantOK)
			}
		})
	}
}

func TestHandler_ResetStats_NilMessage(t *testing.T) {
	b := &mockBot{
		sendMessageFn: func(ctx context.Context, params *bot.SendMessageParams) (*models.Message, error) {
			t.Error("unexpected call")
			return nil, nil
		},
	}
	h := newTestHandler(t, &mockDownloader{}, &mockFileStore{})
	h.ResetStats(context.Background(), b, &models.Update{})
}

func TestHandler_ResetStats_AccessDenied(t *testing.T) {
	var sentText string
	b := &mockBot{
		sendMessageFn: func(ctx context.Context, params *bot.SendMessageParams) (*models.Message, error) {
			sentText = params.Text
			return &models.Message{}, nil
		},
	}
	st := stats.New(filepath.Join(t.TempDir(), "stats.json"))
	st.IncrementSuccess(1, "youtube.com")
	h := NewHandler(&mockDownloader{}, &mockFileStore{}, st, nil, []int64{42})
	h.ResetStats(context.Background(), b, &models.Update{
		Message: &models.Message{
			From: &models.User{ID: 999},
			Chat: models.Chat{ID: 1},
		},
	})

	if sentText != "Access denied." {
		t.Errorf("got %q, want 'Access denied.'", sentText)
	}
	if st.TotalProcessed != 1 {
		t.Errorf("stats should not be reset, got %d", st.TotalProcessed)
	}
}

func TestHandler_ResetStats_Success(t *testing.T) {
	var sentText string
	b := &mockBot{
		sendMessageFn: func(ctx context.Context, params *bot.SendMessageParams) (*models.Message, error) {
			sentText = params.Text
			return &models.Message{}, nil
		},
	}
	st := stats.New(filepath.Join(t.TempDir(), "stats.json"))
	st.IncrementSuccess(1, "youtube.com")
	h := NewHandler(&mockDownloader{}, &mockFileStore{}, st, nil, []int64{42})
	h.ResetStats(context.Background(), b, &models.Update{
		Message: &models.Message{
			From: &models.User{ID: 42},
			Chat: models.Chat{ID: 1},
		},
	})

	if sentText != "Статистика обнулена." {
		t.Errorf("got %q, want %q", sentText, "Статистика обнулена.")
	}
	if st.TotalProcessed != 0 {
		t.Errorf("stats not reset, got %d", st.TotalProcessed)
	}
}

func TestBanMiddleware(t *testing.T) {
	bl, err := bans.New(filepath.Join(t.TempDir(), "bans.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err := bl.BanUser(10); err != nil {
		t.Fatal(err)
	}
	if err := bl.BanChat(-100); err != nil {
		t.Fatal(err)
	}

	h := NewHandler(&mockDownloader{}, &mockFileStore{}, stats.New(filepath.Join(t.TempDir(), "stats.json")), bl, []int64{99})
	called := 0
	next := h.BanMiddleware(func(ctx context.Context, b *bot.Bot, update *models.Update) {
		called++
	})

	next(context.Background(), nil, &models.Update{Message: &models.Message{
		From: &models.User{ID: 10}, Chat: models.Chat{ID: 1},
	}})
	next(context.Background(), nil, &models.Update{Message: &models.Message{
		From: &models.User{ID: 11}, Chat: models.Chat{ID: -100},
	}})
	next(context.Background(), nil, &models.Update{Message: &models.Message{
		From: &models.User{ID: 99}, Chat: models.Chat{ID: -100},
	}})
	next(context.Background(), nil, &models.Update{Message: &models.Message{
		From: &models.User{ID: 11}, Chat: models.Chat{ID: 1},
	}})

	if called != 2 {
		t.Errorf("downstream calls = %d, want 2", called)
	}
}

func TestHandler_BanUserAndList(t *testing.T) {
	bl, err := bans.New(filepath.Join(t.TempDir(), "bans.json"))
	if err != nil {
		t.Fatal(err)
	}
	var sent []string
	b := &mockBot{sendMessageFn: func(ctx context.Context, params *bot.SendMessageParams) (*models.Message, error) {
		sent = append(sent, params.Text)
		return &models.Message{}, nil
	}}
	h := NewHandler(&mockDownloader{}, &mockFileStore{}, stats.New(filepath.Join(t.TempDir(), "stats.json")), bl, []int64{42})

	h.BanUser(context.Background(), b, &models.Update{Message: &models.Message{
		From: &models.User{ID: 42}, Chat: models.Chat{ID: 42}, Text: "/banuser 10",
	}})
	h.BanList(context.Background(), b, &models.Update{Message: &models.Message{
		From: &models.User{ID: 42}, Chat: models.Chat{ID: 42}, Text: "/banlist",
	}})

	if !bl.IsUserBanned(10) {
		t.Fatal("expected user to be banned")
	}
	if len(sent) != 2 || sent[0] != "Пользователь заблокирован: 10." || !strings.Contains(sent[1], "10") {
		t.Errorf("messages = %v", sent)
	}
}
