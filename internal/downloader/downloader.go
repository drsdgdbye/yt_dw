package downloader

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"yt_dw/internal/cookies"
)

type Media struct {
	Mode  Mode
	Index int
	Kind  string
}

type Mode string

const (
	Anonymous     Mode = "anonymous"
	Authenticated Mode = "authenticated"
)

type modeKey struct{}

// Режим выбирается сервером при листинге, а не из данных кнопки.
func WithMode(ctx context.Context, m Mode) context.Context {
	return context.WithValue(ctx, modeKey{}, m)
}

type Result struct {
	Name, Processing, Reason string
	Cleanup                  func()
}
type Downloader interface {
	List(context.Context, string) ([]Media, error)
	Download(context.Context, string, int, func(string)) (Result, error)
}
type ScriptError struct {
	Stage, Code, Reason string
	Err                 error
}

func (e *ScriptError) Error() string { return e.Stage + ": " + e.Code + ": " + e.Reason }
func (e *ScriptError) Unwrap() error { return e.Err }
func failure(stage, code string, err error) error {
	return &ScriptError{stage, code, Description(code), err}
}

type BashDownloader struct {
	Cookies                 *cookies.Store
	script, root            string
	jobs, downloads, encode chan struct{}
}

func New(script, root string) *BashDownloader {
	return &BashDownloader{nil, script, root, make(chan struct{}, 4), make(chan struct{}, 2), make(chan struct{}, 1)}
}

// В production каталог принадлежит одному экземпляру бота.
func (d *BashDownloader) CleanStale() error {
	entries, err := os.ReadDir(d.root)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	for _, e := range entries {
		if e.IsDir() && strings.HasPrefix(e.Name(), "job-") {
			if _, err := strconv.ParseUint(strings.TrimPrefix(e.Name(), "job-"), 10, 64); err == nil {
				if err = os.RemoveAll(filepath.Join(d.root, e.Name())); err != nil {
					return err
				}
			}
		}
	}
	return nil
}
func acquire(ctx context.Context, slots chan struct{}, wait time.Duration) error {
	timer := time.NewTimer(wait)
	defer timer.Stop()
	select {
	case slots <- struct{}{}:
		return nil
	case <-timer.C:
	case <-ctx.Done():
	}
	return failure("queue", "busy", ctx.Err())
}

type job struct {
	mode                     Mode
	domain, formatID, reason string
	dir, proxy               string
	d                        *BashDownloader
	cleanup                  func()
}

func (d *BashDownloader) start(ctx context.Context) (job, error) {
	if err := acquire(ctx, d.jobs, 2*time.Second); err != nil {
		return job{}, err
	}
	if err := os.MkdirAll(d.root, 0700); err != nil {
		<-d.jobs
		return job{}, failure("storage", "save_dir_error", err)
	}
	dir, err := os.MkdirTemp(d.root, "job-")
	if err != nil {
		<-d.jobs
		return job{}, failure("storage", "save_dir_error", err)
	}
	life, cancel := context.WithCancel(ctx)
	cleanup := func() {
		cancel()
		if err := os.RemoveAll(dir); err != nil {
			slog.Error("Удаление задания", "error", err)
		}
		<-d.jobs
	}
	proxy, err := mediaProxy(life)
	if err != nil {
		cleanup()
		return job{}, failure("download", "network_error", err)
	}
	return job{dir: dir, proxy: proxy, d: d, cleanup: cleanup}, nil
}

type limitedBuffer struct {
	strings.Builder
	limit int
}

func (b *limitedBuffer) Write(p []byte) (int, error) {
	n := len(p)
	b.Builder.Write(p[:min(n, b.limit-b.Len())])
	return n, nil
}

func (j job) run(parent context.Context, stage string, timeout time.Duration, name string, args ...string) (string, error) {
	return j.execute(parent, stage, timeout, nil, name, args...)
}

