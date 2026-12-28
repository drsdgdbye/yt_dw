package telegram

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/go-telegram/bot/models"
	"yt_dw/internal/downloader"
	"yt_dw/internal/stats"
)

type pickerKey struct {
	chat    int64
	message int
}
type picker struct {
	mode  downloader.Mode
	user  int64
	code  string
	count int
	used  bool
}
type selections struct {
	sync.Mutex
	entries map[pickerKey]*picker
}

func newSelections() *selections { return &selections{entries: make(map[pickerKey]*picker)} }

// Оставляем отметку об использованной кнопке, чтобы одновременный ответ не запустил повторную отправку.
func (s *selections) put(k pickerKey, p *picker) {
	s.entries[k] = p
	time.AfterFunc(10*time.Minute, func() {
		s.Lock()
		defer s.Unlock()
		if s.entries[k] == p {
			delete(s.entries, k)
		}
	})
}
func (s *selections) remember(e stats.Event, id int, code string, count int, mode downloader.Mode) {
	s.Lock()
	defer s.Unlock()
	s.put(pickerKey{e.ChatID, id}, &picker{user: e.UserID, code: code, count: count, mode: mode})
}
func (s *selections) button(e stats.Event, id int, code string) (downloader.Mode, bool) {
	s.Lock()
	defer s.Unlock()
	k := pickerKey{e.ChatID, id}
	p := s.entries[k]
	if p == nil { // Старые кнопки, в том числе после перезапуска.
		s.put(k, &picker{used: true})
		return "", true
	}
	if p.used || p.code != code || p.user != 0 && e.UserID != p.user {
		return "", false
	}
	p.used = true
	return p.mode, true
}
func allIndices(n int) []int {
	ids := make([]int, n)
	for i := range ids {
		ids[i] = i + 1
	}
	return ids
}
func parseSelection(text string, count int) []int {
	if strings.EqualFold(strings.TrimSpace(text), "all") {
		return allIndices(count)
	}
	var ids []int
	seen := make(map[int]bool)
	for _, part := range strings.Fields(text) {
		n, err := strconv.Atoi(part)
		if err != nil || n < 1 || n > count || part[0] == '+' {
			return nil
		}
		if !seen[n] {
			ids = append(ids, n)
			seen[n] = true
		}
	}
	return ids
}
func (s *selections) text(m *models.Message) (int, picker, []int) {
	s.Lock()
	defer s.Unlock()
	var id int
	var current *picker
	for k, p := range s.entries {
		if k.chat == m.Chat.ID && p.user == m.From.ID && k.message > id {
			id, current = k.message, p
		}
	}
	if current == nil || current.used || m.ReplyToMessage != nil && m.ReplyToMessage.ID != id || m.ID != 0 && m.ID <= id {
		return 0, picker{}, nil
	}
	ids := parseSelection(m.Text, current.count)
	current.used = len(ids) > 0
	return id, *current, ids
}
func (h *Handler) pickText(ctx context.Context, b BotClient, m *models.Message) bool {
	if m.From == nil || m.Text == "" || strings.HasPrefix(m.Text, "/") {
		return false
	}
	if m.Chat.ID < 0 && m.ReplyToMessage == nil {
		return true
	}
	id, p, ids := h.choices.text(m)
	if id == 0 {
		return m.Chat.ID < 0
	}
	if len(ids) == 0 {
		SendMessage(ctx, b, m.Chat.ID, fmt.Sprintf("Enter numbers from 1 to %d separated by spaces (e.g. 1 2), or type All.", p.count))
		return true
	}
	e := newEvent(m.Chat, m.From, "https://www.instagram.com/p/"+p.code+"/")
	h.sendSelection(downloader.WithMode(ctx, p.mode), b, id, e, ids)
	return true
}
