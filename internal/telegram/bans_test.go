package telegram

import (
	"context"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"unicode/utf8"

	"yt_dw/internal/bans"
	"yt_dw/internal/stats"

	"github.com/go-telegram/bot"
	"github.com/go-telegram/bot/models"
)

func newBanTestHandler(t *testing.T) (*Handler, *bans.BanList, *stats.Stats) {
	t.Helper()
	bl, err := bans.New(filepath.Join(t.TempDir(), "bans.json"))
	if err != nil {
		t.Fatal(err)
	}
	st := stats.New(filepath.Join(t.TempDir(), "stats.json"))
	return NewHandler(&mockDownloader{}, &mockFileStore{}, st, bl, []int64{42}), bl, st
}

func TestBanMiddlewareUpdateTypes(t *testing.T) {
	h, bl, st := newBanTestHandler(t)
	for _, id := range []int64{10, 42} {
		if err := bl.BanUser(id); err != nil {
			t.Fatal(err)
		}
	}
	if err := bl.BanChat(-100); err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		name   string
		update *models.Update
		allow  bool
	}{
		{"no sender", &models.Update{Message: &models.Message{Chat: models.Chat{ID: -100}}}, false},
		{"channel post", &models.Update{ChannelPost: &models.Message{Chat: models.Chat{ID: -100}}}, false},
		{"callback user without message", &models.Update{CallbackQuery: &models.CallbackQuery{From: models.User{ID: 10}}}, false},
		{"callback chat", &models.Update{CallbackQuery: &models.CallbackQuery{
			From: models.User{ID: 11}, Message: models.MaybeInaccessibleMessage{Message: &models.Message{Chat: models.Chat{ID: -100}}},
		}}, false},
		{"inaccessible callback", &models.Update{CallbackQuery: &models.CallbackQuery{
			From: models.User{ID: 11}, Message: models.MaybeInaccessibleMessage{InaccessibleMessage: &models.InaccessibleMessage{Chat: models.Chat{ID: -100}}},
		}}, false},
		{"admin bypass both bans", &models.Update{Message: &models.Message{From: &models.User{ID: 42}, Chat: models.Chat{ID: -100}}}, true},
		{"allowed callback", &models.Update{CallbackQuery: &models.CallbackQuery{From: models.User{ID: 11}}}, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			called := false
			h.BanMiddleware(func(context.Context, *bot.Bot, *models.Update) { called = true })(context.Background(), nil, tt.update)
			if called != tt.allow {
				t.Errorf("handler called = %v, want %v", called, tt.allow)
			}
		})
	}
	if st.TotalProcessed != 0 || st.NewChats != 0 {
		t.Fatal("middleware must not update statistics")
	}
}

func TestBanCommands(t *testing.T) {
	tests := []struct {
		name string
		text string
		user int64
		call func(*Handler, context.Context, BotClient, *models.Update)
		want string
	}{
		{"deny", "/banuser 10", 11, (*Handler).BanUser, "Access denied."},
		{"missing user", "/banuser", 42, (*Handler).BanUser, "Формат: /banuser <user_id>."},
		{"invalid user", "/banuser -1", 42, (*Handler).BanUser, "Укажи числовой user ID."},
		{"overflow", "/banuser 999999999999999999999", 42, (*Handler).BanUser, "Укажи числовой user ID."},
		{"protect admin", "/banuser 42", 42, (*Handler).BanUser, "Нельзя заблокировать администратора."},
		{"mention", "/banuser@yt_bot 10", 42, (*Handler).BanUser, "Пользователь заблокирован: 10."},
		{"chat", "/banchat -100123", 42, (*Handler).BanChat, "Чат заблокирован: -100123."},
		{"zero chat", "/banchat 0", 42, (*Handler).BanChat, "Укажи числовой chat ID."},
		{"empty list", "/banlist", 42, (*Handler).BanList, "Список блокировок пуст."},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h, bl, st := newBanTestHandler(t)
			var messages []string
			b := &mockBot{sendMessageFn: func(ctx context.Context, p *bot.SendMessageParams) (*models.Message, error) {
				messages = append(messages, p.Text)
				return &models.Message{}, nil
			}}
			tt.call(h, context.Background(), b, &models.Update{Message: &models.Message{Text: tt.text, From: &models.User{ID: tt.user}, Chat: models.Chat{ID: 42}}})
			if !reflect.DeepEqual(messages, []string{tt.want}) {
				t.Errorf("messages = %v, want %q", messages, tt.want)
			}
			if bl.IsUserBanned(42) {
				t.Error("administrator was banned")
			}
			if st.TotalProcessed != 0 {
				t.Error("admin commands must not update download stats")
			}
		})
	}
}

func TestUnbanAndResetIndependence(t *testing.T) {
	h, bl, st := newBanTestHandler(t)
	if err := bl.BanUser(10); err != nil {
		t.Fatal(err)
	}
	if err := bl.BanChat(-100); err != nil {
		t.Fatal(err)
	}
	if err := st.Reset(); err != nil {
		t.Fatal(err)
	}
	if !bl.IsUserBanned(10) || !bl.IsChatBanned(-100) {
		t.Fatal("stats reset affected bans")
	}
	for _, call := range []struct {
		text    string
		handler func(context.Context, BotClient, *models.Update)
	}{
		{"/unbanuser 10", h.UnbanUser},
		{"/unbanchat -100", h.UnbanChat},
	} {
		call.handler(context.Background(), &mockBot{}, &models.Update{Message: &models.Message{Text: call.text, From: &models.User{ID: 42}, Chat: models.Chat{ID: 42}}})
	}
	if bl.IsUserBanned(10) || bl.IsChatBanned(-100) {
		t.Fatal("unban commands did not remove bans")
	}
}

func TestBanListChunks(t *testing.T) {
	var messages []string
	b := &mockBot{sendMessageFn: func(ctx context.Context, p *bot.SendMessageParams) (*models.Message, error) {
		messages = append(messages, p.Text)
		return &models.Message{}, nil
	}}
	text := strings.Repeat("1234567890\n", 1000)
	sendTextChunks(context.Background(), b, 42, strings.TrimSpace(text))
	if len(messages) < 2 {
		t.Fatal("expected multiple messages")
	}
	for _, msg := range messages {
		if len(msg) > 4096 || !utf8.ValidString(msg) {
			t.Fatal("invalid message chunk")
		}
	}
	if strings.Join(messages, "\n") != strings.TrimSpace(text) {
		t.Fatal("chunking lost list entries")
	}
}
