package httpapi

import (
	"crypto/subtle"
	"errors"
	"net"
	"net/http"
	"strings"

	"atrium/internal/model"
)

func actorFromSession(auth model.SessionAuth) model.Actor {
	return model.Actor{
		Kind:      model.ActorSession,
		HumanID:   auth.Human.ID,
		HumanName: auth.Human.Name,
		Role:      auth.Role,
		CSRF:      auth.CSRF,
	}
}

func (s *Server) cookieSession(r *http.Request) (model.SessionAuth, bool, error) {
	c, err := r.Cookie(sessionCookieName)
	if errors.Is(err, http.ErrNoCookie) {
		return model.SessionAuth{}, false, nil
	}
	if err != nil {
		return model.SessionAuth{}, false, model.E(model.CodeUnauthorized, "session required")
	}
	auth, err := s.svc.Session(r.Context(), c.Value)
	if err != nil {
		return model.SessionAuth{}, true, err
	}
	if auth.SessionToken == "" {
		auth.SessionToken = c.Value
	}
	return auth, true, nil
}

func (s *Server) requireSession(r *http.Request) (model.SessionAuth, model.Actor, error) {
	auth, present, err := s.cookieSession(r)
	if err != nil {
		return model.SessionAuth{}, model.Actor{}, err
	}
	if !present {
		return model.SessionAuth{}, model.Actor{}, model.E(model.CodeUnauthorized, "session required")
	}
	return auth, actorFromSession(auth), nil
}

func bearerToken(r *http.Request) (string, bool, error) {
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

// requireParticipant accepts only Authorization: Bearer <participant-token>.
func (s *Server) requireParticipant(r *http.Request) (model.Actor, error) {
	token, present, err := bearerToken(r)
	if err != nil {
		return model.Actor{}, err
	}
	if !present {
		return model.Actor{}, model.E(model.CodeUnauthorized, "participant token required")
	}
	actor, err := s.svc.AuthenticateParticipant(r.Context(), token)
	if err != nil {
		return model.Actor{}, err
	}
	return actor, nil
}

// authAny accepts participant bearer or human session cookie. The bool reports
// whether the request authenticated via a session cookie (UI shape).
func (s *Server) authAny(r *http.Request) (model.Actor, bool, error) {
	token, bearer, err := bearerToken(r)
	if err != nil {
		return model.Actor{}, false, err
	}
	if bearer {
		actor, err := s.svc.AuthenticateParticipant(r.Context(), token)
		if err != nil {
			return model.Actor{}, false, err
		}
		return actor, false, nil
	}
	_, actor, err := s.requireSession(r)
	if err != nil {
		return model.Actor{}, false, err
	}
	return actor, true, nil
}

// requireAdmin accepts an admin session cookie (with CSRF+Origin on writes) or
// an admin bearer token from loopback (exempt from CSRF+Origin).
func (s *Server) requireAdmin(r *http.Request, write bool) (model.Actor, bool, error) {
	token, bearer, err := bearerToken(r)
	if err != nil {
		return model.Actor{}, false, err
	}
	if bearer {
		if !isLocalRequest(r) {
			return model.Actor{}, false, model.E(model.CodeAdminOnly, "admin endpoints require loopback or admin session")
		}
		actor, errAdmin := s.svc.AuthenticateAdminToken(r.Context(), token)
		if errAdmin == nil {
			return actor, false, nil
		}
		if _, errParticipant := s.svc.AuthenticateParticipant(r.Context(), token); errParticipant == nil {
			return model.Actor{}, false, model.E(model.CodeAdminOnly, "admin token required")
		}
		return model.Actor{}, false, errAdmin
	}
	auth, actor, err := s.requireSession(r)
	if err != nil {
		return model.Actor{}, false, err
	}
	if auth.Role != model.SessionAdmin {
		return model.Actor{}, false, model.E(model.CodeAdminOnly, "admin session required")
	}
	if write {
		if err := s.checkUIWrite(r, actor); err != nil {
			return model.Actor{}, false, err
		}
	}
	return actor, true, nil
}

func (s *Server) requireAdminSessionWrite(r *http.Request) (model.Actor, error) {
	auth, actor, err := s.requireSession(r)
	if err != nil {
		return model.Actor{}, err
	}
	if auth.Role != model.SessionAdmin {
		return model.Actor{}, model.E(model.CodeAdminOnly, "admin session required")
	}
	if err := s.checkUIWrite(r, actor); err != nil {
		return model.Actor{}, err
	}
	return actor, nil
}

func (s *Server) checkUIWrite(r *http.Request, actor model.Actor) error {
	if err := s.checkOrigin(r); err != nil {
		return err
	}
	return checkCSRF(r, actor)
}

func (s *Server) checkOrigin(r *http.Request) error {
	if !s.originAllowed(r.Header.Get("Origin"), r) {
		return model.E(model.CodeOriginNotAllow, "origin not allowed")
	}
	return nil
}

func (s *Server) originAllowed(origin string, r *http.Request) bool {
	if origin == "" {
		return false
	}
	if base := s.baseURL(); base != "" && origin == base {
		return true
	}
	if port := s.localPort(r); port != "" {
		if origin == "http://127.0.0.1:"+port || origin == "http://localhost:"+port {
			return true
		}
	}
	return false
}

func (s *Server) localPort(r *http.Request) string {
	if s.cfg.ListenAddr != "" {
		if _, port, err := net.SplitHostPort(s.cfg.ListenAddr); err == nil && port != "" {
			return port
		}
	}
	if r != nil && r.Host != "" {
		host, port, err := net.SplitHostPort(r.Host)
		if err == nil && port != "" && isLoopbackHost(host) {
			return port
		}
	}
	return ""
}

func checkCSRF(r *http.Request, actor model.Actor) error {
	got := r.Header.Get("X-CSRF-Token")
	if got == "" || actor.CSRF == "" || subtle.ConstantTimeCompare([]byte(got), []byte(actor.CSRF)) != 1 {
		return model.E(model.CodeCSRFFailed, "csrf token missing or invalid")
	}
	return nil
}

// isLocalRequest reports whether a request reached the server directly over
// loopback, with no tunnel/proxy forwarding headers. Local tunnels connect from
// loopback too, so forwarding headers must disqualify them.
func isLocalRequest(r *http.Request) bool {
	if r == nil || !isLoopbackRemote(r.RemoteAddr) {
		return false
	}
	for _, h := range []string{
		"Forwarded",
		"X-Forwarded-For",
		"X-Real-Ip",
		"Cf-Connecting-Ip",
		"True-Client-Ip",
		"X-Forwarded-Host",
		"X-Forwarded-Proto",
	} {
		if strings.TrimSpace(r.Header.Get(h)) != "" {
			return false
		}
	}
	return true
}

func isLoopbackRemote(remoteAddr string) bool {
	host, _, err := net.SplitHostPort(remoteAddr)
	if err != nil {
		host = strings.Trim(remoteAddr, "[]")
	}
	return isLoopbackHost(host)
}

func isLoopbackHost(host string) bool {
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(strings.Trim(host, "[]"))
	return ip != nil && ip.IsLoopback()
}
