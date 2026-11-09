package telegram

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"path/filepath"
	"strconv"
	"strings"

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

// BanMiddleware молча блокирует пользователей и чаты из BanList.
// Администраторы всегда проходят проверку, чтобы снять блокировку.
func (h *Handler) BanMiddleware(next bot.HandlerFunc) bot.HandlerFunc {
	return func(ctx context.Context, b *bot.Bot, update *models.Update) {
		userID, chatID, hasIdentity := updateIdentity(update)
		if hasIdentity && h.isAdmin(userID) {
			next(ctx, b, update)
			return
		}
		if h.bans != nil && hasIdentity {
			if (userID != 0 && h.bans.IsUserBanned(userID)) || h.bans.IsChatBanned(chatID) {
				return
			}
		}
		next(ctx, b, update)
	}
}

func updateIdentity(update *models.Update) (userID, chatID int64, ok bool) {
	if update == nil {
		return 0, 0, false
	}
	if update.Message != nil {
		chatID = update.Message.Chat.ID
		if update.Message.From != nil {
			userID = update.Message.From.ID
		}
		return userID, chatID, userID != 0 || chatID != 0
	}
	if update.CallbackQuery != nil {
		userID = update.CallbackQuery.From.ID
		if update.CallbackQuery.Message.Message != nil {
			chatID = update.CallbackQuery.Message.Message.Chat.ID
		} else if update.CallbackQuery.Message.InaccessibleMessage != nil {
			chatID = update.CallbackQuery.Message.InaccessibleMessage.Chat.ID
		}
		return userID, chatID, userID != 0 || chatID != 0
	}
	if update.ChannelPost != nil {
		return 0, update.ChannelPost.Chat.ID, update.ChannelPost.Chat.ID != 0
	}
	return 0, 0, false
}

// Start — обработчик /start. Отвечает приветствием и считает новый чат.
func (h *Handler) Start(ctx context.Context, b BotClient, update *models.Update) {
	if update.Message == nil {
		return
	}

	h.stats.IncrementNewChats()
	SendMessage(ctx, b, update.Message.Chat.ID, "Стартуем 🚀")
}

// Link — обработчик ссылок. Валидирует, скачивает, отправляет видео, собирает статистику.
func (h *Handler) Link(ctx context.Context, b BotClient, update *models.Update) {
	if update.Message == nil {
		return
	}

	chatID := update.Message.Chat.ID

	h.stats.TrackChat(chatID, senderUsername(update))

	m, sendErr := SendMessageWith(ctx, b, chatID, "Проверяю ссылку...")

	if sendErr != nil || m == nil {
		if sendErr != nil {
			slog.ErrorContext(ctx, "send message", "error", sendErr, "chatID", chatID)
		}
		return
	}

	link := update.Message.Text
	msgID := m.ID

	domain := extractDomain(link)

	if !validator.IsValidURL(link) {
		EditMessage(ctx, b, chatID, msgID, "Ссылка не валидна 😔")
		slog.ErrorContext(ctx, "link validation failed", "link", link, "chatID", chatID)
		h.stats.IncrementFailed(chatID, "invalid_url")
		return
	}

	if code, ok := instagramPostCode(link); ok {
		h.handlePost(ctx, b, chatID, msgID, link, code, domain)
		return
	}

	fileName, dlErr := h.downloadByLink(ctx, b, chatID, msgID, link, 0)
	if dlErr != nil {
		h.stats.IncrementFailed(chatID, downloadErrorCode(dlErr))
		return
	}
	if fileName == "" {
		h.stats.IncrementFailed(chatID, "download_error")
		return
	}

	h.sendMedia(ctx, b, chatID, msgID, fileName, domain)
}

// handlePost обрабатывает пост Instagram: один элемент отправляет сразу, из нескольких предлагает выбрать.
func (h *Handler) handlePost(ctx context.Context, b BotClient, chatID int64, msgID int, link, code, domain string) {
	items, err := h.downloader.List(ctx, link)
	if err != nil {
		EditMessage(ctx, b, chatID, msgID, downloadErrorMessage(err))
		slog.ErrorContext(ctx, "listing media", "error", err, "chatID", chatID)
		h.stats.IncrementFailed(chatID, downloadErrorCode(err))
		return
	}

	if len(items) == 0 {
		EditMessage(ctx, b, chatID, msgID, "В посте нет медиа 😔")
		h.stats.IncrementFailed(chatID, "media_list_error")
		return
	}

	if len(items) == 1 {
		h.sendItem(ctx, b, chatID, msgID, link, 1, domain)
		return
	}

	h.sendPicker(ctx, b, chatID, msgID, code, items)
}

