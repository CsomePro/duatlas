package main

import (
	"crypto/subtle"
	"errors"
	"io"
	"net/http"
	"os"
	"strings"
)

// Keep a persistent token out of command-line arguments and service logs.
func readToken(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return "", err
	}
	if !info.Mode().IsRegular() || info.Mode().Perm()&0077 != 0 {
		return "", errors.New("-token-file 需要仅限所有者访问的普通文件，请设置 chmod 600")
	}
	b, err := io.ReadAll(io.LimitReader(f, 1027))
	if err != nil {
		return "", err
	}
	key := strings.TrimSuffix(strings.TrimSuffix(string(b), "\n"), "\r")
	if len(key) < 24 || len(key) > 1024 || strings.IndexFunc(key, func(r rune) bool { return r < 33 || r > 126 }) >= 0 {
		return "", errors.New("-token-file 需要单行 24 至 1024 个可见 ASCII 字符，建议用 openssl rand -hex 32 生成")
	}
	return key, nil
}

// Reject cross-site requests independently of the access key.
func sameOriginAPI(r *http.Request) bool {
	origin := r.Header.Get("Origin")
	return r.Header.Get("X-DuAtlas") == "1" && (origin == "" || strings.EqualFold(origin, "http://"+r.Host))
}

func (s *server) authorize(api http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if s.network != nil && !sameOriginAPI(r) {
			http.Error(w, "cross-origin request denied", http.StatusForbidden)
			return
		}
		if s.tail != nil && !s.tail.permits(r) {
			http.Error(w, "Tailscale identity denied", http.StatusForbidden)
			return
		}
		if s.key == "" {
			http.Error(w, "authentication unavailable", http.StatusForbidden)
			return
		}
		if subtle.ConstantTimeCompare([]byte(r.Header.Get("Authorization")), []byte("Bearer "+s.key)) != 1 {
			w.Header().Set("WWW-Authenticate", `Bearer realm="DuAtlas"`)
			http.Error(w, "access token required", http.StatusUnauthorized)
			return
		}
		api.ServeHTTP(w, r)
	})
}
