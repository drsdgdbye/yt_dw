package telegram

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"yt_dw/internal/bans"
	"yt_dw/internal/downloader"
	"yt_dw/internal/filestore"
	"yt_dw/internal/stats"
	"yt_dw/internal/validator"

	"github.com/go-telegram/bot"
	"github.com/go-telegram/bot/models"
)

// Handler — основной обработчик команд и сообщений бота.
type Handler struct {
	downloader downloader.Downloader
	store      filestore.FileStore
	stats      *stats.Stats
	bans       *bans.BanList
	adminIDs   []int64
}

// NewHandler создаёт Handler с переданными зависимостями.
func NewHandler(d downloader.Downloader, s filestore.FileStore, st *stats.Stats, bl *bans.BanList, adminIDs []int64) *Handler {
	return &Handler{downloader: d, store: s, stats: st, bans: bl, adminIDs: adminIDs}
}

// Start — обработчик /start. Отвечает приветствием и считает новый чат.
func (h *Handler) Start(ctx context.Context, b BotClient, update *models.Update) {
	if update.Message == nil {
		return
	}

	h.stats.Start()
	SendMessage(ctx, b, update.Message.Chat.ID, "Стартуем 🚀")
}

// Link — обработчик ссылок. Валидирует, скачивает, отправляет видео, собирает статистику.
func (h *Handler) Link(ctx context.Context, b BotClient, update *models.Update) {
	if update.Message == nil {
		return
	}

	chatID := update.Message.Chat.ID

	link := strings.TrimSpace(update.Message.Text)
	e := newEvent(update.Message.Chat, update.Message.From, link)

	m, sendErr := SendMessageWith(ctx, b, chatID, "Проверяю ссылку...")

	if sendErr != nil || m == nil {
		if sendErr != nil {
			slog.ErrorContext(ctx, "send message", "error", sendErr, "chatID", chatID)
		}
		return
	}

	msgID := m.ID

	if !validator.IsValidURL(link) {
		EditMessage(ctx, b, chatID, msgID, "Ссылка не валидна 😔")
		e.Domain = ""
		h.failed(e, "validation", "invalid_url")
		return
	}

	if code, ok := instagramPostCode(link); ok {
		h.handlePost(ctx, b, chatID, msgID, link, code, e)
		return
	}

	h.sendItem(ctx, b, chatID, msgID, link, 0, e)
}

// handlePost обрабатывает пост Instagram: один элемент отправляет сразу, из нескольких предлагает выбрать.
func (h *Handler) handlePost(ctx context.Context, b BotClient, chatID int64, msgID int, link, code string, e stats.Event) {
	items, err := h.downloader.List(ctx, link)
	if err != nil {
		EditMessage(ctx, b, chatID, msgID, downloadErrorMessage(err))
		slog.ErrorContext(ctx, "listing media", "error", err, "chatID", chatID)
		h.failed(e, "listing", downloadErrorCode(err))
		return
	}

	if len(items) == 0 {
		EditMessage(ctx, b, chatID, msgID, "В посте нет медиа 😔")
		h.failed(e, "listing", "media_list_error")
		return
	}

	if len(items) == 1 {
		h.sendItem(ctx, b, chatID, msgID, link, 1, e)
		return
	}

	h.sendPicker(ctx, b, chatID, msgID, code, items)
}

// sendItem скачивает элемент поста и отправляет его.
func (h *Handler) sendItem(ctx context.Context, b BotClient, chatID int64, msgID int, link string, index int, e stats.Event) bool {
	res, err := h.downloadByLink(ctx, b, chatID, msgID, link, index)
	if err != nil {
		stage := "download"
		var se *downloader.ScriptError
		if errors.As(err, &se) && se.Stage != "" {
			stage = se.Stage
		}
		h.failed(e, stage, downloadErrorCode(err))
		return false
	}
	if res.Cleanup != nil {
		defer res.Cleanup()
	}
	e.Processing = res.Processing
	return h.sendMedia(ctx, b, chatID, msgID, res.Name, e)
}

