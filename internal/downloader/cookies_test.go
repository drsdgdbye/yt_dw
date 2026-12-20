package downloader

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"yt_dw/internal/cookies"
)

func TestCookieFlow(t *testing.T) {
	bin, root, dir := t.TempDir(), t.TempDir(), t.TempDir()
	t.Setenv("PATH", bin+":"+os.Getenv("PATH"))
	path := filepath.Join(dir, "instagram.txt")
	if err := os.WriteFile(path, []byte("# Netscape HTTP Cookie File\n.instagram.com\tTRUE\t/\tTRUE\t0\tsessionid\tfirst\n"), 0600); err != nil {
		t.Fatal(err)
	}
	d := New("../../script/yt_dw.sh", root)
	var err error
	d.Cookies, err = cookies.New(dir)
	if err != nil {
		t.Fatal(err)
	}
	fake(t, bin, "yt-dlp", `[[ "$*" == *'--cookies cookies.txt'* ]] || exit 1
 printf '.instagram.com\tTRUE\t/\tTRUE\t0\tmid\tchanged\n' >> cookies.txt
 echo NA`)
	url := "https://instagram.com/p/a/"
	if _, err = d.List(t.Context(), url); err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(path)
	if !strings.Contains(string(data), "changed") {
		t.Fatal("нет обновления")
	}
	fake(t, bin, "yt-dlp", `echo 'HTTP Error 429' >&2; echo 'Retry-After: 120' >&2;exit 1`)
	if _, err = d.List(t.Context(), url); err == nil {
		t.Fatal("ожидалось ограничение")
	}
	fake(t, bin, "yt-dlp", "echo NA")
	if _, err = d.List(t.Context(), url); err == nil || !strings.Contains(err.Error(), "rate_limit") {
		t.Fatal(err)
	}
	if wait := retryAfter("Retry-After: 120"); wait != 2*time.Minute {
		t.Fatal(wait)
	}
}