func (j job) execute(parent context.Context, stage string, timeout time.Duration, session *cookies.Session, name string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(parent, timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	cmd.WaitDelay = 2 * time.Second
	cmd.Env = append(cmd.Environ(), "SAVE_DIR="+j.dir, "MEDIA_PROXY="+j.proxy, "NO_PROXY=", "no_proxy=", "TMPDIR="+j.dir)
	if session.HasCookies() {
		cmd.Env = append(cmd.Env, "USE_COOKIES=1")
	} else {
		cmd.Env = append(cmd.Env, "USE_COOKIES=0")
	}
	out, diag := limitedBuffer{limit: 16 << 20}, limitedBuffer{limit: 64 << 10}
	cmd.Stdout = &out
	cmd.Stderr = &diag
	done := make(chan struct{})
	defer close(done)
	exceeded := make(chan struct{})
	if stage == "download" {
		go func() {
			ticker := time.NewTicker(100 * time.Millisecond)
			defer ticker.Stop()
			for {
				select {
				case <-done:
					return
				case <-ticker.C:
					var size, merged int64
					entries, _ := os.ReadDir(j.dir)
					for _, e := range entries {
						if fi, err := e.Info(); err == nil && !strings.HasSuffix(e.Name(), ".txt") {
							// При объединении исходные потоки и результат временно сосуществуют.
							if strings.Contains(e.Name(), ".temp.") {
								merged += fi.Size()
							} else {
								size += fi.Size()
							}
						}
					}
					if max(size, merged) > maxSource {
						close(exceeded)
						cancel()
						return
					}
				}
			}
		}()
	}
	err := cmd.Run()
	select {
	case <-exceeded:
		return "", failure(stage, "source_size_limit", err)
	default:
	}
	if err != nil {
		var code string
		if name == "bash" && len(args) >= 4 && (cookies.Source(args[2]) == "instagram" || args[1] == "--photo" && session != nil) {
			code = classifyInstagram(stage, diag.String())
		} else {
			code = classify(stage, diag.String())
		}
		if stage == "download" && len(args) > 1 && args[1] == "--photo" && code == "download_error" {
			code = "photo_download_error"
		}
		if ctx.Err() != nil {
			code = stage + "_timeout"
		}
		if errors.Is(err, exec.ErrNotFound) {
			code = "missing_" + name
		}
		if name == "nice" && cmd.ProcessState != nil && cmd.ProcessState.ExitCode() == 127 {
			code = "missing_ffmpeg"
		}
		if ctx.Err() == nil {
			if wait := session.Finish(code, retryAfter(diag.String())); code == "rate_limit" && wait > 0 {
				return "", limited(stage, wait)
			}
		}
		return "", failure(stage, code, err)
	}
	if out.Len() == out.limit {
		return "", failure(stage, "invalid_output", nil)
	}
	if ctx.Err() != nil {
		return "", failure(stage, stage+"_timeout", ctx.Err())
	}
	return strings.TrimSpace(out.String()), nil
}

func (j *job) request(ctx context.Context, stage string, timeout time.Duration, action, link, item string, extra ...string) (*cookies.Session, string, error) {
	store := j.d.Cookies
	instagram := cookies.Source(link) == "instagram"
	if instagram && j.mode == "" {
		if mode, _ := ctx.Value(modeKey{}).(Mode); mode == Anonymous || mode == Authenticated {
			j.mode = mode
		}
	}
	fallback := instagram && j.mode == "" && store != nil
	if j.mode == "" {
		j.mode = Anonymous
	}
	args := append([]string{j.d.script, action, link, item}, extra...)
	for {
		var session *cookies.Session
		var wait time.Duration
		var err error
		if store != nil {
			if instagram && j.mode == Anonymous {
				session, wait = store.AnonymousInstagram()
			} else {
				session, wait, err = store.Begin(link, j.dir)
			}
			if err != nil {
				return nil, "", failure("storage", "cookies_read_error", err)
			}
			if wait > 0 {
				return nil, "", limited(stage, wait)
			}
		}
		if instagram && j.mode == Authenticated && !session.HasCookies() {
			j.mode = Anonymous
			return nil, "", failure(stage, "auth_required", nil)
		}
		if session.HasCookies() {
			j.mode = Authenticated
		} else {
			j.mode = Anonymous
		}
		out, err := j.execute(ctx, stage, timeout, session, "bash", args...)
		var se *ScriptError
		if !fallback || !errors.As(err, &se) || se.Code != "auth_required" || ctx.Err() != nil {
			return session, out, err
		}
		j.logFailure(ctx, link, err)
		fallback = false
		j.mode = Authenticated
	}
}

func (j *job) logFailure(ctx context.Context, link string, err error) {
	var se *ScriptError
	if !errors.As(err, &se) {
		return
	}
	source := cookies.Source(link)
	if source == "" {
		source = "other"
	}
	mode := j.mode
	if mode == "" {
		mode = Anonymous
	}
	slog.WarnContext(ctx, "Media processing failed", "source", source, "stage", se.Stage, "code", se.Code, "mode", string(mode))
}

func (d *BashDownloader) List(ctx context.Context, link string) (result []Media, err error) {
	j, err := d.start(ctx)
	defer func() { j.logFailure(ctx, link, err) }()
	if err != nil {
		return nil, err
	}
	defer j.cleanup()
	if err = acquire(ctx, d.downloads, 10*time.Second); err != nil {
		return nil, err
	}
	defer func() { <-d.downloads }()
	session, out, err := j.request(ctx, "listing", time.Minute, "--list", link, "0")
	if err != nil {
		return nil, err
	}
	var items []Media
	for _, ext := range strings.Fields(out) {
		if !formatID.MatchString(ext) {
			return nil, failure("listing", "media_list_error", nil)
		}
		kind := "video"
		if ext == "NA" {
			kind = "photo"
		}
		items = append(items, Media{Index: len(items) + 1, Kind: kind, Mode: j.mode})
	}
	if len(items) == 0 || len(items) > 20 {
		return nil, failure("listing", "media_list_error", nil)
	}
	session.Finish("", 0)
	return items, nil
}

func (d *BashDownloader) Download(ctx context.Context, link string, index int, progress func(string)) (res Result, err error) {
	if progress == nil {
		progress = func(string) {}
	}
	j, err := d.start(ctx)
	defer func() { j.logFailure(ctx, link, err) }()
	if err != nil {
		return Result{}, err
	}
	defer func() {
		if err != nil {
			j.cleanup()
		}
	}()
	path, err := j.fetch(ctx, link, index, progress)
	if err != nil {
		return Result{}, err
	}
	kind := "photo"
	if path != "result.jpg" {
		kind, err = j.prepare(ctx, path, progress)
		if err != nil {
			return Result{}, err
		}
		path = "result.mp4"
	}
	return Result{Name: filepath.Join(filepath.Base(j.dir), path), Processing: kind, Reason: j.reason, Cleanup: j.cleanup}, nil
}
func (j *job) fetch(ctx context.Context, link string, index int, progress func(string)) (string, error) {
	if err := acquire(ctx, j.d.downloads, 10*time.Second); err != nil {
		return "", err
	}
	defer func() { <-j.d.downloads }()
	progress("Fetching media details...")
	item := strconv.Itoa(index)
	session, out, err := j.request(ctx, "metadata", time.Minute, "--metadata", link, item)
	if err != nil {
		return "", err
	}
	var m metadata
	if err = json.Unmarshal([]byte(out), &m); err != nil || m.ID == "" || m.Live {
		return "", failure("metadata", "metadata_error", err)
	}
	path := "result.jpg"
	if index > 0 && len(m.Formats) == 0 && m.Ext == "" && strings.HasPrefix(m.Thumbnail, "https://") {
		session.Finish("", 0)
		progress("Downloading photo...")
		// curl получает только URL фотографии, без учётных данных источника.
		j.mode = Anonymous
		session = nil
		if j.d.Cookies != nil && cookies.Source(link) == "instagram" {
			var wait time.Duration
			session, wait = j.d.Cookies.AnonymousInstagram()
			if wait > 0 {
				return "", limited("download", wait)
			}
		}
		_, err = j.execute(ctx, "download", time.Minute, session, "bash", j.d.script, "--photo", m.Thumbnail, item)
	} else {
		id, code := m.choose()
		if code != "" {
			return "", failure("metadata", code, nil)
		}
		session.Finish("", 0)
		progress("Downloading video...")
		if u, err := url.Parse(link); err == nil {
			j.domain = u.Hostname()
		}
		j.formatID = id
		session, path, err = j.request(ctx, "download", 5*time.Minute, "--download", link, item, id)
		path = strings.TrimPrefix(path, j.dir+"/")
		if err == nil && (!strings.HasPrefix(path, "source.") || strings.HasSuffix(path, ".part")) {
			return "", failure("download", "incomplete_download", nil)
		}
	}
	if err != nil {
		return "", err
	}
	if filepath.Base(path) != path {
		return "", failure("verification", "invalid_output", nil)
	}
	info, err := os.Lstat(filepath.Join(j.dir, path))
	if err != nil || !info.Mode().IsRegular() || info.Size() == 0 {
		return "", failure("download", "incomplete_download", err)
	}
	if info.Size() > maxSource {
		return "", failure("download", "source_size_limit", fmt.Errorf("%d bytes", info.Size()))
	}
	session.Finish("", 0)
	return path, nil
}
