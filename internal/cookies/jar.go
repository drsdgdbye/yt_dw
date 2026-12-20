package cookies

import (
	"errors"
	"maps"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
)

func Source(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.User != nil {
		return ""
	}
	return domain(strings.ToLower(u.Hostname()))
}
func domain(host string) string {
	for _, name := range []string{"instagram", "youtube"} {
		if host == name+".com" || strings.HasSuffix(host, "."+name+".com") {
			return name
		}
	}
	if host == "youtu.be" || strings.HasSuffix(host, ".youtu.be") {
		return "youtube"
	}
	return ""
}

type jar map[string]string

var malformed = errors.New("повреждён файл Netscape cookies")

func read(path, source string) (jar, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	lines := strings.Split(strings.ReplaceAll(string(data), "\r\n", "\n"), "\n")
	if !strings.HasPrefix(lines[0], "# Netscape HTTP Cookie File") && !strings.HasPrefix(lines[0], "# HTTP Cookie File") {
		return nil, malformed
	}
	out := jar{}
	for _, line := range lines[1:] {
		if line == "" || strings.HasPrefix(line, "#") && !strings.HasPrefix(line, "#HttpOnly_") {
			continue
		}
		f := strings.Split(strings.TrimPrefix(line, "#HttpOnly_"), "\t")
		if len(f) != 7 || !strings.HasPrefix(f[2], "/") || f[5] == "" || strings.ContainsAny(line, "\x00\r") || f[1] != "TRUE" && f[1] != "FALSE" || f[3] != "TRUE" && f[3] != "FALSE" {
			return nil, malformed
		}
		if _, err := strconv.ParseUint(f[4], 10, 63); err != nil {
			return nil, malformed
		}
		if domain(strings.TrimPrefix(strings.ToLower(f[0]), ".")) != source {
			continue
		}
		k := f[0] + "\t" + f[2] + "\t" + f[5]
		if _, ok := out[k]; ok {
			return nil, malformed
		}
		out[k] = line
	}
	return out, nil
}
func atomic(path string, data []byte) error {
	f, err := os.CreateTemp(filepath.Dir(path), ".tmp-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.Write(data)
	closeErr := f.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	return os.Rename(f.Name(), path)
}
func (j jar) save(path string) error {
	var b strings.Builder
	b.WriteString("# Netscape HTTP Cookie File\n\n")
	for _, k := range slices.Sorted(maps.Keys(j)) {
		b.WriteString(j[k])
		b.WriteByte('\n')
	}
	return atomic(path, []byte(b.String()))
}
func auth(name string) bool {
	switch name {
	case "sessionid", "ds_user_id", "csrftoken", "SID", "HSID", "SSID", "SAPISID", "APISID", "LOGIN_INFO":
		return true
	}
	return strings.HasPrefix(name, "__Secure-")
}
func (j jar) session(source string, now time.Time) (string, time.Time) {
	var expiry time.Time
	found := false
	for _, line := range j {
		f := strings.Split(line, "\t")
		if f[6] == "" {
			continue
		}
		if source == "instagram" && f[5] != "sessionid" || source == "youtube" && f[5] != "SID" && f[5] != "__Secure-3PSID" && f[5] != "__Secure-1PSID" {
			continue
		}
		found = true
		seconds, _ := strconv.ParseInt(f[4], 10, 64)
		if seconds > 0 && (expiry.IsZero() || expiry.Unix() > seconds) {
			expiry = time.Unix(seconds, 0).UTC()
		}
	}
	switch {
	case !found:
		return "anonymous", expiry
	case expiry.IsZero():
		return "present", expiry
	case !expiry.After(now):
		return "expired", expiry
	case expiry.Sub(now) <= 7*24*time.Hour:
		return "expiring", expiry
	}
	return "present", expiry
}

// Изменения одного авторизационного набора применяем вместе или пропускаем целиком.
func merge(base, work, current jar) jar {
	result := maps.Clone(current)
	keys := maps.Clone(base)
	maps.Copy(keys, work)
	maps.Copy(keys, current)
	authChanged := false
	for k := range keys {
		if base[k] != current[k] && auth(strings.Split(k, "\t")[2]) {
			authChanged = true
		}
	}
	for k := range keys {
		if base[k] != current[k] || base[k] == work[k] || authChanged && auth(strings.Split(k, "\t")[2]) {
			continue
		}
		if line, ok := work[k]; ok {
			result[k] = line
		} else {
			delete(result, k)
		}
	}
	return result
}
