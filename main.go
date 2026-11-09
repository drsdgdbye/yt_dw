package main

import (
	"context"
	"log"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"yt_dw/config"
	"yt_dw/internal/bans"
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
	const (
		pollTimeout       = 120 * time.Second
		httpClientTimeout = 130 * time.Second
	)

	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, os.Kill, syscall.SIGTERM)
	defer cancel()

	cfg := config.NewConfig("application.yaml")
	logger.Init(cfg.Log.Level, cfg.Log.Format)

	dw := downloader.New("script/yt_dw.sh")
	fs := filestore.New("/var/tmp/yt_dw/")
	st := stats.New("/var/tmp/yt_dw/stats.json")
	bl, err := bans.New("/var/tmp/yt_dw/bans.json")
	if err != nil {
		log.Fatalf("load bans error: %v", err)
	}
	defer st.Save()
	go st.StartPeriodicSave(ctx, 30*time.Second)
	h := telegram.NewHandler(dw, fs, st, bl, cfg.Telegram.AdminIDs)

	opts := []bot.Option{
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
		bot.WithMessageTextHandler("/banuser", bot.MatchTypePrefix, func(ctx context.Context, b *bot.Bot, update *models.Update) {
			h.BanUser(ctx, b, update)
		}),
		bot.WithMessageTextHandler("/unbanuser", bot.MatchTypePrefix, func(ctx context.Context, b *bot.Bot, update *models.Update) {
			h.UnbanUser(ctx, b, update)
		}),
		bot.WithMessageTextHandler("/banchat", bot.MatchTypePrefix, func(ctx context.Context, b *bot.Bot, update *models.Update) {
			h.BanChat(ctx, b, update)
		}),
		bot.WithMessageTextHandler("/unbanchat", bot.MatchTypePrefix, func(ctx context.Context, b *bot.Bot, update *models.Update) {
			h.UnbanChat(ctx, b, update)
		}),
		bot.WithMessageTextHandler("/banlist", bot.MatchTypePrefix, func(ctx context.Context, b *bot.Bot, update *models.Update) {
			h.BanList(ctx, b, update)
		}),
		bot.WithMessageTextHandler("https://", bot.MatchTypePrefix, func(ctx context.Context, b *bot.Bot, update *models.Update) {
			h.Link(ctx, b, update)
		}),
		bot.WithCallbackQueryDataHandler("ig:", bot.MatchTypePrefix, func(ctx context.Context, b *bot.Bot, update *models.Update) {
			h.PickMedia(ctx, b, update)
		}),
		bot.WithHTTPClient(pollTimeout, &http.Client{
			Timeout: httpClientTimeout,
		}),
	}

	b, err := bot.New(cfg.Telegram.Token, opts...)
	if nil != err {
		panic(err)
	}

	b.Start(ctx)
}
