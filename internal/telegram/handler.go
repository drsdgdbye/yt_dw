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
	SourceReport func() string
	choices      *selections
	albums       chan struct{}
	downloader   downloader.Downloader
	store        filestore.FileStore
	stats        *stats.Stats
	bans         *bans.BanList
	adminIDs     []int64
}

// NewHandler создаёт Handler с переданными зависимостями.
func NewHandler(d downloader.Downloader, s filestore.FileStore, st *stats.Stats, bl *bans.BanList, adminIDs []int64) *Handler {
	return &Handler{downloader: d, store: s, stats: st, bans: bl, adminIDs: adminIDs, albums: make(chan struct{}, 2), choices: newSelections()}
}

// Start — обработчик /start. Отвечает приветствием и считает новый чат.
func (h *Handler) Start(ctx context.Context, b BotClient, update *models.Update) {
	if update.Message == nil {
		return
	}

	h.stats.Start()
	SendMessage(ctx, b, update.Message.Chat.ID, "Let's go! Send me a video link. 🚀")
}

// Link — обработчик ссылок. Валидирует, скачивает, отправляет видео, собирает статистику.
func (h *Handler) Link(ctx context.Context, b BotClient, update *models.Update) {
	if update.Message == nil {
		return
	}

	chatID := update.Message.Chat.ID

	link := strings.TrimSpace(update.Message.Text)
	e := newEvent(update.Message.Chat, update.Message.From, link)

	m, sendErr := SendMessageWith(ctx, b, chatID, "Checking the link...")

	if sendErr != nil || m == nil {
		if sendErr != nil {
			slog.ErrorContext(ctx, "send message", "error", sendErr, "chatID", chatID)
		}
		return
	}

	msgID := m.ID

	if !validator.IsValidURL(link) {
		EditMessage(ctx, b, chatID, msgID, "Invalid link. Please send a full HTTPS URL. 😔")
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
		h.failed(e, "listing", downloadErrorCode(err))
		return
	}

	if len(items) == 0 {
		EditMessage(ctx, b, chatID, msgID, "No photos or videos found in this post. 😔")
		h.failed(e, "listing", "media_list_error")
		return
	}

	if len(items) == 1 {
		h.sendItem(downloader.WithMode(ctx, items[0].Mode), b, chatID, msgID, link, 1, e)
		return
	}

	h.choices.remember(e, msgID, code, len(items), items[0].Mode)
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
	e.Reason = res.Reason
	return h.sendMedia(ctx, b, chatID, msgID, res.Name, e)
}

// sendPicker показывает инлайн-кнопки для выбора элемента поста.
func (h *Handler) sendPicker(ctx context.Context, b BotClient, chatID int64, msgID int, code string, items []downloader.Media) {
	const perRow = 5

	buttons := make([]models.InlineKeyboardButton, 0, len(items))
	for _, item := range items {
		icon := "🎬 "
		if item.Kind == "photo" {
			icon = "🖼 "
		}
		buttons = append(buttons, models.InlineKeyboardButton{
			Text:         icon + strconv.Itoa(item.Index),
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

	hint := "Send the numbers"
	if chatID < 0 {
		hint = "Reply to this message with the numbers"
	}
	EditMessageWithKeyboard(ctx, b, chatID, msgID,
		fmt.Sprintf("This post has %d items. Tap a button or select several items within 10 minutes.\n%s separated by spaces (e.g. 1 2), or type All.", len(items), hint),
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
	mode, ok := h.choices.button(e, msgID, code)
	if !ok {
		return
	}
	ctx = downloader.WithMode(ctx, mode)
	if all {
		if index == 0 {
			items, err := h.downloader.List(ctx, link)
			if err != nil {
				EditMessage(ctx, b, chatID, msgID, downloadErrorMessage(err))
				h.failed(e, "listing", downloadErrorCode(err))
				return
			}
			index = len(items)
			if index > 0 {
				ctx = downloader.WithMode(ctx, items[0].Mode)
			}
		}
		h.sendSelection(ctx, b, msgID, e, allIndices(index))
		return
	}
	h.sendSelection(ctx, b, msgID, e, []int{index})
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
		SendMessage(ctx, b, update.Message.Chat.ID, "Send /stats in a private chat with me to get the report.")
		return
	}
	caption, report := h.stats.Report()
	if h.SourceReport != nil {
		report.WriteString(h.SourceReport())
	}
	if report.Len() > 50<<20 {
		SendMessage(ctx, b, update.Message.Chat.ID, "The report exceeds Telegram's file size limit.")
		return
	}
	_, err := b.SendDocument(ctx, &bot.SendDocumentParams{ChatID: update.Message.Chat.ID, Caption: caption, Document: &models.InputFileUpload{Filename: time.Now().UTC().Format("stats_2006-01-02_15-04-05.md"), Data: report}})
	if err != nil {
		slog.ErrorContext(ctx, "Отправка отчёта", "error", err)
		SendMessage(ctx, b, update.Message.Chat.ID, "Couldn't send the report.")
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
		SendMessage(ctx, b, update.Message.Chat.ID, "Couldn't reset the statistics.")
		return
	}

	SendMessage(ctx, b, update.Message.Chat.ID, "Statistics reset.")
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

	if !h.pickText(ctx, b, update.Message) {
		SendMessage(ctx, b, update.Message.Chat.ID, "Send me a full video link, like https://link.to/your/video")
	}
}

// downloadByLink запускает скачивание видео (item == 0) или элемента поста.
func (h *Handler) downloadByLink(ctx context.Context, b BotClient, chatID int64, msgID int, link string, item int) (downloader.Result, error) {
	progress := func(info string) {
		EditMessage(ctx, b, chatID, msgID, info)
	}

	res, err := h.downloader.Download(ctx, link, item, progress)

	if err != nil {
		EditMessage(ctx, b, chatID, msgID, downloadErrorMessage(err))
	}
	return res, err
}

// downloadErrorMessage возвращает текст ошибки для чата.
func downloadErrorMessage(err error) string {
	var scriptErr *downloader.ScriptError
	if errors.As(err, &scriptErr) && scriptErr.Reason != "" {
		return scriptErr.Reason
	}
	return "Something went wrong."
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
		EditMessage(ctx, b, chatID, msgID, "Couldn't download the media. 😢")
		slog.ErrorContext(ctx, "failing download media", "fileName", fileName)
		h.failed(e, "download", "download_error")
		return false
	}

	photo := isImageFile(fileName)
	fn := filepath.Base(fileName)
	kind := "photo"
	if !photo {
		kind = "video"
	}

	file, err := h.store.Open(fileName)
	if err != nil {
		EditMessage(ctx, b, chatID, msgID, "Couldn't open the "+kind+". 😢")
		slog.ErrorContext(ctx, "opening file", "error", err, "fileName", fileName)
		h.failed(e, "storage", "open_error")
		return false
	}
	defer file.Close()

	EditMessage(ctx, b, chatID, msgID, "Sending...")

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
		EditMessage(ctx, b, chatID, msgID, "Couldn't send the "+kind+". 😢")
		slog.ErrorContext(ctx, "sending media", "error", svErr, "chatID", chatID)
		h.failed(e, "upload", uploadCode(svErr, "send_error"))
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
