package telegram

import (
	"context"
	"io"
	"net/http"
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
	if st.Success+st.Failed != 0 || st.Starts != 0 {
		t.Fatal("middleware must not update statistics")
	}
}

func TestBanCommands(t *testing.T) {
	tests := []struct {
		name string
		text string
		user int64
		want string
	}{
		{"deny", "/banuser 10", 11, "Access denied."},
		{"missing user", "/banuser", 42, "Формат: /banuser <user_id>."},
		{"invalid user", "/banuser -1", 42, "Укажи числовой user ID."},
		{"overflow", "/banuser 999999999999999999999", 42, "Укажи числовой user ID."},
		{"protect admin", "/banuser 42", 42, "Нельзя заблокировать администратора."},
		{"mention", "/banuser@yt_bot 10", 42, "Пользователь заблокирован: 10."},
		{"chat", "/banchat -100123", 42, "Чат заблокирован: -100123."},
		{"zero chat", "/banchat 0", 42, "Укажи числовой chat ID."},
		{"empty list", "/banlist", 42, "Список блокировок пуст."},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h, bl, st := newBanTestHandler(t)
			var messages []string
			b := &mockBot{sendMessageFn: func(ctx context.Context, p *bot.SendMessageParams) (*models.Message, error) {
				messages = append(messages, p.Text)
				return &models.Message{}, nil
			}}
			args := strings.Fields(tt.text)
			h.banCommand(context.Background(), b, &models.Message{From: &models.User{ID: tt.user}, Chat: models.Chat{ID: 42}}, banCommandName(args, "yt_bot"), args[1:])
			if !reflect.DeepEqual(messages, []string{tt.want}) {
				t.Errorf("messages = %v, want %q", messages, tt.want)
			}
			if bl.IsUserBanned(42) {
				t.Error("administrator was banned")
			}
			if st.Success+st.Failed != 0 {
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
	for _, text := range []string{"/unbanuser 10", "/unbanchat -100"} {
		args := strings.Fields(text)
		h.banCommand(context.Background(), &mockBot{}, &models.Message{From: &models.User{ID: 42}, Chat: models.Chat{ID: 42}}, args[0], args[1:])
	}
	if bl.IsUserBanned(10) || bl.IsChatBanned(-100) {
		t.Fatal("unban commands did not remove bans")
	}
}

type banTestTransport func(*http.Request) (*http.Response, error)

func (f banTestTransport) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }

func TestBanCommandRouting(t *testing.T) {
	h, bl, _ := newBanTestHandler(t)
	if err := bl.BanUser(11); err != nil {
		t.Fatal(err)
	}
	sent := 0
	client := &http.Client{Transport: banTestTransport(func(req *http.Request) (*http.Response, error) {
		if !strings.HasSuffix(req.URL.Path, "/sendMessage") {
			t.Fatalf("unexpected API request: %s", req.URL.Path)
		}
		sent++
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"ok":true,"result":{}}`))}, nil
	})}
	b, err := bot.New("42:test", bot.WithSkipGetMe(), bot.WithNotAsyncHandlers(), bot.WithHTTPClient(0, client),
		bot.WithMiddlewares(h.BanMiddleware), bot.WithDefaultHandler(func(context.Context, *bot.Bot, *models.Update) {}))
	if err != nil {
		t.Fatal(err)
	}
	h.RegisterBanCommands(b, "yt_bot")
	for _, tt := range []struct {
		text        string
		user        int64
		wantReplies int
	}{
		{"/banuser 20", 42, 1}, {"/banuser@YT_BOT 21", 42, 1},
		{"/banuser@other_bot 22", 42, 0}, {"/banuser_test 22", 42, 0},
		{"/banuser 22", 11, 0},
	} {
		before := sent
		b.ProcessUpdate(context.Background(), &models.Update{Message: &models.Message{Text: tt.text, From: &models.User{ID: tt.user}, Chat: models.Chat{ID: -100}}})
		if sent-before != tt.wantReplies {
			t.Errorf("%q from %d: got %d replies, want %d", tt.text, tt.user, sent-before, tt.wantReplies)
		}
	}
	if !bl.IsUserBanned(20) || !bl.IsUserBanned(21) || bl.IsUserBanned(22) {
		t.Fatal("dispatcher changed the wrong bans")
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