// sendItem скачивает элемент поста и отправляет его.
func (h *Handler) sendItem(ctx context.Context, b BotClient, chatID int64, msgID int, link string, index int, domain string) bool {
	fileName, err := h.downloadByLink(ctx, b, chatID, msgID, link, index)
	if err != nil {
		h.stats.IncrementFailed(chatID, downloadErrorCode(err))
		return false
	}
	if fileName == "" {
		h.stats.IncrementFailed(chatID, "download_error")
		return false
	}

	return h.sendMedia(ctx, b, chatID, msgID, fileName, domain)
}

// sendAllItems скачивает и отправляет все элементы поста по порядку.
func (h *Handler) sendAllItems(ctx context.Context, b BotClient, chatID int64, msgID int, link, domain string) {
	items, err := h.downloader.List(ctx, link)
	if err != nil {
		EditMessage(ctx, b, chatID, msgID, downloadErrorMessage(err))
		slog.ErrorContext(ctx, "listing media", "error", err, "chatID", chatID)
		h.stats.IncrementFailed(chatID, downloadErrorCode(err))
		return
	}

	sent := 0
	for _, item := range items {
		EditMessage(ctx, b, chatID, msgID, fmt.Sprintf("Скачиваю %d из %d...", item.Index, len(items)))
		if h.sendItem(ctx, b, chatID, msgID, link, item.Index, domain) {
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
	for len(buttons) > 0 {
		n := perRow
		if len(buttons) < n {
			n = len(buttons)
		}
		rows = append(rows, buttons[:n])
		buttons = buttons[n:]
	}

	rows = append(rows, []models.InlineKeyboardButton{{
		Text:         "All",
		CallbackData: fmt.Sprintf("ig:%s:all", code),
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
	switch {
	case cq.Message.Message != nil:
		chatID = cq.Message.Message.Chat.ID
		msgID = cq.Message.Message.ID
	case cq.Message.InaccessibleMessage != nil:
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

	h.stats.TrackChat(chatID, cq.From.Username)
	ClearKeyboard(ctx, b, chatID, msgID, "Скачиваю...")

	if all {
		h.sendAllItems(ctx, b, chatID, msgID, link, extractDomain(link))
		return
	}

	h.sendItem(ctx, b, chatID, msgID, link, index, extractDomain(link))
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

	report := h.stats.Report()
	SendMessage(ctx, b, update.Message.Chat.ID, report)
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
		SendMessage(ctx, b, update.Message.Chat.ID, "Статистика обнулена, но сохранить не удалось.")
		return
	}

	SendMessage(ctx, b, update.Message.Chat.ID, "Статистика обнулена.")
}

// BanUser блокирует пользователя по команде /banuser.
func (h *Handler) BanUser(ctx context.Context, b BotClient, update *models.Update) {
	args, ok := h.adminCommand(ctx, b, update)
	if !ok {
		return
	}
	if len(args) != 1 {
		SendMessage(ctx, b, update.Message.Chat.ID, "Формат: /banuser <user_id>.")
		return
	}

	userID, err := strconv.ParseInt(args[0], 10, 64)
	if err != nil || userID <= 0 {
		SendMessage(ctx, b, update.Message.Chat.ID, "Укажи числовой user ID.")
		return
	}
	if h.isAdmin(userID) {
		SendMessage(ctx, b, update.Message.Chat.ID, "Нельзя заблокировать администратора.")
		return
	}

	alreadyBanned := h.bans.IsUserBanned(userID)
	if err := h.bans.BanUser(userID); err != nil {
		slog.ErrorContext(ctx, "banning user", "error", err, "userID", userID)
		SendMessage(ctx, b, update.Message.Chat.ID, "Пользователь заблокирован в памяти, но сохранить блокировку не удалось.")
		return
	}
	if alreadyBanned {
		SendMessage(ctx, b, update.Message.Chat.ID, "Пользователь уже заблокирован.")
		return
	}
	SendMessage(ctx, b, update.Message.Chat.ID, fmt.Sprintf("Пользователь заблокирован: %d.", userID))
}

// UnbanUser разблокирует пользователя по команде /unbanuser.
func (h *Handler) UnbanUser(ctx context.Context, b BotClient, update *models.Update) {
	args, ok := h.adminCommand(ctx, b, update)
	if !ok {
		return
	}
	if len(args) != 1 {
		SendMessage(ctx, b, update.Message.Chat.ID, "Формат: /unbanuser <user_id>.")
		return
	}

	userID, err := strconv.ParseInt(args[0], 10, 64)
	if err != nil || userID <= 0 {
		SendMessage(ctx, b, update.Message.Chat.ID, "Укажи числовой user ID.")
		return
	}
	wasBanned := h.bans.IsUserBanned(userID)
	if err := h.bans.UnbanUser(userID); err != nil {
		slog.ErrorContext(ctx, "unbanning user", "error", err, "userID", userID)
		SendMessage(ctx, b, update.Message.Chat.ID, "Пользователь разблокирован в памяти, но сохранить изменение не удалось.")
		return
	}
	if !wasBanned {
		SendMessage(ctx, b, update.Message.Chat.ID, "Пользователь не был заблокирован.")
		return
	}
	SendMessage(ctx, b, update.Message.Chat.ID, fmt.Sprintf("Пользователь разблокирован: %d.", userID))
}

// BanChat блокирует чат по команде /banchat.
func (h *Handler) BanChat(ctx context.Context, b BotClient, update *models.Update) {
	args, ok := h.adminCommand(ctx, b, update)
	if !ok {
		return
	}
	if len(args) != 1 {
		SendMessage(ctx, b, update.Message.Chat.ID, "Формат: /banchat <chat_id>.")
		return
	}

	chatID, err := strconv.ParseInt(args[0], 10, 64)
	if err != nil || chatID == 0 {
		SendMessage(ctx, b, update.Message.Chat.ID, "Укажи числовой chat ID.")
		return
	}
	alreadyBanned := h.bans.IsChatBanned(chatID)
	if err := h.bans.BanChat(chatID); err != nil {
		slog.ErrorContext(ctx, "banning chat", "error", err, "chatID", chatID)
		SendMessage(ctx, b, update.Message.Chat.ID, "Чат заблокирован в памяти, но сохранить блокировку не удалось.")
		return
	}
	if alreadyBanned {
		SendMessage(ctx, b, update.Message.Chat.ID, "Чат уже заблокирован.")
		return
	}
	SendMessage(ctx, b, update.Message.Chat.ID, fmt.Sprintf("Чат заблокирован: %d.", chatID))
}

// UnbanChat разблокирует чат по команде /unbanchat.
func (h *Handler) UnbanChat(ctx context.Context, b BotClient, update *models.Update) {
	args, ok := h.adminCommand(ctx, b, update)
	if !ok {
		return
	}
	if len(args) != 1 {
		SendMessage(ctx, b, update.Message.Chat.ID, "Формат: /unbanchat <chat_id>.")
		return
	}

	chatID, err := strconv.ParseInt(args[0], 10, 64)
	if err != nil || chatID == 0 {
		SendMessage(ctx, b, update.Message.Chat.ID, "Укажи числовой chat ID.")
		return
	}
	wasBanned := h.bans.IsChatBanned(chatID)
	if err := h.bans.UnbanChat(chatID); err != nil {
		slog.ErrorContext(ctx, "unbanning chat", "error", err, "chatID", chatID)
		SendMessage(ctx, b, update.Message.Chat.ID, "Чат разблокирован в памяти, но сохранить изменение не удалось.")
		return
	}
	if !wasBanned {
		SendMessage(ctx, b, update.Message.Chat.ID, "Чат не был заблокирован.")
		return
	}
	SendMessage(ctx, b, update.Message.Chat.ID, fmt.Sprintf("Чат разблокирован: %d.", chatID))
}

// BanList показывает списки заблокированных пользователей и чатов.
func (h *Handler) BanList(ctx context.Context, b BotClient, update *models.Update) {
	args, ok := h.adminCommand(ctx, b, update)
	if !ok {
		return
	}
	if len(args) != 0 {
		SendMessage(ctx, b, update.Message.Chat.ID, "Формат: /banlist.")
		return
	}
	users := h.bans.Users()
	chats := h.bans.Chats()
	if len(users) == 0 && len(chats) == 0 {
		SendMessage(ctx, b, update.Message.Chat.ID, "Список блокировок пуст.")
		return
	}

	var text strings.Builder
	text.WriteString("Заблокированные пользователи:\n")
	if len(users) == 0 {
		text.WriteString("нет\n")
	} else {
		for _, id := range users {
			text.WriteString(fmt.Sprintf("%d\n", id))
		}
	}

	text.WriteString("\nЗаблокированные чаты:\n")
	if len(chats) == 0 {
		text.WriteString("нет\n")
	} else {
		for _, id := range chats {
			text.WriteString(fmt.Sprintf("%d\n", id))
		}
	}

	sendTextChunks(ctx, b, update.Message.Chat.ID, strings.TrimSpace(text.String()))
}

func (h *Handler) adminCommand(ctx context.Context, b BotClient, update *models.Update) ([]string, bool) {
	if update.Message == nil || update.Message.From == nil {
		return nil, false
	}
	if !h.isAdmin(update.Message.From.ID) {
		SendMessage(ctx, b, update.Message.Chat.ID, "Access denied.")
		return nil, false
	}
	if h.bans == nil {
		SendMessage(ctx, b, update.Message.Chat.ID, "Список блокировок недоступен.")
		return nil, false
	}
	return commandArgs(update.Message.Text), true
}

func commandArgs(text string) []string {
	parts := strings.Fields(text)
	if len(parts) <= 1 {
		return nil
	}
	return parts[1:]
}

func sendTextChunks(ctx context.Context, b BotClient, chatID int64, text string) {
	const maxMessageLength = 4096
	for len(text) > maxMessageLength {
		cut := strings.LastIndexByte(text[:maxMessageLength], '\n')
		if cut <= 0 {
			cut = maxMessageLength
		}
		SendMessage(ctx, b, chatID, text[:cut])
		text = strings.TrimLeft(text[cut:], "\n")
	}
	if text != "" {
		SendMessage(ctx, b, chatID, text)
	}
}

// isAdmin проверяет, есть ли userID в списке администраторов.
func (h *Handler) isAdmin(userID int64) bool {
	for _, id := range h.adminIDs {
		if id == userID {
			return true
		}
	}
	return false
}

// extractDomain извлекает домен из URL.
func extractDomain(rawURL string) string {
	parsed, err := url.Parse(rawURL)
	if err != nil {
		return ""
	}
	return parsed.Hostname()
}

// senderUsername возвращает username отправителя или пустую строку.
func senderUsername(update *models.Update) string {
	if update.Message == nil || update.Message.From == nil {
		return ""
	}
	return update.Message.From.Username
}

// Default — обработчик для обновлений, не подходящих под другие хендлеры.
func (h *Handler) Default(ctx context.Context, b BotClient, update *models.Update) {
	if update.Message == nil {
		return
	}

	SendMessage(ctx, b, update.Message.Chat.ID, "Отправь мне полную ссылку на видео в формате: `https://link.to/your/video`")
}

// downloadByLink запускает скачивание видео (item == 0) или элемента поста.
func (h *Handler) downloadByLink(ctx context.Context, b BotClient, chatID int64, msgID int, link string, item int) (string, error) {
	progress := func(info string) {
		EditMessage(ctx, b, chatID, msgID, info)
	}

	var (
		fileName string
		err      error
	)
	if item > 0 {
		fileName, err = h.downloader.DownloadItem(ctx, link, item, progress)
	} else {
		fileName, err = h.downloader.Download(ctx, link, progress)
	}

	if err != nil {
		EditMessage(ctx, b, chatID, msgID, downloadErrorMessage(err))
		slog.ErrorContext(ctx, "starting script", "error", err, "chatID", chatID)
		return "", err
	}

	return fileName, nil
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
func (h *Handler) sendMedia(ctx context.Context, b BotClient, chatID int64, msgID int, fileName, domain string) bool {
	if fileName == "" || strings.HasSuffix(fileName, ".part") {
		EditMessage(ctx, b, chatID, msgID, "Не удалось скачать медиа 😢")
		slog.ErrorContext(ctx, "failing download media", "fileName", fileName)
		h.stats.IncrementFailed(chatID, "download_error")
		return false
	}

	photo := isImageFile(fileName)
	fn := fileName
	kind := "фото"
	if !photo {
		fn = strings.Split(fileName, ".")[0] + ".mp4"
		kind = "видео"
	}

	file, err := h.store.Open(fn)
	if err != nil {
		EditMessage(ctx, b, chatID, msgID, "Не удалось открыть "+kind+" 😢")
		slog.ErrorContext(ctx, "opening file", "error", err, "fileName", fileName)
		h.stats.IncrementFailed(chatID, "open_error")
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
		h.stats.IncrementFailed(chatID, "send_error")
		return false
	}

	EditMessage(ctx, b, chatID, msgID, "🎉")

	h.stats.IncrementSuccess(chatID, domain)

	if err := h.store.Remove(fn); err != nil {
		slog.ErrorContext(ctx, "removing file", "error", err, "fileName", fn)
	}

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
			return parts[i+1], true
		}
	}

	return "", false
}

// parsePickData разбирает callback data вида "ig:<shortcode>:<номер>|all".
func parsePickData(data string) (string, int, bool, bool) {
	parts := strings.Split(data, ":")
	if len(parts) != 3 || parts[0] != "ig" {
		return "", 0, false, false
	}

	if parts[2] == "all" {
		return parts[1], 0, true, true
	}

	index, err := strconv.Atoi(parts[2])
	if err != nil || index < 1 {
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
