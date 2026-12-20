package downloader

import (
	"fmt"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"
)

var retryHeader = regexp.MustCompile(`(?im)\bretry-after:\s*([^\r\n]+)`)

func retryAfter(text string) time.Duration {
	m := retryHeader.FindStringSubmatch(text)
	if len(m) < 2 {
		return 0
	}
	v := strings.TrimSpace(m[1])
	if n, err := strconv.ParseUint(v, 10, 32); err == nil {
		return time.Duration(n) * time.Second
	}
	if t, err := http.ParseTime(v); err == nil {
		return time.Until(t)
	}
	return 0
}
func limited(stage string, wait time.Duration) error {
	return &ScriptError{Stage: stage, Code: "rate_limit", Reason: fmt.Sprintf("Источник ограничил запросы. Попробуй через %s.", wait.Round(time.Second))}
}

func classify(stage, text string) string {
	text = strings.ToLower(text)
	for _, p := range [][2]string{
		{"http error 429", "rate_limit"}, {"http 429", "rate_limit"}, {"challenge_required", "challenge_required"}, {"checkpoint_required", "challenge_required"}, {"cookies have expired", "cookies_expired"}, {"invalid session", "cookies_invalid"},
		{"command not found: yt-dlp", "missing_yt_dlp"},
		{"yt-dlp: not found", "missing_yt_dlp"},
		{"curl: not found", "missing_curl"},
		{"no space left", "disk_full"},
		{"unsupported url", "unsupported_url"},
		{"private video", "private_media"},
		{"private account", "private_media"},
		{"not available in your country", "geo_restricted"},
		{"too many requests", "rate_limit"},
		{"login required", "auth_required"},
		{"sign in", "auth_required"},
		{"video unavailable", "video_unavailable"},
		{"no video formats", "no_formats"},
		{"timed out", "network_error"},
		{"file size limit", "source_size_limit"},
		{"tunnel connection failed: 403", "blocked_host"},
	} {
		if strings.Contains(text, p[0]) {
			return p[1]
		}
	}
	if stage == "listing" {
		return "media_list_error"
	}
	return stage + "_error"
}
func Description(code string) string {
	if s := messages[code]; s != "" {
		return s
	}
	if strings.HasSuffix(code, "_timeout") {
		return "Превышено время ожидания. Попробуй позже."
	}
	return "Неизвестная ошибка обработки"
}

var messages = map[string]string{
	"cookies_read_error": "Не удалось подготовить авторизацию", "cookies_expired": "Сессия истекла", "cookies_invalid": "Сессия отклонена", "challenge_required": "Источник требует подтверждения входа",
	"send_album_error":     "Ошибка отправки альбома в Telegram",
	"photo_download_error": "Не удалось скачать фотографию",
	"invalid_url":          "Некорректная ссылка", "blocked_host": "Недоступный адрес", "unsupported_url": "Источник не поддерживается", "private_media": "Публикация закрыта или недоступна", "auth_required": "Требуется авторизация", "video_unavailable": "Видео недоступно", "geo_restricted": "Региональное ограничение", "rate_limit": "Источник ограничил запросы. Попробуй позже.", "busy": "Все загрузчики заняты. Попробуй немного позже.",
	"metadata_error": "Не удалось получить информацию о видео", "media_list_error": "Не удалось получить список медиа", "no_formats": "Нет доступных форматов", "download_error": "Не удалось скачать медиа", "incomplete_download": "Загрузка не завершена", "network_error": "Ошибка сети", "size_limit": "Не удалось сжать видео до 50 МБ", "source_size_limit": "Исходник превышает 200 МБ", "quality_too_low": "Видео слишком длинное для отправки с приемлемым качеством", "probe_error": "Не удалось определить формат файла", "invalid_output": "Некорректный медиафайл", "transcode_error": "Не удалось преобразовать видео в MP4", "remux_error": "Ошибка перепаковки контейнера", "send_error": "Ошибка отправки в Telegram", "telegram_rate_limit": "Telegram ограничил запросы", "telegram_forbidden": "Нет разрешения на отправку", "open_error": "Не удалось открыть файл", "save_dir_error": "Не удалось создать каталог", "disk_full": "Недостаточно места", "missing_yt_dlp": "Отсутствует yt-dlp", "missing_ffprobe": "Отсутствует ffprobe", "missing_ffmpeg": "Отсутствует ffmpeg", "missing_curl": "Отсутствует curl",
}
