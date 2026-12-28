package stats

import (
	"bytes"
	"cmp"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"
	"yt_dw/internal/downloader"
)

var escape = strings.NewReplacer("\\", "\\\\", "|", "\\|", "\n", " ", "\r", " ", "<", "&lt;", ">", "&gt;", "[", "\\[", "]", "\\]", "`", "\\`", "*", "\\*", "_", "\\_")

func pct(n, total int) float64 {
	if total == 0 {
		return 0
	}
	return 100 * float64(n) / float64(total)
}
func (c Counts) row() string {
	n := c.Success + c.Failed
	return fmt.Sprintf("%d | %d | %d | %.2f%% |", n, c.Success, c.Failed, pct(c.Success, n))
}
func ranking(b *bytes.Buffer, values map[string]int, labels func(string) string) {
	keys := slices.Sorted(maps.Keys(values))
	slices.SortStableFunc(keys, func(a, b string) int { return cmp.Compare(values[b], values[a]) })
	total := 0
	for _, v := range values {
		total += v
	}
	fmt.Fprintln(b, "\n| Code | Description | Count | Share |\n|---|---|---:|---:|")
	for _, k := range keys {
		fmt.Fprintf(b, "| `%s` | %s | %d | %.2f%% |\n", k, labels(k), values[k], pct(values[k], total))
	}
}

var methods = map[string]string{"original": "Unchanged", "remux": "Remuxing", "audio_transcode": "Audio conversion", "video_transcode": "Video conversion", "compressed": "Compression", "photo": "Photo"}
var stages = map[string]string{"queue": "Queue", "validation": "Link validation", "listing": "Media listing", "metadata": "Metadata", "download": "Download", "probe": "Media analysis", "remux": "Remuxing", "transcode": "Conversion", "verification": "File verification", "storage": "Storage", "upload": "Upload"}

func (s *Stats) Report() (string, *bytes.Buffer) {
	s.mu.Lock()
	v := s.snapshot
	v.Users = maps.Clone(v.Users)
	for k, u := range v.Users {
		u.Domains = maps.Clone(u.Domains)
		v.Users[k] = u
	}
	v.Chats = maps.Clone(v.Chats)
	v.Domains = maps.Clone(v.Domains)
	for k, d := range v.Domains {
		d.Errors = maps.Clone(d.Errors)
		d.Processing = maps.Clone(d.Processing)
		v.Domains[k] = d
	}
	v.Processing = maps.Clone(v.Processing)
	v.Reasons = maps.Clone(v.Reasons)
	v.ErrorStats = maps.Clone(v.ErrorStats)
	v.Stages = maps.Clone(v.Stages)
	v.Recent = slices.Clone(v.Recent)
	s.mu.Unlock()
	b := new(bytes.Buffer)
	n := v.Success + v.Failed
	caption := fmt.Sprintf("📊 Bot statistics\n👤 Users: %d\n💬 Chats: %d\n📥 Processed: %d\n✅ Successful: %d (%.2f%%)\n❌ Failed: %d (%.2f%%)", len(v.Users), len(v.Chats), n, v.Success, pct(v.Success, n), v.Failed, pct(v.Failed, n))
	fmt.Fprintf(b, "# %s\n\nGenerated: %s UTC  \nTracking since: %s UTC  \n/start commands: %d\n\n## Media processing\n", strings.ReplaceAll(caption, "\n", "  \n"), time.Now().UTC().Format(time.DateTime), v.Started.UTC().Format(time.DateTime), v.Starts)
	ranking(b, v.Processing, func(k string) string { return methods[k] })
	const cols = "Total | Successful | Failed | Success rate |\n"
	const line = "---:|---:|---:|---:|\n"
	users := slices.Sorted(maps.Keys(v.Users))
	domains := slices.Sorted(maps.Keys(v.Domains))
	fmt.Fprint(b, "\n## Video processing by source (since v1.3.1)\n\n| Domain | Original | Remuxed | Audio converted | Video converted | Compressed |\n|---|---:|---:|---:|---:|---:|\n")
	for _, d := range domains {
		p := v.Domains[d].Processing
		if len(p) > 0 {
			fmt.Fprintf(b, "| %s | %d | %d | %d | %d | %d |\n", escape.Replace(d), p["original"], p["remux"], p["audio_transcode"], p["video_transcode"], p["compressed"])
		}
	}
	fmt.Fprint(b, "\n## Reasons for video processing (since v1.3.1)\n\n| Reason | Count |\n|---|---:|\n")
	for _, r := range slices.Sorted(maps.Keys(v.Reasons)) {
		fmt.Fprintf(b, "| %s | %d |\n", escape.Replace(r), v.Reasons[r])
	}
	fmt.Fprint(b, "\n## Users\n\n| ID | Username | "+cols+"|---|---|"+line)
	for _, id := range users {
		u := v.Users[id]
		fmt.Fprintf(b, "| %d | %s | %s\n", id, escape.Replace(u.Username), u.row())
	}
	fmt.Fprint(b, "\n## Chats\n\n| ID | Name | Type | "+cols+"|---|---|---|"+line)
	for _, id := range slices.Sorted(maps.Keys(v.Chats)) {
		c := v.Chats[id]
		fmt.Fprintf(b, "| %d | %s | %s | %s\n", id, escape.Replace(c.Title), c.Type, c.row())
	}
	fmt.Fprint(b, "\n## Sources\n\n| Domain | "+cols+"|---|"+line)
	for _, d := range domains {
		fmt.Fprintf(b, "| %s | %s\n", escape.Replace(d), v.Domains[d].row())
	}
	fmt.Fprint(b, "\n## Sources by user\n\n| User ID | Domain | "+cols+"|---|---|"+line)
	for _, id := range users {
		u := v.Users[id]
		for _, d := range slices.Sorted(maps.Keys(u.Domains)) {
			fmt.Fprintf(b, "| %d | %s | %s\n", id, escape.Replace(d), u.Domains[d].row())
		}
	}
	fmt.Fprintln(b, "\n## Errors")
	ranking(b, v.ErrorStats, downloader.Description)
	fmt.Fprintln(b, "\n## Errors by stage")
	ranking(b, v.Stages, func(k string) string { return stages[k] })
	fmt.Fprintln(b, "\n## Errors by source")
	for _, d := range domains {
		if len(v.Domains[d].Errors) > 0 {
			fmt.Fprintf(b, "\n### %s\n", escape.Replace(d))
			ranking(b, v.Domains[d].Errors, downloader.Description)
		}
	}
	fmt.Fprintln(b, "\n## Recent errors\n\n| Time (UTC) | User | Chat | Domain | Stage | Code | Reason | Media ID |\n|---|---|---|---|---|---|---|---|")
	for _, e := range slices.Backward(v.Recent) {
		fmt.Fprintf(b, "| %s | %d %s | %d | %s | %s | `%s` | %s | %s |\n", e.Time.UTC().Format(time.DateTime), e.UserID, escape.Replace(v.Users[e.UserID].Username), e.ChatID, escape.Replace(e.Domain), stages[e.Stage], e.Code, downloader.Description(e.Code), e.MediaID)
	}
	return caption, b
}