// sendAllItems скачивает и отправляет все элементы поста по порядку.
func (h *Handler) sendAllItems(ctx context.Context, b BotClient, chatID int64, msgID int, link string, e stats.Event, count int) {
	var items []downloader.Media
	var err error
	if count == 0 {
		items, err = h.downloader.List(ctx, link)
	} else {
		for i := range count {
			items = append(items, downloader.Media{Index: i + 1})
		}
	}
	if err != nil {
		EditMessage(ctx, b, chatID, msgID, downloadErrorMessage(err))
		slog.ErrorContext(ctx, "listing media", "error", err, "chatID", chatID)
		h.failed(e, "listing", downloadErrorCode(err))
		return
	}

	sent := 0
	for _, item := range items {
		EditMessage(ctx, b, chatID, msgID, fmt.Sprintf("Скачиваю %d из %d...", item.Index, len(items)))
		if ctx.Err() != nil {
			return
		}
		if h.sendItem(ctx, b, chatID, msgID, link, item.Index, e) {
			sent++
		}
	}

	EditMessage(ctx, b, chatID, msgID, fmt.Sprintf("Готово: %d из %d", sent, len(items)))
}

// sendPicker показывает инлайн-кнопки для выбора элемента поста.
func (h *Handler) sendPicker(ctx context.Context, b BotClient, chatID int64, msgID int, code string, items []downloader.Media) {
	const perRow = 5

	buttons := make([]models.InlineKeyboardButton, 0, len(items))
	for _, item := range items {
		buttons = append(buttons, models.InlineKeyboardButton{
			Text:         strconv.Itoa(item.Index),
			CallbackData: fmt.Sprintf("ig:%s:%d", code, item.Index),
		})
	}

	rows := make([][]models.InlineKeyboardButton, 0, (len(buttons)+perRow-1)/perRow+1)
	for row := range slices.Chunk(buttons, perRow) {
		rows = append(rows, row)
	}

	rows = append(rows, []models.InlineKeyboardButton{{
		Text:         "All",
		CallbackData: fmt.Sprintf("ig:%s:all:%d", code, len(items)),
	}})

	EditMessageWithKeyboard(ctx, b, chatID, msgID,
		fmt.Sprintf("В посте %d медиа. Выбери, что отправить:", len(items)),
		&models.InlineKeyboardMarkup{InlineKeyboard: rows})
}

// PickMedia — обработчик выбора элемента поста по инлайн-кнопке.
func (h *Handler) PickMedia(ctx context.Context, b BotClient, update *models.Update) {
	if update.CallbackQuery == nil {
		return
	}

	cq := update.CallbackQuery
	AnswerCallback(ctx, b, cq.ID)

	var chatID int64
	var msgID int
	var chat models.Chat
	switch {
	case cq.Message.Message != nil:
		chat = cq.Message.Message.Chat
		chatID = cq.Message.Message.Chat.ID
		msgID = cq.Message.Message.ID
	case cq.Message.InaccessibleMessage != nil:
		chat = cq.Message.InaccessibleMessage.Chat
		chatID = cq.Message.InaccessibleMessage.Chat.ID
		msgID = cq.Message.InaccessibleMessage.MessageID
	default:
		return
	}

	code, index, all, ok := parsePickData(cq.Data)
	if !ok {
		return
	}

	link := "https://www.instagram.com/p/" + code + "/"

	e := newEvent(chat, &cq.From, link)
	ClearKeyboard(ctx, b, chatID, msgID, "Скачиваю...")

	if all {
		h.sendAllItems(ctx, b, chatID, msgID, link, e, index)
		return
	}

	h.sendItem(ctx, b, chatID, msgID, link, index, e)
}

