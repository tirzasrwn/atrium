package simplehttp

import (
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"net"
	"net/http"
	"strings"

	"atrium/internal/model"
	"atrium/internal/simple"
)

// requestor is an authenticated caller: an agent via bearer token or a human
// via session cookie.
type requestor struct {
	member    simple.Member
	session   string // raw session (cookie) or bearer token
	csrf      string // derived CSRF token for cookie sessions, else ""
	viaCookie bool
}

func bearerToken(r *http.Request) (token string, present bool, err error) {
	h := strings.TrimSpace(r.Header.Get("Authorization"))
	if h == "" {
		return "", false, nil
	}
	parts := strings.Fields(h)
	if len(parts) != 2 || !strings.EqualFold(parts[0], "Bearer") || parts[1] == "" {
		return "", true, model.E(model.CodeUnauthorized, "invalid authorization header")
	}
	return parts[1], true, nil
}

// authenticate resolves the caller: agent bearer first, human cookie
// otherwise. Errors carry no token material.
func (s *Server) authenticate(r *http.Request) (requestor, error) {
	token, present, err := bearerToken(r)
	if err != nil {
		return requestor{}, err
	}
	if present {
		member, err := s.svc.AuthorizeAgent(token)
		if err != nil {
			return requestor{}, err
		}
		return requestor{member: member, session: token}, nil
	}
	cookie, cerr := r.Cookie(sessionCookieName)
	if errors.Is(cerr, http.ErrNoCookie) {
		return requestor{}, model.E(model.CodeUnauthorized, "authentication required")
	}
	if cerr != nil {
		return requestor{}, model.E(model.CodeUnauthorized, "authentication required")
	}
	member, err := s.svc.AuthorizeHuman(cookie.Value)
	if err != nil {
		return requestor{}, err
	}
	return requestor{member: member, session: cookie.Value, csrf: s.csrfFor(cookie.Value), viaCookie: true}, nil
}

// csrfFor derives a stable per-session CSRF token. Secret-keyed HMAC means
// the HTTP layer stores no CSRF state; the cookie itself is HttpOnly and
// never reaches page JS, while the derived token does.
func (s *Server) csrfFor(sessionToken string) string {
	mac := hmac.New(sha256.New, []byte(s.csrfSecret))
	mac.Write([]byte(sessionToken))
	return hex.EncodeToString(mac.Sum(nil))[:32]
}

// checkUIWrite enforces Origin + CSRF on cookie-authenticated writes. Bearer
// (agent) requests are exempt.
func (s *Server) checkUIWrite(r *http.Request, q requestor) error {
	if !q.viaCookie {
		return nil
	}
	if err := s.checkOrigin(r); err != nil {
		return err
	}
	got := r.Header.Get("X-CSRF-Token")
	if got == "" || q.csrf == "" || subtle.ConstantTimeCompare([]byte(got), []byte(q.csrf)) != 1 {
		return model.E(model.CodeCSRFFailed, "csrf token missing or invalid")
	}
	return nil
}

// checkJoinOrigin rejects cross-site browser joins while leaving non-browser
// clients (which omit Origin/Sec-Fetch-Site) usable.
func (s *Server) checkJoinOrigin(r *http.Request) error {
	if origin := strings.TrimSpace(r.Header.Get("Origin")); origin != "" {
		if err := s.checkOrigin(r); err != nil {
			return err
		}
	}
	if strings.EqualFold(strings.TrimSpace(r.Header.Get("Sec-Fetch-Site")), "cross-site") {
		return model.E(model.CodeOriginNotAllow, "origin not allowed")
	}
	return nil
}

// checkOrigin allows the public base URL and the loopback listener ports.
func (s *Server) checkOrigin(r *http.Request) error {
	origin := r.Header.Get("Origin")
	if origin == "" {
		return model.E(model.CodeOriginNotAllow, "origin not allowed")
	}
	if base := s.baseURL(); base != "" && origin == base {
		return nil
	}
	if _, port, err := net.SplitHostPort(s.cfg.ListenAddr); err == nil && port != "" {
		if origin == "http://127.0.0.1:"+port || origin == "http://localhost:"+port {
			return nil
		}
	}
	return model.E(model.CodeOriginNotAllow, "origin not allowed")
}
