package downloader

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func fake(t *testing.T, dir, name, body string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte("#!/bin/bash\nset -eu\n"+body), 0700); err != nil {
		t.Fatal(err)
	}
}
func TestDownload(t *testing.T) {
	bin, root := t.TempDir(), t.TempDir()
	t.Setenv("PATH", bin+":"+os.Getenv("PATH"))
	t.Setenv("SAVE_DIR", root)
	fake(t, bin, "yt-dlp", `case "$*" in
 *'--print %(ext)s'*) printf 'NA\nmp4\n';;
 *'--simulate'*) case "$*" in
    *private*) echo 'Private video' >&2;exit 1;;
    *photo*) echo '{"id":"a","thumbnail":"https://example.com/image.jpg"}';;
    *large*) echo '{"id":"x","format_id":"1","filesize":209715201}';;
    *) echo '{"id":"stats","format_id":"18","ext":"mp4"}';;
 esac;;
 *bad*) echo 'partial' >source.mp4.part; exit 1;;
 *escape*) echo '../stats.json';;
 *) [[ "$*" == *'-f 18 '* ]];echo data > source.test.mp4;echo "$PWD/source.test.mp4";;
esac`)
	fake(t, bin, "curl", "echo photo > result.jpg")
	fake(t, bin, "ffprobe", `echo '{"streams":[{"codec_type":"video","codec_name":"h264","pix_fmt":"yuv420p"}],"format":{"format_name":"mov,mp4","tags":{"major_brand":"isom"}}}'`)
	d := New("../../script/yt_dw.sh", filepath.Join(root, "media"))
	state := filepath.Join(root, "stats.json")
	if err := os.WriteFile(state, []byte("keep"), 0600); err != nil {
		t.Fatal(err)
	}
	items, err := d.List(t.Context(), "https://example.com")
	if err != nil || len(items) != 2 || items[0].Kind != "photo" || items[1].Index != 2 {
		t.Fatal(items, err)
	}
	for name, code := range map[string]string{"bad": "download_error", "escape": "incomplete_download", "private": "private_media", "large": "source_size_limit"} {
		t.Run(name, func(t *testing.T) {
			_, err := d.Download(t.Context(), "https://example.com/"+name, 0, nil)
			var se *ScriptError
			if !errors.As(err, &se) || se.Code != code {
				t.Fatal(err)
			}
		})
	}
	if b, err := os.ReadFile(state); err != nil || string(b) != "keep" {
		t.Fatal("повреждена статистика")
	}
	photo, err := d.Download(t.Context(), "https://example.com/photo", 2, nil)
	if err != nil || photo.Processing != "photo" {
		t.Fatal(photo, err)
	}
	photo.Cleanup()
	results := make(chan Result, 2)
	for range 2 {
		go func() {
			r, err := d.Download(t.Context(), "https://example.com/movie", 0, nil)
			if err != nil {
				t.Error(err)
			}
			results <- r
		}()
	}
	a, b := <-results, <-results
	if a.Name == b.Name || a.Name == "" || b.Name == "" {
		t.Fatal(a.Name, b.Name)
	}
	a.Cleanup()
	if _, err = os.Stat(filepath.Join(d.root, b.Name)); err != nil {
		t.Fatal(err)
	}
	b.Cleanup()
	if entries, err := os.ReadDir(d.root); err != nil || len(entries) != 0 {
		t.Fatal(entries, err)
	}
}
func TestReelSelection(t *testing.T) {
	m := metadata{Duration: 109.4, Formats: []format{
		{ID: "audio", VCodec: "none", ACodec: "mp4a.40.5", Approx: 895315},
		{ID: "direct", Ext: "mp4", Width: 720, Height: 1280},
		{ID: "dash", Ext: "mp4", Width: 720, Height: 1280, VCodec: "vp09.00", ACodec: "none", Approx: 7044936},
	}}
	if id, _ := m.choose(); id != "direct" {
		t.Fatal(id)
	}
	m.Formats = append(m.Formats, format{ID: "avc", VCodec: "avc1", ACodec: "none", Width: 540, Height: 960})
	if id, _ := m.choose(); id != "avc+audio" {
		t.Fatal(id)
	}
	m.Formats[3].Filesize = maxSource + 1
	m.Formats[1].Filesize = maxUpload + 1
	if id, _ := m.choose(); id != "dash+audio" {
		t.Fatal(id)
	}
}
func TestEncodingMode(t *testing.T) {
	p := properties{duration: 30, codec: "vp9", size: 4 << 20}
	_, args, err := p.plan()
	if err != nil || !strings.Contains(strings.Join(args, " "), "-crf 23") || strings.Contains(strings.Join(args, " "), "-b:v") || !strings.Contains(p.reason(), "vp9") {
		t.Fatal(args, err)
	}
	p.size = maxUpload + 1
	_, args, err = p.plan()
	if err != nil || !strings.Contains(strings.Join(args, " "), "-b:v") {
		t.Fatal(args, err)
	}
}