// Stats — обработчик /stats. Выдаёт отчёт статистики только администраторам.
func (h *Handler) Stats(ctx context.Context, b BotClient, update *models.Update) {
	if update.Message == nil || update.Message.From == nil {
		return
	}

	if !h.isAdmin(update.Message.From.ID) {
		SendMessage(ctx, b, update.Message.Chat.ID, "Access denied.")
		return
	}

	if update.Message.Chat.Type != models.ChatTypePrivate {
		SendMessage(ctx, b, update.Message.Chat.ID, "Запроси отчёт в личном чате с ботом.")
		return
	}
	caption, report := h.stats.Report()
	if report.Len() > 50<<20 {
		SendMessage(ctx, b, update.Message.Chat.ID, "Отчёт превышает лимит Telegram.")
		return
	}
	_, err := b.SendDocument(ctx, &bot.SendDocumentParams{ChatID: update.Message.Chat.ID, Caption: caption, Document: &models.InputFileUpload{Filename: time.Now().UTC().Format("stats_2006-01-02_15-04-05.md"), Data: report}})
	if err != nil {
		slog.ErrorContext(ctx, "Отправка отчёта", "error", err)
		SendMessage(ctx, b, update.Message.Chat.ID, "Не удалось отправить отчёт.")
	}
}

// ResetStats — обработчик /resetstats. Обнуляет статистику (только админы).
func (h *Handler) ResetStats(ctx context.Context, b BotClient, update *models.Update) {
	if update.Message == nil || update.Message.From == nil {
		return
	}

	if !h.isAdmin(update.Message.From.ID) {
		SendMessage(ctx, b, update.Message.Chat.ID, "Access denied.")
		return
	}

	if err := h.stats.Reset(); err != nil {
		slog.ErrorContext(ctx, "resetting stats", "error", err)
		SendMessage(ctx, b, update.Message.Chat.ID, "Не удалось обнулить статистику.")
		return
	}

	SendMessage(ctx, b, update.Message.Chat.ID, "Статистика обнулена.")
}

// isAdmin проверяет, есть ли userID в списке администраторов.
func (h *Handler) isAdmin(userID int64) bool {
	return slices.Contains(h.adminIDs, userID)
}

// extractDomain извлекает домен из URL.
func extractDomain(rawURL string) string {
	parsed, err := url.Parse(rawURL)
	if err != nil {
		return ""
	}
	return strings.TrimPrefix(strings.ToLower(parsed.Hostname()), "www.")
}

func newEvent(chat models.Chat, user *models.User, link string) stats.Event {
	e := stats.Event{Incident: stats.Incident{ChatID: chat.ID, Domain: extractDomain(link), URL: link}, Title: chat.Title, ChatType: string(chat.Type)}
	if user != nil {
		e.Username = user.Username
		e.UserID = user.ID
	}
	return e
}
func (h *Handler) failed(e stats.Event, stage, code string) {
	e.Stage = stage
	e.Code = code
	h.stats.Record(e)
}

// Default — обработчик для обновлений, не подходящих под другие хендлеры.
func (h *Handler) Default(ctx context.Context, b BotClient, update *models.Update) {
	if update.Message == nil {
		return
	}

	SendMessage(ctx, b, update.Message.Chat.ID, "Отправь мне полную ссылку на видео в формате: `https://link.to/your/video`")
}

// downloadByLink запускает скачивание видео (item == 0) или элемента поста.
func (h *Handler) downloadByLink(ctx context.Context, b BotClient, chatID int64, msgID int, link string, item int) (downloader.Result, error) {
	progress := func(info string) {
		EditMessage(ctx, b, chatID, msgID, info)
	}

	res, err := h.downloader.Download(ctx, link, item, progress)

	if err != nil {
		EditMessage(ctx, b, chatID, msgID, downloadErrorMessage(err))
		slog.ErrorContext(ctx, "starting script", "error", err, "chatID", chatID)
	}
	return res, err
}

// downloadErrorMessage возвращает текст ошибки для чата.
func downloadErrorMessage(err error) string {
	var scriptErr *downloader.ScriptError
	if errors.As(err, &scriptErr) && scriptErr.Reason != "" {
		return scriptErr.Reason
	}
	return "Что-то пошло не так"
}

// downloadErrorCode возвращает категорию ошибки для статистики.
func downloadErrorCode(err error) string {
	var scriptErr *downloader.ScriptError
	if errors.As(err, &scriptErr) && scriptErr.Code != "" {
		return scriptErr.Code
	}
	return "download_error"
}

