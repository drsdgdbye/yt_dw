package cookies

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

const sample = "# Netscape HTTP Cookie File\n#HttpOnly_.instagram.com\tTRUE\t/\tTRUE\t0\tsessionid\tprivate-value\n.instagram.com\tTRUE\t/\tTRUE\t0\tmid\told\n.youtube.com\tTRUE\t/\tTRUE\t0\tSID\tforeign\n"

func put(t *testing.T, path, data string) {
	t.Helper()
	if err := atomic(path, []byte(data)); err != nil {
		t.Fatal(err)
	}
}
func fixture(t *testing.T) *Store {
	dir := t.TempDir()
	put(t, filepath.Join(dir, "instagram.txt"), sample)
	s, err := New(dir)
	if err != nil {
		t.Fatal(err)
	}
	return s
}
func start(t *testing.T, s *Store) *Session {
	t.Helper()
	a, wait, err := s.Begin("https://www.instagram.com/p/a/", t.TempDir())
	if err != nil || wait != 0 || a == nil {
		t.Fatal(err, wait)
	}
	return a
}
func TestMerge(t *testing.T) {
	s := fixture(t)
	a, b := start(t, s), start(t, s)
	data, err := os.ReadFile(a.path)
	if err != nil || strings.Contains(string(data), "foreign") {
		t.Fatal("изоляция доменов")
	}
	put(t, a.path, strings.Replace(sample, "private-value", "renewed", 1))
	put(t, b.path, strings.Replace(sample, "old", "new", 1))
	var wg sync.WaitGroup
	wg.Go(func() { a.Finish("", 0) })
	wg.Go(func() { b.Finish("", 0) })
	wg.Wait()
	path := s.path("instagram")
	data, err = os.ReadFile(path)
	if err != nil || !strings.Contains(string(data), "renewed") || !strings.Contains(string(data), "new") || strings.Contains(string(data), "foreign") {
		t.Fatal("потеря изменений")
	}
	if info, err := os.Stat(path); err != nil || info.Mode().Perm() != 0600 {
		t.Fatal("права")
	}
	c := start(t, s)
	put(t, c.path, strings.Replace(sample, "private-value", "stale", 1))
	put(t, path, sample)
	c.Finish("", 0)
	if strings.Contains(s.Report(), "private-value") {
		t.Fatal("утечка в отчёт")
	}
	data, _ = os.ReadFile(path)
	if !strings.Contains(string(data), "private-value") {
		t.Fatal("ручная замена потеряна")
	}
	for _, bad := range []string{"", "error", "# Netscape HTTP Cookie File\ninvalid"} {
		c = start(t, s)
		put(t, c.path, bad)
		c.Finish("", 0)
		data, _ = os.ReadFile(path)
		if !strings.Contains(string(data), "private-value") {
			t.Fatal("повреждение файла")
		}
	}
}
func TestState(t *testing.T) {
	s := fixture(t)
	if len(s.alerts) != 1 {
		t.Fatal("ожидалось сообщение об отсутствии YouTube")
	}
	s.check()
	if len(s.alerts) != 1 {
		t.Fatal("повторное уведомление")
	}
	a := start(t, s)
	a.Finish("challenge_required", 0)
	if _, err := os.Stat(start(t, s).path); !os.IsNotExist(err) {
		t.Fatal("неверная сессия осталась активной")
	}
	for _, tc := range []struct {
		seconds int64
		want    string
	}{{0, "present"}, {1, "expired"}, {time.Now().Unix() + 3600, "expiring"}} {
		j := jar{"test": fmt.Sprintf(".instagram.com\tTRUE\t/\tTRUE\t%d\tsessionid\tx", tc.seconds)}
		if got, _ := j.session("instagram", time.Now()); got != tc.want {
			t.Fatal(got)
		}
	}
	if Source("https://instagram.com.example.org/") != "" || Source("https://youtu.be/a") != "youtube" {
		t.Fatal("выбор домена")
	}
}
func TestLimitRestart(t *testing.T) {
	s := fixture(t)
	a := start(t, s)
	if wait := a.Finish("rate_limit", 90*time.Second); wait != 90*time.Second {
		t.Fatal(wait)
	}
	s, err := New(s.dir)
	if err != nil || len(s.alerts) != 0 {
		t.Fatal(err)
	}
	if _, wait, _ := s.Begin("https://instagram.com/", t.TempDir()); wait <= 0 {
		t.Fatal("пауза потеряна")
	}
	if _, wait, _ := s.Begin("https://youtube.com/", t.TempDir()); wait != 0 {
		t.Fatal("лишняя пауза")
	}
	st := s.state["instagram"]
	st.Until = time.Now().Add(-time.Second)
	s.state["instagram"] = st
	start(t, s).Finish("", 0)
	if s.state["instagram"].Attempts != 0 || len(s.alerts) != 1 {
		t.Fatal("нет восстановления")
	}
}