func TestSelection(t *testing.T) {
	for _, tc := range []struct {
		name string
		size float64
		want string
	}{{"4k", maxUpload, "4k"}, {"oversize", maxUpload + 1, "480"}} {
		t.Run(tc.name, func(t *testing.T) {
			m := metadata{Formats: []format{{ID: "480", Ext: "mp4", VCodec: "avc1", ACodec: "aac", Height: 480, Filesize: 20 << 20}, {ID: "4k", Ext: "mp4", VCodec: "avc1", ACodec: "aac", Height: 2160, Filesize: tc.size}}}
			if id, _ := m.choose(); id != tc.want {
				t.Fatal(id)
			}
		})
	}
	m := metadata{Formats: []format{{ID: "v", VCodec: "avc1", ACodec: "none", Filesize: 49 << 20}, {ID: "a", VCodec: "none", ACodec: "aac", Filesize: 3 << 20}, {ID: "b", VCodec: "none", ACodec: "aac", Filesize: 1 << 20}}}
	if id, _ := m.choose(); id != "v+b" {
		t.Fatal(id)
	}
}
func TestPlan(t *testing.T) {
	for _, tc := range []struct {
		p    properties
		want string
	}{
		{properties{mp4: true, videoOK: true, audioOK: true, size: maxUpload}, "original"},
		{properties{videoOK: true, audioOK: true}, "remux"},
		{properties{videoOK: true, sound: true}, "audio_transcode"},
		{properties{duration: 15}, "video_transcode"},
		{properties{duration: 300, size: maxUpload + 1, sound: true}, "compressed"},
	} {
		t.Run(tc.want, func(t *testing.T) {
			kind, _, err := tc.p.plan()
			if err != nil || kind != tc.want {
				t.Fatal(kind, err)
			}
		})
	}
	if v, a, s := budget(300, true); v != 1214 || a != 128 || s != 720 {
		t.Fatal(v, a, s)
	}
	for _, n := range []float64{0, -1, 2000} {
		if _, _, s := budget(n, true); s != 0 {
			t.Fatal(n)
		}
	}
}
func TestProxyRejectsLocal(t *testing.T) {
	addr, err := mediaProxy(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	proxy, err := url.Parse(addr)
	if err != nil {
		t.Fatal(err)
	}
	c := http.Client{Transport: &http.Transport{Proxy: http.ProxyURL(proxy)}, Timeout: time.Second}
	_, err = c.Get("https://127.0.0.1/")
	if err == nil || !strings.Contains(err.Error(), "Forbidden") {
		t.Fatal(err)
	}
}

func TestCancellation(t *testing.T) {
	j := job{dir: t.TempDir()}
	start := time.Now()
	_, err := j.run(t.Context(), "metadata", 50*time.Millisecond, "bash", "-c", "sleep 30 & wait")
	if err == nil || time.Since(start) > 3*time.Second {
		t.Fatal(err)
	}
	slots := make(chan struct{}, 1)
	slots <- struct{}{}
	if acquire(t.Context(), slots, time.Millisecond) == nil {
		t.Fatal("лимит не работает")
	}
}

// Запускается отдельно с реальными бинарниками из сборочного образа.
func TestRealFFmpeg(t *testing.T) {
	if os.Getenv("YT_DW_MEDIA_TEST") == "" {
		t.Skip("нужны ffmpeg, ffprobe, yt-dlp")
	}
	t.Run("audio", func(t *testing.T) {
		j := job{dir: t.TempDir(), d: New("", "")}
		path := filepath.Join(j.dir, "source.mkv")
		cmd := exec.Command("ffmpeg", "-loglevel", "error", "-f", "lavfi", "-i", "testsrc2=size=128x128:duration=1", "-f", "lavfi", "-i", "sine=duration=1", "-c:v", "libx264", "-c:a", "libopus", path)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%s %v", out, err)
		}
		kind, err := j.prepare(t.Context(), "source.mkv", func(string) {})
		if err != nil || kind != "audio_transcode" {
			t.Fatal(kind, err)
		}
	})
	for _, tc := range []struct{ size, codec, ext, kind string }{{"320x240", "libx264", "mp4", "original"}, {"320x240", "libx264", "mkv", "remux"}, {"800x1000", "mpeg4", "mp4", "video_transcode"}, {"1200x800", "mpeg4", "mp4", "video_transcode"}, {"320x240", "libx264", "mp4", "compressed"}} {
		t.Run(tc.kind, func(t *testing.T) {
			dir := t.TempDir()
			j := job{dir: dir, d: New("", dir)}
			name := "source." + tc.ext
			path := filepath.Join(dir, name)
			cmd := exec.Command("ffmpeg", "-loglevel", "error", "-f", "lavfi", "-i", "testsrc2=size="+tc.size+":rate=60:duration=1", "-c:v", tc.codec, path)
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("%s %v", out, err)
			}
			if tc.kind == "compressed" {
				if err := os.Truncate(path, maxUpload+1); err != nil {
					t.Fatal(err)
				}
			}
			got, err := j.prepare(context.Background(), name, func(string) {})
			if err != nil || got != tc.kind {
				t.Fatal(got, err)
			}
			if strings.HasSuffix(tc.kind, "transcode") {
				out, err := exec.Command("ffprobe", "-v", "error", "-show_entries", "stream=width,height,r_frame_rate", "-of", "csv=p=0", filepath.Join(dir, "result.mp4")).Output()
				if err != nil || !strings.Contains(string(out), "720") || !strings.Contains(string(out), "30/1") {
					t.Fatal(string(out), err)
				}
			}
		})
	}
}
