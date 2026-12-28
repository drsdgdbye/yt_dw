package cookies

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

type status struct {
	Auth, Problem                    string
	Updated, Expires, Until, Success time.Time
	AnonymousSuccess, CookieSuccess  time.Time
	Attempts, Updates, SaveErrors    int
	Hits                             []time.Time
}
type Store struct {
	dir    string
	mu     sync.Mutex
	state  map[string]status
	alerts chan string
}

var sources = []string{"instagram", "youtube"}

func New(dir string) (*Store, error) {
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, err
	}
	if err := os.Chmod(dir, 0700); err != nil {
		return nil, err
	}
	s := &Store{dir: dir, state: map[string]status{}, alerts: make(chan string, 32)}
	data, err := os.ReadFile(filepath.Join(dir, "status.json"))
	if err == nil {
		if err = json.Unmarshal(data, &s.state); err != nil || s.state == nil {
			return nil, errors.New("повреждён статус источников")
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	s.check()
	return s, nil
}
func (s *Store) path(src string) string { return filepath.Join(s.dir, src+".txt") }
func (s *Store) check() {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, src := range sources {
		s.refresh(src)
	}
}
func (s *Store) refresh(src string) (jar, status) {
	st := s.state[src]
	path := s.path(src)
	j, err := read(path, src)
	info, statErr := os.Stat(path)
	switch {
	case errors.Is(err, os.ErrNotExist):
		st.Auth = "anonymous"
		st.Expires = time.Time{}
		st.Updated = time.Time{}
	case err != nil || statErr != nil || os.Chmod(path, 0600) != nil:
		st.Auth = "cookies_read_error"
		j = nil
	default:
		if !info.ModTime().Equal(st.Updated) || st.Auth != "invalid" && st.Auth != "challenge_required" && st.Auth != "expired" {
			st.Auth, st.Expires = j.session(src, time.Now())
		}
		st.Updated = info.ModTime().UTC()
	}
	s.update(src, st)
	return j, st
}

var labels = map[string]string{"anonymous": "Anonymous access", "present": "Session present, not verified", "invalid": "Session rejected", "expired": "Session expired", "expiring": "Session expires within 7 days", "challenge_required": "Sign-in verification required", "cookies_read_error": "Couldn't read cookies", "cookies_save_error": "Couldn't save cookies"}

func (s *Store) alert(src, msg string) {
	select {
	case s.alerts <- src + ": " + msg:
	default:
		slog.Warn("Очередь уведомлений заполнена")
	}
}
func (s *Store) update(src string, st status) {
	old := s.state[src]
	if old.Auth != st.Auth && (st.Auth != "present" || old.Auth != "") {
		s.alert(src, labels[st.Auth])
	}
	if old.Problem != st.Problem {
		if st.Problem == "" {
			s.alert(src, "The working cookie file is readable again.")
		} else {
			s.alert(src, labels[st.Problem])
		}
	}
	if old.Attempts == 0 && st.Attempts > 0 {
		s.alert(src, "Requests paused until "+stamp(st.Until)+" UTC due to rate limiting.")
	}
	if old.Attempts > 0 && st.Attempts == 0 {
		s.alert(src, "The site is responding again.")
	}
	s.state[src] = st
	if old.Auth == st.Auth && old.Problem == st.Problem && old.Updated.Equal(st.Updated) && old.Success.Equal(st.Success) && old.Attempts == st.Attempts && old.SaveErrors == st.SaveErrors {
		return
	}
	data, err := json.Marshal(s.state)
	if err == nil {
		err = atomic(filepath.Join(s.dir, "status.json"), data)
	}
	if err != nil {
		slog.Error("Запись статуса источников", "error", err)
	}
}
func (s *Store) Watch(ctx context.Context, notify func(string)) {
	tick := time.NewTicker(time.Hour)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			s.check()
		case msg := <-s.alerts:
			notify(msg)
		}
	}
}

type Session struct {
	store     *Store
	src, path string
	base      jar
	start     time.Time
}

// Для публичных запросов нужны только общая пауза и счётчик успехов.
func (s *Store) AnonymousInstagram() (*Session, time.Duration) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if wait := time.Until(s.state["instagram"].Until); wait > 0 {
		return nil, wait
	}
	return &Session{store: s, src: "instagram", start: time.Now()}, 0
}

func (t *Session) HasCookies() bool { return t != nil && len(t.base) > 0 }

