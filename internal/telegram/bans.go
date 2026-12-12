package telegram

import (
	"context"
	"fmt"
	"log/slog"
	"strconv"
	"strings"

	"github.com/go-telegram/bot"
	"github.com/go-telegram/bot/models"
)

// BanMiddleware молча отсекает заблокированные запросы, кроме запросов администраторов.
func (h *Handler) BanMiddleware(next bot.HandlerFunc) bot.HandlerFunc {
	return func(ctx context.Context, b *bot.Bot, update *models.Update) {
		userID, chatID := updateIdentity(update)
		if h.bans != nil && !(userID != 0 && h.isAdmin(userID)) &&
			(h.bans.IsUserBanned(userID) || h.bans.IsChatBanned(chatID)) {
			return
		}
		next(ctx, b, update)
	}
}

func updateIdentity(update *models.Update) (userID, chatID int64) {
	if update == nil {
		return 0, 0
	}
	if m := update.Message; m != nil {
		if m.From != nil {
			userID = m.From.ID
		}
		return userID, m.Chat.ID
	}
	if q := update.CallbackQuery; q != nil {
		if m := q.Message.Message; m != nil {
			chatID = m.Chat.ID
		} else if m := q.Message.InaccessibleMessage; m != nil {
			chatID = m.Chat.ID
		}
		return q.From.ID, chatID
	}
	if m := update.ChannelPost; m != nil {
		return 0, m.Chat.ID
	}
	return 0, 0
}

// RegisterBanCommands регистрирует команды блокировки с проверкой адресата.
func (h *Handler) RegisterBanCommands(b *bot.Bot, username string) {
	b.RegisterHandlerMatchFunc(func(update *models.Update) bool {
		return update.Message != nil && banCommandName(strings.Fields(update.Message.Text), username) != ""
	}, func(ctx context.Context, b *bot.Bot, update *models.Update) {
		args := strings.Fields(update.Message.Text)
		h.banCommand(ctx, b, update.Message, banCommandName(args, username), args[1:])
	})
}

func banCommandName(fields []string, username string) string {
	if len(fields) == 0 {
		return ""
	}
	name, target, addressed := strings.Cut(fields[0], "@")
	if addressed && (username == "" || !strings.EqualFold(target, username)) {
		return ""
	}
	switch name {
	case "/banuser", "/unbanuser", "/banchat", "/unbanchat", "/banlist":
		return name
	}
	return ""
}

func (h *Handler) banCommand(ctx context.Context, b BotClient, m *models.Message, name string, args []string) {
	if m.From == nil || name == "" {
		return
	}
	reply := func(text string) { SendMessage(ctx, b, m.Chat.ID, text) }
	if !h.isAdmin(m.From.ID) {
		reply("Access denied.")
		return
	}
	if name == "/banlist" {
		if len(args) != 0 {
			reply("Формат: /banlist.")
			return
		}
		h.sendBanList(ctx, b, m.Chat.ID)
		return
	}
	user := name == "/banuser" || name == "/unbanuser"
	block := name == "/banuser" || name == "/banchat"
	target, label := "chat", "Чат"
	if user {
		target, label = "user", "Пользователь"
	}
	if len(args) != 1 {
		reply(fmt.Sprintf("Формат: %s <%s_id>.", name, target))
		return
	}
	id, err := strconv.ParseInt(args[0], 10, 64)
	if err != nil || id == 0 || (user && id < 0) {
		reply(fmt.Sprintf("Укажи числовой %s ID.", target))
		return
	}
	if user && block && h.isAdmin(id) {
		reply("Нельзя заблокировать администратора.")
		return
	}
	var wasBlocked bool
	switch name {
	case "/banuser":
		wasBlocked = h.bans.IsUserBanned(id)
		err = h.bans.BanUser(id)
	case "/unbanuser":
		wasBlocked = h.bans.IsUserBanned(id)
		err = h.bans.UnbanUser(id)
	case "/banchat":
		wasBlocked = h.bans.IsChatBanned(id)
		err = h.bans.BanChat(id)
	case "/unbanchat":
		wasBlocked = h.bans.IsChatBanned(id)
		err = h.bans.UnbanChat(id)
	}
	if err != nil {
		slog.ErrorContext(ctx, "изменение списка блокировок", "command", name, "id", id, "error", err)
		reply("Не удалось сохранить изменения. Список блокировок не изменён.")
		return
	}
	switch {
	case block && wasBlocked:
		reply(label + " уже заблокирован.")
	case block:
		reply(fmt.Sprintf("%s заблокирован: %d.", label, id))
	case !wasBlocked:
		reply(label + " не был заблокирован.")
	default:
		reply(fmt.Sprintf("%s разблокирован: %d.", label, id))
	}
}

func (h *Handler) sendBanList(ctx context.Context, b BotClient, chatID int64) {
	users, chats := h.bans.Users(), h.bans.Chats()
	if len(users) == 0 && len(chats) == 0 {
		SendMessage(ctx, b, chatID, "Список блокировок пуст.")
		return
	}
	var text strings.Builder
	for _, section := range []struct {
		title string
		ids   []int64
	}{{"Заблокированные пользователи:", users}, {"\nЗаблокированные чаты:", chats}} {
		fmt.Fprintln(&text, section.title)
		if len(section.ids) == 0 {
			text.WriteString("нет\n")
		}
		for _, id := range section.ids {
			fmt.Fprintln(&text, id)
		}
	}
	sendTextChunks(ctx, b, chatID, strings.TrimSpace(text.String()))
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
