package main

import (
	"net/http"
	"os"
	"path/filepath"
	"time"
)

const heartbeat = "/var/tmp/yt_dw/media/.poll"

// Отмечаем реальный цикл long polling, не создавая второго потребителя обновлений.
type pollMonitor struct{}

func (*pollMonitor) RoundTrip(req *http.Request) (*http.Response, error) {
	if filepath.Base(req.URL.Path) == "getUpdates" {
		if err := os.MkdirAll(filepath.Dir(heartbeat), 0700); err == nil {
			_ = os.WriteFile(heartbeat, []byte("poll"), 0600)
		}
	}
	return http.DefaultTransport.RoundTrip(req)
}

func ready() bool {
	fi, err := os.Stat(heartbeat)
	return err == nil && time.Since(fi.ModTime()) < 3*time.Minute
}
