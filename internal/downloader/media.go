package downloader

import (
	"math"
	"regexp"
	"strings"
)

const (
	maxUpload = 50 << 20
	maxSource = 200 << 20
)

type metadata struct {
	format
	ID, Thumbnail string
	Duration      float64
	Live          bool `json:"is_live"`
	Formats       []format
}
type format struct {
	ID                  string `json:"format_id"`
	Ext, VCodec, ACodec string
	Width, Height       int
	Filesize, TBR       float64
	Approx              float64 `json:"filesize_approx"`
	DRM                 any     `json:"has_drm"`
}

func (f format) size(duration float64) float64 {
	if f.Filesize > 0 {
		return f.Filesize
	}
	if f.Approx > 0 {
		return f.Approx
	}
	return f.TBR * duration * 125
}
func h264(c string) bool {
	return strings.HasPrefix(c, "avc1") || strings.HasPrefix(c, "h264") || strings.HasPrefix(c, "avc3")
}
func aac(c string) bool { return strings.HasPrefix(c, "mp4a") || c == "aac" }

var formatID = regexp.MustCompile(`^[a-zA-Z0-9._-]+$`)

// choose сравнивает готовые варианты и пары потоков с учётом общего размера.
func (m metadata) choose() (string, string) {
	if len(m.Formats) == 0 && m.format.ID != "" {
		m.Formats = []format{m.format}
	}
	best, rank, quality := "", 100, -1
	var audio []format
	for _, f := range m.Formats {
		if f.DRM != true && formatID.MatchString(f.ID) && f.VCodec == "none" && f.ACodec != "none" {
			audio = append(audio, f)
		}
	}
	code := "no_formats"
	for _, v := range m.Formats {
		if v.DRM == true || !formatID.MatchString(v.ID) || v.VCodec == "none" {
			continue
		}
		choices := []format{{ACodec: v.ACodec}}
		if v.ACodec == "none" && len(audio) > 0 {
			choices = audio
		}
		for _, a := range choices {
			id, size := v.ID, v.size(m.Duration)
			if a.ID != "" {
				id += "+" + a.ID
				as := a.size(m.Duration)
				if as > maxSource || size > maxSource {
					code = "source_size_limit"
					continue
				}
				if as <= 0 || size <= 0 {
					size = 0
				} else {
					size += as
				}
			}
			if size > maxSource {
				code = "source_size_limit"
				continue
			}
			r, q := 0, min(v.Width, v.Height)
			if q == 0 {
				q = v.Height
			}
			switch {
			case size > maxUpload:
				r = 7
			case v.VCodec == "" && v.Ext == "mp4" && a.ID == "":
				// Instagram часто не указывает кодеки готового MP4. Проверим через ffprobe.
				r = 4
			case v.VCodec == "":
				r = 5
			case !h264(v.VCodec):
				r = 6
			case a.ACodec != "" && !aac(a.ACodec) && a.ACodec != "none":
				r = 3
			case size <= 0 || a.ACodec == "":
				r = 2
			case v.Ext != "mp4" || a.ID != "":
				r = 1
			}
			if r >= 6 && q > 720 {
				q = -q
			}
			if r < rank || r == rank && q >= quality {
				best, rank, quality = id, r, q
			}
		}
	}
	if best != "" {
		code = ""
	}
	return best, code
}

func budget(duration float64, sound bool) (video, audio, side int) {
	if duration <= 0 || math.IsNaN(duration) || math.IsInf(duration, 0) {
		return
	}
	total := int((48 << 20) * 8 / duration / 1000)
	if sound {
		audio = 128
		if total < 1000 {
			audio = 96
		}
	}
	video = total - audio
	switch {
	case video >= 1200:
		side = 720
	case video >= 600:
		side = 480
	case video >= 350:
		side = 360
	}
	return
}
