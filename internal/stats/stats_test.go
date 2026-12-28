package stats

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

func TestProcessingBreakdown(t *testing.T) {
	s := New(filepath.Join(t.TempDir(), "stats.json"))
	e := Event{Incident: Incident{Domain: "instagram.com"}, Processing: "video_transcode", Reason: "Video codec: vp9 → H.264"}
	s.Record(e)
	e.Code = "send_error"
	s.Record(e)
	if err := s.Save(); err != nil {
		t.Fatal(err)
	}
	if err := s.Load(); err != nil {
		t.Fatal(err)
	}
	_, b := s.Report()
	if !strings.Contains(b.String(), "| instagram.com | 0 | 0 | 0 | 1 | 0 |") || !strings.Contains(b.String(), "| Video codec: vp9 → H.264 | 1 |") {
		t.Fatal(b)
	}
}
func TestReportAndPersistence(t *testing.T) {
	path := filepath.Join(t.TempDir(), "statistics.json")
	s := New(path)
	if err := s.Load(); err != nil {
		t.Fatal(err)
	}
	if c, _ := s.Report(); strings.Contains(c, "NaN") {
		t.Fatal(c)
	}
	s.Start()
	for id := 1; id <= 250; id++ {
		e := Event{Incident: Incident{UserID: int64(id), ChatID: -1, Domain: fmt.Sprintf("site%d.com", id)}, Username: fmt.Sprint("user", id), Title: "a|b\nc", Processing: "original"}
		s.Record(e)
		e.Code = "private_media"
		e.Stage = "metadata"
		e.URL = "https://instagram.com/p/ABC/?token=secret"
		s.Record(e)
	}
	if err := s.Save(); err != nil {
		t.Fatal(err)
	}
	s = New(path)
	if err := s.Load(); err != nil {
		t.Fatal(err)
	}
	if len(s.Recent) != 200 || s.Recent[0].UserID != 51 || s.Chats[-1].Success != 250 || s.Users[1].Domains["site1.com"].Success != 1 || s.Failed != 250 || s.Starts != 1 {
		t.Fatal("ошибка счётчиков")
	}
	c, b := s.Report()
	if !strings.Contains(c, "500") || strings.Contains(b.String(), "secret") {
		t.Fatal(c)
	}
	if strings.Contains(b.String(), "https://") {
		t.Fatal("URL in report")
	}
	for _, want := range []string{"user250", "site250.com", `a\|b c`, "This post is private", "| ABC |"} {
		if !strings.Contains(b.String(), want) {
			t.Error(want)
		}
	}
	if err := s.Reset(); err != nil {
		t.Fatal(err)
	}
	if err := s.Load(); err != nil || s.Success != 0 || len(s.Recent) != 0 {
		t.Fatal(err)
	}
}
func TestConcurrentReportAndSave(t *testing.T) {
	s := New(filepath.Join(t.TempDir(), "s.json"))
	var wg sync.WaitGroup
	for i := range 5 {
		wg.Go(func() {
			for range 10 {
				s.Record(Event{Incident: Incident{UserID: int64(i + 1), Domain: "example.com"}, Processing: "photo"})
				s.Report()
				if err := s.Save(); err != nil {
					t.Error(err)
				}
			}
		})
	}
	wg.Wait()
	if err := s.Load(); err != nil || s.Success != 50 {
		t.Fatal(err, s.Success)
	}
}
func TestLoadAndResetErrors(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "s")
	if err := os.WriteFile(p, []byte("{bad"), 0600); err != nil {
		t.Fatal(err)
	}
	s := New(p)
	if s.Load() == nil {
		t.Fatal("прочитан повреждённый файл")
	}
	s.path = dir
	s.Start()
	if s.Reset() == nil || s.Starts != 1 {
		t.Fatal("потеря данных при сбросе")
	}
}
