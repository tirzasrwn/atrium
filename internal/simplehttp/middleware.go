package simplehttp

import (
	"fmt"
	"net"
	"net/http"
	"net/url"
	"strings"
)

func (s *Server) cspHeader() string {
	connect := []string{"'self'"}
	add := func(v string) {
		for _, existing := range connect {
			if existing == v {
				return
			}
		}
		connect = append(connect, v)
	}
	if base := s.baseURL(); base != "" {
		if u, err := url.Parse(base); err == nil && u.Host != "" {
			switch strings.ToLower(u.Scheme) {
			case "https":
				add("wss://" + u.Host)
			case "http":
				add("ws://" + u.Host)
			}
		}
	}
	if _, port, err := net.SplitHostPort(s.cfg.ListenAddr); err == nil && port != "" {
		add("ws://" + net.JoinHostPort("127.0.0.1", port))
		add("ws://" + net.JoinHostPort("localhost", port))
	}
	return fmt.Sprintf("default-src 'self'; script-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self' data: blob:; font-src 'self' data:; connect-src %s; object-src 'none'; base-uri 'none'; form-action 'self'; frame-ancestors 'none'", strings.Join(connect, " "))
}

func (s *Server) securityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Content-Security-Policy", s.cspHeader())
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("X-Frame-Options", "DENY")
		h.Set("Referrer-Policy", "no-referrer")
		if s.secureCookies() {
			h.Set("Strict-Transport-Security", "max-age=31536000")
		}
		next.ServeHTTP(w, r)
	})
}

func isStaticAssetPath(path string) bool {
	switch path {
	case "/chat", "/skill.md", "/app.js", "/app.css", "/app-font.woff2", "/app-mermaid.js":
		return true
	default:
		return false
	}
}

func (s *Server) cacheHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path := r.URL.Path
		h := w.Header()
		switch {
		case path == "/api" || strings.HasPrefix(path, "/api/"):
			h.Set("Cache-Control", "no-store")
			h.Set("Pragma", "no-cache")
		case path == "/agent":
			h.Set("Cache-Control", "no-store")
			h.Set("Pragma", "no-cache")
			h.Add("Vary", "Accept")
		case path == "/healthz":
			h.Set("Cache-Control", "no-store")
			h.Set("Pragma", "no-cache")
		case isStaticAssetPath(path):
			h.Set("Cache-Control", "no-cache")
		}
		next.ServeHTTP(w, r)
	})
}
