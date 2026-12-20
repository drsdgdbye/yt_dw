package downloader

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

type probe struct {
	Format struct {
		Name     string `json:"format_name"`
		Duration string
		Tags     struct {
			Brand string `json:"major_brand"`
		}
	}
	Streams []struct {
		Width, Height int
		Type          string `json:"codec_type"`
		Codec         string `json:"codec_name"`
		Pixels        string `json:"pix_fmt"`
		Disposition   struct {
			Cover int `json:"attached_pic"`
		}
	}
}
type properties struct {
	container, codec, pixels, audio string
	width, height                   int
	mp4, videoOK, audioOK, sound    bool
	duration                        float64
	size                            int64
}

func (j job) inspect(ctx context.Context, path string) (properties, error) {
	var p properties
	fi, err := os.Lstat(path)
	if err != nil || !fi.Mode().IsRegular() || fi.Size() == 0 {
		return p, failure("verification", "invalid_output", err)
	}
	p.size = fi.Size()
	out, err := j.run(ctx, "probe", time.Minute, "ffprobe", "-v", "error", "-protocol_whitelist", "file", "-format_whitelist", "mov,matroska,webm,mpegts,flv,avi,mpeg,ogg,asf", "-show_entries", "stream=codec_type,codec_name,pix_fmt,width,height:stream_disposition=attached_pic:format=format_name,duration:format_tags=major_brand", "-of", "json", path)
	if err != nil {
		return p, err
	}
	var data probe
	if err = json.Unmarshal([]byte(out), &data); err != nil {
		return p, failure("probe", "probe_error", err)
	}
	brand := strings.ToLower(data.Format.Tags.Brand)
	p.container = data.Format.Name
	p.mp4 = strings.Contains(data.Format.Name, "mp4") && (strings.HasPrefix(brand, "iso") || strings.HasPrefix(brand, "mp4") || brand == "avc1" || brand == "m4v ")
	p.duration, _ = strconv.ParseFloat(data.Format.Duration, 64)
	video := false
	p.audioOK = true
	for _, s := range data.Streams {
		switch s.Type {
		case "video":
			if s.Disposition.Cover != 0 {
				p.mp4 = false
				continue
			}
			if video {
				p.mp4 = false
				continue
			}
			video = true
			p.codec, p.pixels, p.width, p.height = s.Codec, s.Pixels, s.Width, s.Height
			p.videoOK = s.Codec == "h264" && s.Pixels == "yuv420p"
		case "audio":
			if p.sound {
				p.mp4 = false
				continue
			}
			p.sound = true
			p.audio = s.Codec
			p.audioOK = s.Codec == "aac"
		default:
			p.mp4 = false
		}
	}
	if !video {
		return p, failure("probe", "invalid_output", nil)
	}
	return p, nil
}

func (p properties) plan() (string, []string, error) {
	if p.size <= maxUpload && p.mp4 && p.videoOK && p.audioOK {
		return "original", nil, nil
	}
	kind := "remux"
	args := []string{"-map", "0:V:0", "-map", "0:a:0?"}
	compress := p.size > maxUpload
	audio := 128
	if compress || !p.videoOK {
		kind = "video_transcode"
		args = append(args, "-c:v", "libx264", "-threads:v", "1", "-preset", "veryfast", "-pix_fmt", "yuv420p", "-fpsmax", "30")
		side := 720
		if compress {
			kind = "compressed"
			rate, kbps, limit := budget(p.duration, p.sound)
			if limit == 0 {
				return "", nil, failure("transcode", "quality_too_low", nil)
			}
			audio, side = kbps, limit
			args = append(args, "-b:v", fmt.Sprintf("%dk", min(rate, 6000)))
		} else {
			args = append(args, "-crf", "23")
		}
		args = append(args, "-vf", fmt.Sprintf("scale=w='if(gte(iw,ih),-2,trunc(min(iw,%d)/2)*2)':h='if(gte(iw,ih),trunc(min(ih,%d)/2)*2,-2)'", side, side))
	} else {
		args = append(args, "-c:v", "copy")
	}
	if p.sound && (compress || !p.audioOK) {
		if kind == "remux" {
			kind = "audio_transcode"
		}
		args = append(args, "-c:a", "aac", "-b:a", fmt.Sprintf("%dk", audio), "-ac", "2")
	} else {
		args = append(args, "-c:a", "copy")
	}
	return kind, args, nil
}

func (p properties) reason() string {
	switch {
	case p.size > maxUpload:
		return "Exceeds 50 MiB"
	case p.codec != "h264":
		return "Video codec: " + p.codec + " → H.264"
	case p.pixels != "yuv420p":
		return "Pixel format: " + p.pixels + " → yuv420p"
	case !p.audioOK:
		return "Audio codec: " + p.audio + " → AAC"
	case !p.mp4:
		return "Container or track layout"
	}
	return ""
}

func (j *job) prepare(ctx context.Context, name string, progress func(string)) (string, error) {
	src, dst := filepath.Join(j.dir, name), filepath.Join(j.dir, "result.mp4")
	progress("Checking the file...")
	p, err := j.inspect(ctx, src)
	if err != nil {
		return "", err
	}
	kind, opts, err := p.plan()
	j.reason = p.reason()
	slog.InfoContext(ctx, "Обработка видео", "domain", j.domain, "format_id", j.formatID, "container", p.container, "video_codec", p.codec, "audio_codec", p.audio, "pix_fmt", p.pixels, "width", p.width, "height", p.height, "action", kind, "reason", j.reason)
	if err != nil {
		return "", err
	}
	if kind == "original" {
		if err = os.Rename(src, dst); err != nil {
			return "", failure("storage", "open_error", err)
		}
		return kind, nil
	}
	stage := "transcode"
	if kind == "remux" {
		stage = "remux"
	}
	progress("Waiting to process the video...")
	if err = acquire(ctx, j.d.encode, time.Minute); err != nil {
		return "", err
	}
	defer func() { <-j.d.encode }()
	progress(map[string]string{"remux": "Preparing video...", "audio_transcode": "Converting audio...", "video_transcode": "Converting video for Telegram...", "compressed": "Compressing video to fit the 50 MiB limit..."}[kind])
	args := []string{"-n", "10", "ffmpeg", "-nostdin", "-v", "error", "-xerror", "-threads", "1", "-filter_threads", "1", "-protocol_whitelist", "file", "-i", src}
	args = append(args, opts...)
	args = append(args, "-map_metadata", "-1", "-movflags", "+faststart", "-fs", "52428801", dst)
	if _, err = j.run(ctx, stage, 10*time.Minute, "nice", args...); err != nil {
		return "", err
	}
	p, err = j.inspect(ctx, dst)
	if err != nil {
		return "", err
	}
	if p.size > maxUpload {
		return "", failure("verification", "size_limit", nil)
	}
	if !p.mp4 || !p.videoOK || !p.audioOK {
		return "", failure("verification", "invalid_output", nil)
	}
	return kind, nil
}