// sendMedia открывает файл, отправляет фото или видео и обновляет статистику.
func (h *Handler) sendMedia(ctx context.Context, b BotClient, chatID int64, msgID int, fileName string, e stats.Event) bool {
	if !filepath.IsLocal(fileName) || (!isImageFile(fileName) && filepath.Ext(fileName) != ".mp4") {
		EditMessage(ctx, b, chatID, msgID, "Не удалось скачать медиа 😢")
		slog.ErrorContext(ctx, "failing download media", "fileName", fileName)
		h.failed(e, "download", "download_error")
		return false
	}

	photo := isImageFile(fileName)
	fn := filepath.Base(fileName)
	kind := "фото"
	if !photo {
		kind = "видео"
	}

	file, err := h.store.Open(fileName)
	if err != nil {
		EditMessage(ctx, b, chatID, msgID, "Не удалось открыть "+kind+" 😢")
		slog.ErrorContext(ctx, "opening file", "error", err, "fileName", fileName)
		h.failed(e, "storage", "open_error")
		return false
	}
	defer file.Close()

	EditMessage(ctx, b, chatID, msgID, "Отправляю...")

	var svErr error
	if photo {
		_, svErr = b.SendPhoto(ctx, &bot.SendPhotoParams{
			ChatID: chatID,
			Photo:  &models.InputFileUpload{Filename: fn, Data: file},
		})
	} else {
		_, svErr = b.SendVideo(ctx, &bot.SendVideoParams{
			ChatID: chatID,
			Video:  &models.InputFileUpload{Filename: fn, Data: file},
		})
	}

	if svErr != nil {
		EditMessage(ctx, b, chatID, msgID, "Не удалось отправить "+kind+" 😢")
		slog.ErrorContext(ctx, "sending media", "error", svErr, "chatID", chatID)
		code := "send_error"
		switch {
		case bot.IsTooManyRequestsError(svErr):
			code = "telegram_rate_limit"
		case errors.Is(svErr, context.DeadlineExceeded):
			code = "telegram_timeout"
		case errors.Is(svErr, bot.ErrorForbidden):
			code = "telegram_forbidden"
		}
		h.failed(e, "upload", code)
		return false
	}

	EditMessage(ctx, b, chatID, msgID, "🎉")

	h.stats.Record(e)

	return true
}

// instagramPostCode возвращает shortcode поста Instagram (/p/ или /tv/).
func instagramPostCode(rawURL string) (string, bool) {
	parsed, err := url.Parse(rawURL)
	if err != nil {
		return "", false
	}

	host := strings.ToLower(parsed.Hostname())
	if host != "instagram.com" && !strings.HasSuffix(host, ".instagram.com") {
		return "", false
	}

	parts := strings.Split(strings.Trim(parsed.Path, "/"), "/")
	for i := 0; i+1 < len(parts); i++ {
		if parts[i] == "p" || parts[i] == "tv" {
			return parts[i+1], validCode.MatchString(parts[i+1])
		}
	}

	return "", false
}

// parsePickData разбирает callback data вида "ig:<shortcode>:<номер>|all".
var validCode = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,50}$`)

func parsePickData(data string) (string, int, bool, bool) {
	parts := strings.Split(data, ":")
	if len(parts) == 4 && parts[0] == "ig" && parts[2] == "all" && validCode.MatchString(parts[1]) {
		n, err := strconv.Atoi(parts[3])
		if err == nil && n > 1 && n <= 20 {
			return parts[1], n, true, true
		}
	}
	if len(parts) != 3 || parts[0] != "ig" || !validCode.MatchString(parts[1]) {
		return "", 0, false, false
	}

	if parts[2] == "all" {
		return parts[1], 0, true, true
	}

	index, err := strconv.Atoi(parts[2])
	if err != nil || index < 1 || index > 20 {
		return "", 0, false, false
	}

	return parts[1], index, false, true
}

// isImageFile проверяет, что файл — картинка.
func isImageFile(name string) bool {
	switch strings.ToLower(filepath.Ext(name)) {
	case ".jpg", ".jpeg", ".png", ".webp":
		return true
	}
	return false
}
