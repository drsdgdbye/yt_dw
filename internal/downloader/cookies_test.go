package downloader

import (
	"bytes"
	"encoding/json"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"yt_dw/internal/cookies"
)

const reel = "https://www.instagram.com/reel/DhauMXbv9IF/?token=hidden-value"
const sessionFile = "# Netscape HTTP Cookie File\n.instagram.com\tTRUE\t/\tTRUE\t0\tsessionid\tfake-secret\n"

func testSource(t *testing.T, data string) (*BashDownloader, string, func() string) {
	t.Helper()
	bin, dir := t.TempDir(), t.TempDir()
	trace := filepath.Join(bin, "calls")
	t.Setenv("PATH", bin+":"+os.Getenv("PATH"))
	t.Setenv("TRACE", trace)
	t.Setenv("FAIL_ANON", "")
	t.Setenv("FAIL_AUTH", "")
	t.Setenv("FAIL_DOWNLOAD", "")
	if data != "" {
		if err := os.WriteFile(filepath.Join(dir, "instagram.txt"), []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	d := New("../../script/yt_dw.sh", t.TempDir())
	var err error
	d.Cookies, err = cookies.New(dir)
	if err != nil {
		t.Fatal(err)
	}
	fake(t, bin, "yt-dlp", `mode=anonymous; fail=$FAIL_ANON
 if [[ "$*" == *'--cookies cookies.txt'* ]]; then
   [[ -s cookies.txt ]];mode=authenticated;fail=$FAIL_AUTH
 else
   [[ ! -e cookies.txt ]]
 fi
 case "$*" in
 *'--print %(ext)s'*) op=list;;
 *'--simulate'*) op=metadata;;
 *) op=download;fail=$FAIL_DOWNLOAD;;
 esac
 echo "$op:$mode" >> "$TRACE"
 if [[ -n "$fail" ]];then echo "$fail secret-stderr" >&2;exit 1;fi
 case "$op" in
 list) printf 'mp4\nmp4\n';;
 metadata) echo '{"id":"x","format_id":"18","ext":"mp4"}';;
 download) echo data >source.mp4;echo source.mp4;;
 esac`)
	fake(t, bin, "ffprobe", `echo '{"streams":[{"codec_type":"video","codec_name":"h264","pix_fmt":"yuv420p"}],"format":{"format_name":"mov,mp4","tags":{"major_brand":"isom"}}}'`)
	return d, dir, func() string {
		b, err := os.ReadFile(trace)
		if err != nil {
			t.Fatal(err)
		}
		return strings.Join(strings.Fields(string(b)), " ")
	}
}
func statusForTest(t *testing.T, dir string) map[string]any {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(dir, "status.json"))
	if err != nil {
		t.Fatal(err)
	}
	var v map[string]map[string]any
	if err = json.Unmarshal(b, &v); err != nil {
		t.Fatal(err)
	}
	return v["instagram"]
}
func TestAnonymousFirst(t *testing.T) {
	for _, tc := range []struct{ name, data, anon, auth, download, want, calls string }{
		{"public", sessionFile, "", "Failed to parse JSON <!DOCTYPE", "", "", "metadata:anonymous download:anonymous"},
		{"login", sessionFile, "login_required", "", "", "", "metadata:anonymous metadata:authenticated download:authenticated"},
		{"only once", sessionFile, "login_required", "login_required", "", "auth_required", "metadata:anonymous metadata:authenticated"},
		{"absent", "", "login_required", "", "", "auth_required", "metadata:anonymous"},
		{"expired", strings.Replace(sessionFile, "\t0\t", "\t1\t", 1), "login_required", "", "", "auth_required", "metadata:anonymous"},
		{"no sessionid", strings.Replace(sessionFile, "sessionid", "mid", 1), "login_required", "", "", "auth_required", "metadata:anonymous"},
		{"broken file", "bad", "login_required", "", "", "auth_required", "metadata:anonymous"},
		{"challenge", sessionFile, "challenge_required login_required", "", "", "challenge_required", "metadata:anonymous"},
		{"checkpoint", sessionFile, "checkpoint_required login_required", "", "", "challenge_required", "metadata:anonymous"},
		{"plain 401", sessionFile, "HTTP Error 401: Unauthorized", "", "", "metadata_error", "metadata:anonymous"},
		{"html", sessionFile, "Failed to parse JSON <!DOCTYPE sign in", "", "", "metadata_error", "metadata:anonymous"},
		{"empty", sessionFile, "empty media response login required", "", "", "metadata_error", "metadata:anonymous"},
		{"html after login", sessionFile, "login_required", "Failed to parse JSON <!DOCTYPE", "", "metadata_error", "metadata:anonymous metadata:authenticated"},
		{"empty after login", sessionFile, "login_required", "empty media response", "", "metadata_error", "metadata:anonymous metadata:authenticated"},
		{"wait", sessionFile, "401 Please wait a few minutes before you try again login_required", "", "", "rate_limit", "metadata:anonymous"},
		{"feedback", sessionFile, "feedback_required login_required", "", "", "rate_limit", "metadata:anonymous"},
		{"download locked", sessionFile, "", "", "login_required", "auth_required", "metadata:anonymous download:anonymous"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d, dir, calls := testSource(t, tc.data)
			before := statusForTest(t, dir)
			t.Setenv("FAIL_ANON", tc.anon)
			t.Setenv("FAIL_AUTH", tc.auth)
			t.Setenv("FAIL_DOWNLOAD", tc.download)
			var logs bytes.Buffer
			old := slog.Default()
			slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
			defer slog.SetDefault(old)
			r, err := d.Download(t.Context(), reel, 0, nil)
			if err == nil {
				r.Cleanup()
			}
			var se *ScriptError
			if tc.want == "" && err != nil || tc.want != "" && (!errors.As(err, &se) || se.Code != tc.want) {
				t.Fatalf("want %q got %v", tc.want, err)
			}
			if tc.want == "rate_limit" {
				if _, err = d.List(t.Context(), reel); !errors.As(err, &se) || se.Code != "rate_limit" {
					t.Fatal(err)
				}
			}
			if got := calls(); got != tc.calls {
				t.Fatalf("%s != %s", got, tc.calls)
			}
			after := statusForTest(t, dir)
			for _, k := range []string{"Auth", "Updated", "Expires", "Updates", "SaveErrors"} {
				if before[k] != after[k] {
					t.Error(k)
				}
			}
			if tc.want != "" {
				mode := tc.calls[strings.LastIndex(tc.calls, ":")+1:]
				for _, field := range []string{"source=instagram", "stage=", "code=" + tc.want, "mode=" + mode} {
					if !strings.Contains(logs.String(), field) {
						t.Error(field, logs.String())
					}
				}
			}
			for _, secret := range []string{"hidden-value", "fake-secret", "secret-stderr", "DhauMXbv9IF"} {
				if strings.Contains(logs.String(), secret) {
					t.Error("утечка в лог")
				}
			}
		})
	}
}
func TestCarouselMode(t *testing.T) {
	for _, mode := range []Mode{Anonymous, Authenticated} {
		t.Run(string(mode), func(t *testing.T) {
			d, dir, calls := testSource(t, sessionFile)
			url := "https://instagram.com/p/a/"
			want := "list:anonymous"
			if mode == Authenticated {
				t.Setenv("FAIL_ANON", "login_required")
				want += " list:authenticated"
			} else {
				if err := os.Remove(filepath.Join(dir, "instagram.txt")); err != nil {
					t.Fatal(err)
				}
			}
			items, err := d.List(t.Context(), url)
			if err != nil || len(items) != 2 {
				t.Fatal(err)
			}
			for _, item := range items {
				if item.Mode != mode {
					t.Fatal(item.Mode)
				}
				r, err := d.Download(WithMode(t.Context(), item.Mode), url, item.Index, nil)
				if err != nil {
					t.Fatal(err)
				}
				r.Cleanup()
				want += " metadata:" + string(mode) + " download:" + string(mode)
			}
			if calls() != want {
				t.Fatal(calls())
			}
			st := statusForTest(t, dir)
			if st["Auth"] != "present" {
				t.Fatal("сессия изменилась")
			}
			if mode == Anonymous && st["AnonymousSuccess"] != st["Success"] || mode == Authenticated && st["CookieSuccess"] != st["Success"] || st["AnonymousSuccess"] == st["CookieSuccess"] {
				t.Fatal("режим успеха")
			}
		})
	}
}
func TestYouTubeCookiesFirst(t *testing.T) {
	d, dir, calls := testSource(t, sessionFile)
	if err := os.WriteFile(filepath.Join(dir, "youtube.txt"), []byte(strings.NewReplacer("instagram", "youtube", "sessionid", "SID").Replace(sessionFile)), 0600); err != nil {
		t.Fatal(err)
	}
	r, err := d.Download(t.Context(), "https://youtu.be/abc", 0, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Cleanup()
	if calls() != "metadata:authenticated download:authenticated" {
		t.Fatal(calls())
	}
}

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
	fake(t, bin, "yt-dlp", `[[ "$*" == *'--cookies cookies.txt'* ]] || { echo login_required >&2;exit 1; }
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
