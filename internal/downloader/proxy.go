package downloader

import (
	"context"
	"io"
	"net"
	"net/http"
	"net/netip"
	"time"
	"yt_dw/internal/validator"
)

// Прокси проверяет адрес при каждом подключении, включая перенаправления.
func mediaProxy(ctx context.Context) (string, error) {
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return "", err
	}
	srv := http.Server{ReadHeaderTimeout: 5 * time.Second, Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		host, port, err := net.SplitHostPort(r.Host)
		if r.Method != http.MethodConnect || err != nil || port != "443" {
			w.WriteHeader(403)
			return
		}
		dial, stop := context.WithTimeout(ctx, 15*time.Second)
		defer stop()
		ips, err := net.DefaultResolver.LookupNetIP(dial, "ip", host)
		if err != nil {
			w.WriteHeader(502)
			return
		}
		for _, ip := range ips {
			if !validator.Public(ip) {
				continue
			}
			upstream, err := (&net.Dialer{}).DialContext(dial, "tcp", netip.AddrPortFrom(ip, 443).String())
			if err != nil {
				continue
			}
			defer upstream.Close()
			client, rw, err := w.(http.Hijacker).Hijack()
			if err != nil {
				return
			}
			defer client.Close()
			cancel := context.AfterFunc(ctx, func() { client.Close(); upstream.Close() })
			defer cancel()
			if _, err = io.WriteString(client, "HTTP/1.1 200 OK\r\n\r\n"); err != nil {
				return
			}
			go func() { io.Copy(upstream, rw.Reader); upstream.Close() }()
			io.Copy(client, upstream)
			return
		}
		w.WriteHeader(403)
	})}
	context.AfterFunc(ctx, func() { srv.Close() })
	go srv.Serve(l)
	return "http://" + l.Addr().String(), nil
}
