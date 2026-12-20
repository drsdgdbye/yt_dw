package stats

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"
)

type Counts struct {
	Success int `json:"success"`
	Failed  int `json:"failed"`
}

func (c Counts) add(failed bool) Counts {
	if failed {
		c.Failed++
	} else {
		c.Success++
	}
	return c
}

type User struct {
	Counts
	Username string            `json:"username"`
	Domains  map[string]Counts `json:"domains"`
}
type Chat struct {
	Counts
	Title string `json:"title"`
	Type  string `json:"type"`
}
type Domain struct {
	Processing map[string]int `json:"processing,omitempty"`
	Counts
	Errors map[string]int `json:"errors"`
}
type Incident struct {
	Time   time.Time `json:"time"`
	UserID int64     `json:"user_id"`
	ChatID int64     `json:"chat_id"`
	Domain string    `json:"domain"`
	Code   string    `json:"code"`
	Stage  string    `json:"stage"`
	URL    string    `json:"url,omitempty"`
}
type Event struct {
	Incident
	Username, Title, ChatType, Processing, Reason string
}
type snapshot struct {
	Reasons map[string]int `json:"video_reasons,omitempty"`
	Started time.Time      `json:"started_at"`
	Starts  int            `json:"start_commands"`
	Counts
	Users      map[int64]User    `json:"users"`
	Chats      map[int64]Chat    `json:"chats"`
	Domains    map[string]Domain `json:"domains"`
	Processing map[string]int    `json:"processing"`
	ErrorStats map[string]int    `json:"errors"`
	Stages     map[string]int    `json:"stages"`
	Recent     []Incident        `json:"recent_errors"`
}
type Stats struct {
	mu   sync.Mutex
	path string
	snapshot
}

func empty() snapshot {
	return snapshot{Started: time.Now().UTC(), Users: map[int64]User{}, Chats: map[int64]Chat{}, Domains: map[string]Domain{}, Processing: map[string]int{}, ErrorStats: map[string]int{}, Stages: map[string]int{}}
}
func New(path string) *Stats { return &Stats{path: path, snapshot: empty()} }
func (s *Stats) Load() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	b, err := os.ReadFile(s.path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	var v snapshot
	if err = json.Unmarshal(b, &v); err != nil {
		return err
	}
	if v.Started.IsZero() || v.Users == nil || v.Chats == nil || v.Domains == nil || v.Processing == nil || v.Stages == nil || v.ErrorStats == nil || len(v.Recent) > 200 {
		return errors.New("неверный формат статистики")
	}
	s.snapshot = v
	return nil
}
func (s *Stats) Start() { s.mu.Lock(); s.Starts++; s.mu.Unlock() }

var mediaID = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,64}$`)

func safeURL(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.User != nil {
		return ""
	}
	host := strings.TrimPrefix(strings.ToLower(u.Hostname()), "www.")
	parts := strings.Split(strings.Trim(u.Path, "/"), "/")
	switch host {
	case "instagram.com":
		if len(parts) == 2 && (parts[0] == "p" || parts[0] == "reel" || parts[0] == "tv") && mediaID.MatchString(parts[1]) {
			return "https://instagram.com/" + parts[0] + "/" + parts[1] + "/"
		}
	case "youtube.com", "youtu.be", "m.youtube.com":
		id := u.Query().Get("v")
		if host == "youtu.be" {
			id = parts[0]
		} else if len(parts) == 2 && parts[0] == "shorts" {
			id = parts[1]
		}
		if len(id) == 11 && mediaID.MatchString(id) {
			return "https://youtube.com/watch?v=" + id
		}
	}
	return ""
}

func (s *Stats) Record(e Event) {
	s.mu.Lock()
	defer s.mu.Unlock()
	bad := e.Code != ""
	s.Counts = s.Counts.add(bad)
	c := s.Chats[e.ChatID]
	c.Title, c.Type = e.Title, e.ChatType
	c.Counts = c.Counts.add(bad)
	s.Chats[e.ChatID] = c
	if e.UserID != 0 {
		u := s.Users[e.UserID]
		u.Username = e.Username
		u.Counts = u.Counts.add(bad)
		if u.Domains == nil {
			u.Domains = map[string]Counts{}
		}
		if e.Domain != "" {
			u.Domains[e.Domain] = u.Domains[e.Domain].add(bad)
		}
		s.Users[e.UserID] = u
	}
	if e.Domain != "" {
		d := s.Domains[e.Domain]
		d.Counts = d.Counts.add(bad)
		if bad {
			if d.Errors == nil {
				d.Errors = map[string]int{}
			}
			d.Errors[e.Code]++
		} else if e.Processing != "photo" {
			if d.Processing == nil {
				d.Processing = map[string]int{}
			}
			d.Processing[e.Processing]++
		}
		s.Domains[e.Domain] = d
	}
	if !bad {
		s.Processing[e.Processing]++
		if e.Reason != "" {
			if s.Reasons == nil {
				s.Reasons = map[string]int{}
			}
			s.Reasons[e.Reason]++
		}
		return
	}
	s.ErrorStats[e.Code]++
	s.Stages[e.Stage]++
	e.Time = time.Now().UTC()
	e.URL = safeURL(e.URL)
	if len(s.Recent) == 200 {
		s.Recent = s.Recent[1:]
	}
	s.Recent = append(s.Recent, e.Incident)
}
func (s *Stats) Reset() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	v := empty()
	if err := s.save(v); err != nil {
		return err
	}
	s.snapshot = v
	return nil
}
func (s *Stats) Save() error { s.mu.Lock(); defer s.mu.Unlock(); return s.save(s.snapshot) }
func (s *Stats) save(v snapshot) error {
	dir := filepath.Dir(s.path)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, ".statistics-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if err = json.NewEncoder(f).Encode(v); err != nil {
		f.Close()
		return err
	}
	if err = f.Close(); err != nil {
		return err
	}
	return os.Rename(f.Name(), s.path)
}
func (s *Stats) StartPeriodicSave(ctx context.Context, interval time.Duration) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if err := s.Save(); err != nil {
				slog.Error("Сохранение статистики", "error", err)
			}
		}
	}
}
