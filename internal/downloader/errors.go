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
	return &ScriptError{Stage: stage, Code: "rate_limit", Reason: fmt.Sprintf("The site is limiting requests. Try again in %s.", wait.Round(time.Second))}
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

// Подсказка yt-dlp войти в аккаунт сама по себе не означает обязательный вход.
func classifyInstagram(stage, text string) string {
	text = strings.ToLower(text)
	switch {
	case strings.Contains(text, "please wait a few minutes before you try again"), strings.Contains(text, "feedback_required"), strings.Contains(text, "too many requests"), strings.Contains(text, "http error 429"), strings.Contains(text, "http 429"):
		return "rate_limit"
	case strings.Contains(text, "challenge"), strings.Contains(text, "checkpoint"):
		return "challenge_required"
	case strings.Contains(text, "empty media response"), strings.Contains(text, "failed to parse json"), strings.Contains(text, "<!doctype"), strings.Contains(text, "<html"), strings.Contains(text, "or login required"), strings.Contains(text, "rate-limit reached or"), strings.Contains(text, "rate limit reached or"):
		return classify(stage, "")
	case strings.Contains(text, "login_required"), strings.Contains(text, "login required"), strings.Contains(text, "you must log in"), strings.Contains(text, "you need to log in"), strings.Contains(text, "log in to see this"), strings.Contains(text, "sign in to view"):
		return "auth_required"
	}
	code := classify(stage, text)
	if code == "auth_required" {
		return classify(stage, "")
	}
	return code
}
func Description(code string) string {
	if s := messages[code]; s != "" {
		return s
	}
	if strings.HasSuffix(code, "_timeout") {
		return "The request timed out. Please try again later."
	}
	return "Unknown processing error."
}

var messages = map[string]string{
	"cookies_read_error":   "Couldn't load the sign-in session.",
	"cookies_expired":      "The session has expired.",
	"cookies_invalid":      "The site rejected the session.",
	"challenge_required":   "The site requires sign-in verification.",
	"send_album_error":     "Couldn't send the album to Telegram.",
	"photo_download_error": "Couldn't download the photo.",
	"invalid_url":          "Invalid link.",
	"blocked_host":         "This address is blocked.",
	"unsupported_url":      "This site isn't supported.",
	"private_media":        "This post is private or unavailable.",
	"auth_required":        "Sign-in required.",
	"video_unavailable":    "This video is unavailable.",
	"geo_restricted":       "This content is unavailable in the server's region.",
	"rate_limit":           "The site is limiting requests. Please try again later.",
	"busy":                 "All download slots are busy. Please try again later.",
	"metadata_error":       "Couldn't fetch video details.",
	"media_list_error":     "Couldn't list the media in this post.",
	"no_formats":           "No formats are available.",
	"download_error":       "Couldn't download the media.",
	"incomplete_download":  "The download didn't finish.",
	"network_error":        "Network error.",
	"size_limit":           "Couldn't compress the video to fit the 50 MiB limit.",
	"source_size_limit":    "The source file exceeds 200 MiB.",
	"quality_too_low":      "The video is too long to send at an acceptable quality.",
	"probe_error":          "Couldn't identify the file format.",
	"invalid_output":       "Invalid media file.",
	"transcode_error":      "Couldn't convert the video to MP4.",
	"remux_error":          "Couldn't repackage the video as MP4.",
	"send_error":           "Couldn't send the media to Telegram.",
	"telegram_rate_limit":  "Telegram is limiting requests.",
	"telegram_forbidden":   "The bot doesn't have permission to send messages here.",
	"open_error":           "Couldn't open the file.",
	"save_dir_error":       "Couldn't create the download folder.",
	"disk_full":            "Not enough disk space.",
	"missing_yt_dlp":       "yt-dlp is missing.",
	"missing_ffprobe":      "ffprobe is missing.",
	"missing_ffmpeg":       "ffmpeg is missing.",
	"missing_curl":         "curl is missing.",
}