func (s *Store) Begin(raw, dir string) (*Session, time.Duration, error) {
	src := Source(raw)
	if src == "" {
		return nil, 0, nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if wait := time.Until(s.state[src].Until); wait > 0 {
		return nil, wait, nil
	}
	base, st := s.refresh(src)
	session := &Session{s, src, filepath.Join(dir, "cookies.txt"), base, time.Now()}
	if st.Auth == "invalid" || st.Auth == "challenge_required" || st.Auth == "expired" || st.Auth == "cookies_read_error" || src == "instagram" && st.Auth == "anonymous" {
		session.base = nil
	}
	if len(session.base) > 0 {
		if err := session.base.save(session.path); err != nil {
			return nil, 0, err
		}
	} else if err := os.Remove(session.path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, 0, err
	}
	return session, 0, nil
}
func (t *Session) Finish(code string, retry time.Duration) time.Duration {
	if t == nil {
		return 0
	}
	s := t.store
	s.mu.Lock()
	defer s.mu.Unlock()
	st := s.state[t.src]
	var current jar
	if t.path != "" {
		current, st = s.refresh(t.src)
	}
	now := time.Now().UTC()
	switch code {
	case "rate_limit":
		if retry <= 0 {
			retry = []time.Duration{time.Minute, 5 * time.Minute, 15 * time.Minute, 30 * time.Minute}[max(0, min(st.Attempts, 3))]
		}
		if until := now.Add(retry); until.After(st.Until) {
			st.Until = until
		}
		st.Attempts++
		for len(st.Hits) > 0 && now.Sub(st.Hits[0]) > 24*time.Hour {
			st.Hits = st.Hits[1:]
		}
		st.Hits = append(st.Hits, now)
	case "cookies_invalid", "challenge_required", "cookies_expired":
		if len(t.base) > 0 && maps.Equal(current, t.base) {
			st.Auth = "invalid"
			if code == "cookies_expired" {
				st.Auth = "expired"
			}
			if code == "challenge_required" {
				st.Auth = code
			}
		}
	case "":
		st.Success = now
		if t.HasCookies() {
			st.CookieSuccess = now
		} else {
			st.AnonymousSuccess = now
		}
		if !st.Until.After(t.start) {
			st.Attempts = 0
			st.Until = time.Time{}
		}
		if len(t.base) > 0 && len(current) > 0 && st.Auth != "invalid" && st.Auth != "challenge_required" && st.Auth != "expired" {
			err := t.commit(current, &st)
			if err != nil {
				st.SaveErrors++
				st.Problem = "cookies_save_error"
				slog.Error("Обновление cookies", "source", t.src, "error", err)
			} else {
				st.Problem = ""
			}
		}
	}
	s.update(t.src, st)
	return st.Until.Sub(now)
}
func (t *Session) commit(current jar, st *status) error {
	work, err := read(t.path, t.src)
	if err != nil {
		return err
	}
	if len(work) == 0 {
		return malformed
	}
	result := merge(t.base, work, current)
	if maps.Equal(current, result) {
		return nil
	}
	auth, expiry := result.session(t.src, time.Now())
	if auth == "anonymous" && st.Auth != "anonymous" {
		return malformed
	}
	path := t.store.path(t.src)
	if err = result.save(path); err != nil {
		return err
	}
	info, err := os.Stat(path)
	if err != nil {
		return err
	}
	st.Updated = info.ModTime().UTC()
	st.Auth = auth
	st.Expires = expiry
	st.Updates++
	return nil
}
func stamp(t time.Time) string {
	if t.IsZero() {
		return "—"
	}
	return t.UTC().Format(time.DateTime)
}
func (s *Store) Report() string {
	s.check()
	s.mu.Lock()
	defer s.mu.Unlock()
	var b strings.Builder
	b.WriteString("\n## Source authentication (UTC)\n\n| Source | Status | Expires | File updated | Automatic updates | Save errors |\n|---|---|---|---|---:|---:|\n")
	for _, src := range sources {
		st := s.state[src]
		fmt.Fprintf(&b, "| %s | %s %s | %s | %s | %d | %d |\n", src, labels[st.Auth], labels[st.Problem], stamp(st.Expires), stamp(st.Updated), st.Updates, st.SaveErrors)
	}
	b.WriteString("\n## Rate limits by source (UTC)\n\n| Source | Paused until | Rate limits in the last 24 hours | Last rate limit | Last successful request | Last anonymous success | Last success with cookies |\n|---|---|---:|---|---|---|---|\n")
	for _, src := range sources {
		st := s.state[src]
		var last time.Time
		n := 0
		for _, hit := range st.Hits {
			last = hit
			if time.Since(hit) < 24*time.Hour {
				n++
			}
		}
		if time.Until(st.Until) <= 0 {
			st.Until = time.Time{}
		}
		fmt.Fprintf(&b, "| %s | %s | %d | %s | %s | %s | %s |\n", src, stamp(st.Until), n, stamp(last), stamp(st.Success), stamp(st.AnonymousSuccess), stamp(st.CookieSuccess))
	}
	return b.String()
}
