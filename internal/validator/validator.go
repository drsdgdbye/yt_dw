package validator

import (
	"net/netip"
	"net/url"
	"strings"
)

// IsValidURL проверяет, что ссылка — HTTPS, без авторизации, с валидным хостом.
func IsValidURL(rawURL string) bool {
	u, err := url.ParseRequestURI(strings.TrimSpace(rawURL))
	if err != nil {
		return false
	}

	if u.Scheme != "https" || u.User != nil {
		return false
	}

	host := u.Hostname()
	if host == "" {
		return false
	}

	if ip, err := netip.ParseAddr(host); err == nil {
		return Public(ip)
	}
	return strings.Contains(host, ".") && !strings.HasSuffix(strings.TrimSuffix(strings.ToLower(host), "."), ".localhost")
}

var special = []netip.Prefix{netip.MustParsePrefix("100.64.0.0/10"), netip.MustParsePrefix("0.0.0.0/8"), netip.MustParsePrefix("198.18.0.0/15"), netip.MustParsePrefix("192.0.0.0/24"), netip.MustParsePrefix("2002::/16"), netip.MustParsePrefix("2001::/32")}

func Public(ip netip.Addr) bool {
	ip = ip.Unmap()
	if !ip.IsGlobalUnicast() || ip.IsPrivate() || ip.Zone() != "" || ip.Is6() && !netip.MustParsePrefix("2000::/3").Contains(ip) {
		return false
	}
	for _, p := range special {
		if p.Contains(ip) {
			return false
		}
	}
	return true
}
