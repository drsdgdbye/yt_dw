package main

import (
	"context"
	"log"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"yt_dw/config"
	"yt_dw/internal/bans"
	"yt_dw/internal/cookies"
	"yt_dw/internal/downloader"
	"yt_dw/internal/filestore"
	"yt_dw/internal/logger"
	"yt_dw/internal/stats"
	"yt_dw/internal/telegram"

	"github.com/go-telegram/bot"
	"github.com/go-telegram/bot/models"
)

// main — точка входа: конфиг, логгер, зависимости, запуск long-polling.
func main() {
	if len(os.Args) == 2 && os.Args[1] == "healthcheck" {
		if !ready() {
			os.Exit(1)
		}
		return
	}
	const (
		pollTimeout       = 120 * time.Second
		httpClientTimeout = 130 * time.Second
		dataDir           = "/var/lib/yt_dw"
		mediaDir          = "/var/tmp/yt_dw/media"
	)

	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()

	cfg := config.NewConfig("application.yaml")
	if err := os.Remove(heartbeat); err != nil && !os.IsNotExist(err) {
		log.Fatal(err)
	}
	monitor := &pollMonitor{}
	logger.Init(cfg.Log.Level, cfg.Log.Format)

	dw := downloader.New("script/yt_dw.sh", mediaDir)
	sessions, err := cookies.New(filepath.Join(dataDir, "cookies"))
	if err != nil {
		log.Fatal(err)
	}
	dw.Cookies = sessions
	fs := filestore.New(mediaDir)
	if err := dw.CleanStale(); err != nil {
		log.Fatal(err)
	}
	st := stats.New(filepath.Join(dataDir, "statistics.json"))
	if err := st.Load(); err != nil {
		log.Fatalf("load statistics: %v", err)
	}
	bl, err := bans.New(filepath.Join(dataDir, "bans.json"))
	if err != nil {
		log.Fatalf("load bans error: %v", err)
	}
	h := telegram.NewHandler(dw, fs, st, bl, cfg.Telegram.AdminIDs)
	h.SourceReport = sessions.Report

	opts := []bot.Option{
		// Start дождётся завершения обработчиков перед финальной записью статистики.
		bot.WithWorkers(8),
		bot.WithNotAsyncHandlers(),
		bot.WithDefaultHandler(func(ctx context.Context, b *bot.Bot, update *models.Update) {
			h.Default(ctx, b, update)
		}),
		bot.WithMiddlewares(h.BanMiddleware),
		bot.WithMessageTextHandler("/start", bot.MatchTypeExact, func(ctx context.Context, b *bot.Bot, update *models.Update) {
			h.Start(ctx, b, update)
		}),
		bot.WithMessageTextHandler("/stats", bot.MatchTypeExact, func(ctx context.Context, b *bot.Bot, update *models.Update) {
			h.Stats(ctx, b, update)
		}),
		bot.WithMessageTextHandler("/resetstats", bot.MatchTypeExact, func(ctx context.Context, b *bot.Bot, update *models.Update) {
			h.ResetStats(ctx, b, update)
		}),
		bot.WithMessageTextHandler("https://", bot.MatchTypePrefix, func(ctx context.Context, b *bot.Bot, update *models.Update) {
			h.Link(ctx, b, update)
		}),
		bot.WithCallbackQueryDataHandler("ig:", bot.MatchTypePrefix, func(ctx context.Context, b *bot.Bot, update *models.Update) {
			h.PickMedia(ctx, b, update)
		}),
		bot.WithHTTPClient(pollTimeout, &http.Client{
			Timeout:   httpClientTimeout,
			Transport: monitor,
		}),
		bot.WithSkipGetMe(),
	}

	b, err := bot.New(cfg.Telegram.Token, opts...)
	if nil != err {
		panic(err)
	}

	initCtx, cancelInit := context.WithTimeout(ctx, 10*time.Second)
	me, err := b.GetMe(initCtx)
	cancelInit()
	if err != nil {
		log.Fatalf("get bot info: %v", err)
	}
	h.RegisterBanCommands(b, me.Username)
	go sessions.Watch(ctx, func(msg string) {
		for _, id := range cfg.Telegram.AdminIDs {
			if id > 0 {
				notify, stop := context.WithTimeout(ctx, 10*time.Second)
				telegram.SendMessage(notify, b, id, msg)
				stop()
			}
		}
	})
	done := make(chan struct{})
	go func() { st.StartPeriodicSave(ctx, 30*time.Second); close(done) }()
	b.Start(ctx)
	cancel()
	<-done
	if err := st.Save(); err != nil {
		log.Printf("save statistics: %v", err)
	}
}
