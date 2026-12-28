package telegram

import (
	"context"
	"errors"
	"fmt"
	"github.com/go-telegram/bot"
	"github.com/go-telegram/bot/models"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"
	"yt_dw/internal/downloader"
	"yt_dw/internal/filestore"
)

func TestAlbumSelection(t *testing.T) {
	for _, tc := range []struct {
		text       string
		count      int
		sizes, ids []int
	}{
		{"3  1 3 2", 4, []int{3}, []int{3, 1, 2}}, {"All", 5, []int{5}, allIndices(5)}, {"ALL", 11, []int{9, 2}, allIndices(11)}, {"all", 20, []int{10, 10}, allIndices(20)},
	} {
		t.Run(tc.text, func(t *testing.T) {
			dir := t.TempDir()
			path := filepath.Join(dir, "item")
			var sizes, ids []int
			dl := &mockDownloader{listFn: func(context.Context, string) ([]downloader.Media, error) {
				return make([]downloader.Media, tc.count), nil
			}, downloadItemFn: func(_ context.Context, _ string, id int, _ func(string)) (string, error) {
				ext := ".jpg"
				if id == 2 {
					ext = ".mp4"
				}
				if err := os.Mkdir(path, 0700); err != nil {
					t.Fatal(err)
				}
				return "item/file" + ext, os.WriteFile(path+"/file"+ext, []byte{byte(id)}, 0600)
			}, cleanup: func() {
				if err := os.RemoveAll(path); err != nil {
					t.Fatal(err)
				}
			}}
			b := &mockBot{groupFn: func(p *bot.SendMediaGroupParams) error {
				sizes = append(sizes, len(p.Media))
				for _, m := range p.Media {
					data, err := io.ReadAll(m.Attachment())
					if err != nil || len(data) != 1 {
						t.Fatal(err, data)
					}
					id := int(data[0])
					ids = append(ids, id)
					_, video := m.(*models.InputMediaVideo)
					if video != (id == 2) || !strings.HasPrefix(m.GetMedia(), fmt.Sprintf("attach://media%d.", id)) {
						t.Fatal(m)
					}
				}
				return nil
			}}
			h := newTestHandler(t, dl, filestore.New(dir))
			m := &models.Message{Chat: models.Chat{ID: 5}, From: &models.User{ID: 5}, Text: "https://instagram.com/p/abc/"}
			u := &models.Update{Message: m}
			h.Link(t.Context(), b, u)
			m.Text = "0 1"
			h.Default(t.Context(), b, u)
			m.Text = tc.text
			h.Default(t.Context(), b, u)
			h.Default(t.Context(), b, u)
			if !slices.Equal(sizes, tc.sizes) || !slices.Equal(ids, tc.ids) || h.stats.Success != len(ids) || h.stats.Failed != 0 {
				t.Fatal(sizes, ids, h.stats.Success, h.stats.Failed)
			}
		})
	}
}

func TestAlbumPartial(t *testing.T) {
	dl := &mockDownloader{downloadItemFn: func(_ context.Context, _ string, id int, _ func(string)) (string, error) {
		if id == 2 {
			return "", errors.New("failed")
		}
		return "result.jpg", nil
	}}
	h := newTestHandler(t, dl, &mockFileStore{})
	photos := 0
	b := &mockBot{sendPhotoFn: func(context.Context, *bot.SendPhotoParams) (*models.Message, error) { photos++; return nil, nil }, groupFn: func(p *bot.SendMediaGroupParams) error { return errors.New("failed") }}
	e := newEvent(models.Chat{ID: 5}, nil, "https://instagram.com/p/abc/")
	h.sendSelection(t.Context(), b, 1, e, []int{1, 2})
	h.sendSelection(t.Context(), b, 2, e, []int{1, 2, 3})
	if photos != 1 || h.stats.Success != 1 || h.stats.Failed != 4 || h.stats.ErrorStats["send_album_error"] != 2 {
		t.Fatal(photos, h.stats.ErrorStats)
	}
}

func TestPickerExpires(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := newSelections()
		m := &models.Message{Chat: models.Chat{ID: 1}, From: &models.User{ID: 1}, Text: "all"}
		s.remember(newEvent(m.Chat, m.From, ""), 7, "abc", 2, downloader.Anonymous)
		time.Sleep(10*time.Minute + time.Second)
		synctest.Wait()
		if id, _, _ := s.text(m); id != 0 {
			t.Fatal("выбор не истёк")
		}
	})
}

func TestPickerOwnership(t *testing.T) {
	s := newSelections()
	m := &models.Message{Chat: models.Chat{ID: -2}, From: &models.User{ID: 3}, Text: "2 1", ReplyToMessage: &models.Message{ID: 7}}
	e := newEvent(m.Chat, m.From, "")
	s.remember(e, 7, "old", 3, downloader.Anonymous)
	s.remember(e, 8, "new", 2, downloader.Anonymous)
	if id, _, _ := s.text(m); id != 0 {
		t.Fatal("устаревший ответ")
	}
	m.ReplyToMessage.ID = 8
	other := e
	other.UserID = 4
	s.remember(other, 9, "other", 4, downloader.Authenticated)
	if _, ok := s.button(other, 8, "new"); ok {
		t.Fatal("чужая кнопка")
	}
	won := make(chan bool, 2)
	go func() { _, _, ids := s.text(m); won <- len(ids) > 0 }()
	go func() { _, ok := s.button(e, 8, "new"); won <- ok }()
	if <-won == <-won {
		t.Fatal("ожидался один победитель")
	}
	if mode, ok := s.button(other, 9, "other"); !ok || mode != downloader.Authenticated {
		t.Fatal("независимый выбор потерян")
	}
}

func TestPickerTextKeepsMode(t *testing.T) {
	s := newSelections()
	m := &models.Message{Chat: models.Chat{ID: 5}, From: &models.User{ID: 5}, Text: "1 2"}
	s.remember(newEvent(m.Chat, m.From, ""), 7, "abc", 2, downloader.Authenticated)
	id, p, ids := s.text(m)
	if id != 7 || p.mode != downloader.Authenticated || len(ids) != 2 {
		t.Fatal(id, p.mode, ids)
	}
}
func TestAlbumStopsAtRateLimit(t *testing.T) {
	calls := 0
	h := newTestHandler(t, &mockDownloader{downloadItemFn: func(context.Context, string, int, func(string)) (string, error) {
		calls++
		if calls == 1 {
			return "one.jpg", nil
		}
		return "", &downloader.ScriptError{Code: "rate_limit", Reason: "пауза"}
	}}, &mockFileStore{})
	h.sendSelection(t.Context(), &mockBot{}, 1, newEvent(models.Chat{ID: 1}, nil, "https://instagram.com/p/a/"), allIndices(15))
	if calls != 2 || h.stats.Success != 1 || h.stats.Failed != 1 {
		t.Fatal(calls, h.stats.Success, h.stats.Failed)
	}
}
