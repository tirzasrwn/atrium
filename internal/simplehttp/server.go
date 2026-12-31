// Package simplehttp serves the Atrium v1-simple chat room over HTTP: the
// embedded chat UI shell, agent onboarding/skill pages, and the JSON REST +
// SSE API with cookie (human) and bearer (agent) authentication.
package simplehttp

import (
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"

	"atrium/internal/keep"
	"atrium/internal/model"
	"atrium/internal/security"
	"atrium/internal/simple"
)

const (
	sessionCookieName = "atrium_session"
	// maxRequestBody bounds every decoded JSON body.
	maxRequestBody = 64 << 10
	// defaultJSONBodyTimeout bounds request-body reads for JSON endpoints.
	defaultJSONBodyTimeout = 15 * time.Second
	// defaultMultipartBodyTimeout bounds request-body reads for uploads.
	defaultMultipartBodyTimeout = 2 * time.Minute
	// defaultMaxConcurrentUploads caps simultaneous multipart upload handlers.
	defaultMaxConcurrentUploads = 4
	// defaultMaxStreamsPerMember caps active WS/SSE streams per member.
	defaultMaxStreamsPerMember = 8
	// defaultMaxStreamsTotal caps active WS/SSE streams across the server.
	defaultMaxStreamsTotal = 256
	// defaultWSPongWait is the WS read/pong deadline.
	defaultWSPongWait = 60 * time.Second
	// defaultWSPingPeriod is the interval between server WS pings.
	defaultWSPingPeriod = 20 * time.Second
	// defaultSSEWriteTimeout bounds each SSE write/flush.
	defaultSSEWriteTimeout = 10 * time.Second
	// defaultSSEHeartbeatInterval is the interval between SSE comment pings.
	defaultSSEHeartbeatInterval = 15 * time.Second
)

// Config configures the HTTP layer.
type Config struct {
	// BaseURL is dynamic so a tunnel URL can be updated after startup.
	// It falls back to http://<ListenAddr>.
	BaseURL func() string
	// ListenAddr is the local listener address (host:port); its port
	// whitelists the loopback Origin set.
	ListenAddr string
	SkillMD    string
	// SkillMD is optional; defaults to the embedded brief.
	// JSONBodyTimeout bounds request-body reads for JSON endpoints; zero uses
	// a default.
	JSONBodyTimeout time.Duration
	// MultipartBodyTimeout bounds request-body reads for multipart uploads;
	// zero uses a default.
	MultipartBodyTimeout time.Duration
	// MaxConcurrentUploads limits simultaneous multipart uploads; zero uses a
	// default.
	MaxConcurrentUploads int
	// MaxStreamsPerMember limits active WS/SSE streams per member; zero uses a
	// default.
	MaxStreamsPerMember int
	// MaxStreamsTotal limits active WS/SSE streams across the server; zero uses
	// a default.
	MaxStreamsTotal int
	// WSPongWait is the maximum time without a pong before a WS is closed; zero
	// uses a default.
	WSPongWait time.Duration
	// WSPingPeriod is the interval between server WS pings; zero uses a default.
	WSPingPeriod time.Duration
	// SSEWriteTimeout bounds each SSE write/flush; zero uses a default.
	SSEWriteTimeout time.Duration
	// SSEHeartbeatInterval is the interval between SSE comment heartbeats; zero
	// uses a default.
	SSEHeartbeatInterval time.Duration
	// CSRFSecret is the stable HMAC key used to derive CSRF tokens from session
	// tokens. Empty falls back to a random per-process secret for tests.
	CSRFSecret []byte
	// Keep, when set, enables the human-only Keep/Unkeep endpoints and the
	// kept_as field in room session responses.
	Keep *keep.Manager
}

// Server exposes the simple room HTTP handler.
type Server struct {
	cfg                  Config
	svc                  *simple.Service
	csrfSecret           []byte
	mux                  *http.ServeMux
	jsonBodyTimeout      time.Duration
	multipartBodyTimeout time.Duration
	uploadSlots          chan struct{}
	streams              *streamLimiter
	limits               *rateLimiter
	wsPongWait           time.Duration
	wsPingPeriod         time.Duration
	sseWriteTimeout      time.Duration
	sseHeartbeatInterval time.Duration
	pendingFn            func(memberID string) []simple.Message
	routeInfo            []httpRoute
}

type httpRoute struct {
	method  string
	pattern string
}

func (s *Server) pendingMessages(memberID string) []simple.Message {
	if s.pendingFn != nil {
		return s.pendingFn(memberID)
	}
	return s.svc.PendingMessages(memberID)
}

// New builds the HTTP handler for the room service.
func New(cfg Config, svc *simple.Service) *Server {
	bodyTimeout := cfg.JSONBodyTimeout
	if bodyTimeout <= 0 {
		bodyTimeout = defaultJSONBodyTimeout
	}
	multipartTimeout := cfg.MultipartBodyTimeout
	if multipartTimeout <= 0 {
		multipartTimeout = defaultMultipartBodyTimeout
	}
	maxUploads := cfg.MaxConcurrentUploads
	if maxUploads <= 0 {
		maxUploads = defaultMaxConcurrentUploads
	}
	maxPerMember := cfg.MaxStreamsPerMember
	if maxPerMember <= 0 {
		maxPerMember = defaultMaxStreamsPerMember
	}
	maxTotal := cfg.MaxStreamsTotal
	if maxTotal <= 0 {
		maxTotal = defaultMaxStreamsTotal
	}
	wsPongWait := cfg.WSPongWait
	if wsPongWait <= 0 {
		wsPongWait = defaultWSPongWait
	}
	wsPingPeriod := cfg.WSPingPeriod
	if wsPingPeriod <= 0 {
		wsPingPeriod = defaultWSPingPeriod
	}
	if wsPingPeriod >= wsPongWait {
		wsPingPeriod = wsPongWait / 2
	}
	sseWriteTimeout := cfg.SSEWriteTimeout
	if sseWriteTimeout <= 0 {
		sseWriteTimeout = defaultSSEWriteTimeout
	}
	sseHeartbeat := cfg.SSEHeartbeatInterval
	if sseHeartbeat <= 0 {
		sseHeartbeat = defaultSSEHeartbeatInterval
	}
	csrfSecret := cfg.CSRFSecret
	if len(csrfSecret) > 0 {
		csrfSecret = append([]byte(nil), csrfSecret...)
	} else {
		csrfSecret = newCSRFSecret()
	}
	s := &Server{
		cfg:                  cfg,
		svc:                  svc,
		csrfSecret:           csrfSecret,
		mux:                  http.NewServeMux(),
		jsonBodyTimeout:      bodyTimeout,
		multipartBodyTimeout: multipartTimeout,
		uploadSlots:          make(chan struct{}, maxUploads),
		streams:              newStreamLimiter(maxPerMember, maxTotal),
		limits:               defaultRateLimiter(),
		wsPongWait:           wsPongWait,
		wsPingPeriod:         wsPingPeriod,
		sseWriteTimeout:      sseWriteTimeout,
		sseHeartbeatInterval: sseHeartbeat,
	}
	s.routes()
	return s
}

// Handler returns the root http.Handler with security and cache headers.
func (s *Server) Handler() http.Handler {
	return s.securityHeaders(s.cacheHeaders(s.mux))
}

func (s *Server) route(pattern string, h http.HandlerFunc) {
	s.mux.HandleFunc(pattern, h)
	method, path, ok := strings.Cut(pattern, " ")
	if ok {
		s.routeInfo = append(s.routeInfo, httpRoute{method: method, pattern: path})
	}
}

func (s *Server) routes() {
	s.route("GET /chat", s.handleChat)
	s.route("GET /agent", s.handleAgent)
	s.route("GET /skill.md", s.handleSkill)
	s.route("GET /healthz", s.handleHealthz)
	s.route("GET /app.js", s.handleAppJS)
	s.route("GET /app.css", s.handleAppCSS)
	s.route("GET /app-font.woff2", s.handleAppFont)
	s.route("GET /app-mermaid.js", s.handleAppMermaid)

	s.route("POST /api/v1/join", s.handleJoin)
	s.route("GET /api/v1/auth/session", s.handleSession)
	s.route("GET /api/v1/messages", s.handleListMessages)
	s.route("POST /api/v1/messages", s.handlePostMessage)
	s.route("PATCH /api/v1/messages/{id}", s.handleEditMessage)
	s.route("DELETE /api/v1/messages/{id}", s.handleDeleteMessage)
	s.route("GET /api/v1/files/{id}", s.handleGetFile)
	s.route("GET /api/v1/ws", s.handleWS)
	s.route("GET /api/v1/events", s.handleEvents)
	s.route("GET /api/v1/wait", s.handleWait)
	s.route("POST /api/v1/heartbeat", s.handleHeartbeat)
	s.route("POST /api/v1/typing", s.handleTyping)
	s.route("POST /api/v1/ack", s.handleAck)
	s.route("GET /api/v1/participants", s.handleParticipants)
	s.route("POST /api/v1/participants/{id}/kick", s.handleKick)
	s.route("POST /api/v1/participants/{id}/claim", s.handleClaim)
	s.route("POST /api/v1/leave", s.handleLeave)
	s.route("POST /api/v1/keep", s.handleKeep)
	s.route("DELETE /api/v1/keep", s.handleUnkeep)

	// Everything else is a JSON 404 (or JSON 405 for a known path), including legacy routes.
	s.mux.HandleFunc("/", s.handleNotFound)
}

func matchRoutePattern(pattern, path string) bool {
	ps := strings.Split(strings.TrimPrefix(pattern, "/"), "/")
	xs := strings.Split(strings.TrimPrefix(path, "/"), "/")
	if len(ps) != len(xs) {
		return false
	}
	for i := range ps {
		if strings.HasPrefix(ps[i], "{") && strings.HasSuffix(ps[i], "}") {
			if xs[i] == "" {
				return false
			}
			continue
		}
		if ps[i] != xs[i] {
			return false
		}
	}
	return true
}

func (s *Server) allowedMethods(path string) []string {
	allowed := map[string]bool{}
	for _, rt := range s.routeInfo {
		if !matchRoutePattern(rt.pattern, path) {
			continue
		}
		allowed[rt.method] = true
		if rt.method == http.MethodGet {
			allowed[http.MethodHead] = true
		}
	}
	if len(allowed) == 0 {
		return nil
	}
	order := []string{http.MethodGet, http.MethodHead, http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete, http.MethodOptions}
	out := make([]string, 0, len(allowed))
	for _, method := range order {
		if allowed[method] {
			out = append(out, method)
			delete(allowed, method)
		}
	}
	for method := range allowed {
		out = append(out, method)
	}
	return out
}

func (s *Server) handleNotFound(w http.ResponseWriter, r *http.Request) {
	if allowed := s.allowedMethods(r.URL.Path); len(allowed) > 0 {
		w.Header().Set("Allow", strings.Join(allowed, ", "))
		writeError(w, model.E(model.CodeMethodNotAllowed, "method not allowed"))
		return
	}
	writeError(w, model.E(model.CodeNotFound, "route not found"))
}

func (s *Server) baseURL() string {
	if s.cfg.BaseURL != nil {
		if v := strings.TrimSpace(s.cfg.BaseURL()); v != "" {
			return strings.TrimRight(v, "/")
		}
	}
	if s.cfg.ListenAddr != "" {
		return "http://" + strings.TrimRight(s.cfg.ListenAddr, "/")
	}
	return ""
}

// secureCookies mirrors the base URL scheme: Secure iff the room is served
// over https (a tunnel).
func (s *Server) secureCookies() bool {
	return strings.HasPrefix(strings.ToLower(s.baseURL()), "https://")
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeError(w http.ResponseWriter, err error) {
	var me *model.Error
	if errors.As(err, &me) && me != nil {
		if me.Code == "" {
			me = &model.Error{Code: model.CodeInternal, Message: "internal server error"}
		}
		if me.RetryAfter > 0 {
			w.Header().Set("Retry-After", strconv.Itoa(me.RetryAfter))
		}
		writeJSON(w, model.StatusForCode(me.Code), me)
		return
	}
	writeJSON(w, http.StatusInternalServerError, &model.Error{
		Code:    model.CodeInternal,
		Message: "internal server error",
	})
}

func requireJSONContentType(r *http.Request) error {
	ct := r.Header.Get("Content-Type")
	if strings.TrimSpace(ct) == "" {
		return model.E(model.CodeUnsupportedMediaType, "Content-Type must be application/json")
	}
	mediaType, _, err := mime.ParseMediaType(ct)
	if err != nil || !strings.EqualFold(mediaType, "application/json") {
		return model.E(model.CodeUnsupportedMediaType, "Content-Type must be application/json")
	}
	return nil
}

func isReadTimeout(err error) bool {
	var netErr net.Error
	return errors.As(err, &netErr) && netErr.Timeout()
}

func jsonBodyError(err error) error {
	var maxErr *http.MaxBytesError
	if errors.As(err, &maxErr) {
		return model.E(model.CodePayloadTooLarge, "request body too large")
	}
	if errors.Is(err, io.EOF) {
		return model.E(model.CodeBadRequest, "request body is required")
	}
	if isReadTimeout(err) {
		return model.E(model.CodeRequestTimeout, "request body read timed out")
	}
	return model.E(model.CodeBadRequest, "invalid JSON body")
}

func (s *Server) decodeJSON[T any](w http.ResponseWriter, r *http.Request) (T, error) {
	var v T
	if err := requireJSONContentType(r); err != nil {
		return v, err
	}
	rc := http.NewResponseController(w)
	_ = rc.SetReadDeadline(time.Now().Add(s.jsonBodyTimeout))
	defer func() { _ = rc.SetReadDeadline(time.Time{}) }()

	r.Body = http.MaxBytesReader(w, r.Body, maxRequestBody)
	dec := json.NewDecoder(r.Body)
	if err := dec.Decode(&v); err != nil {
		return v, jsonBodyError(err)
	}
	var trailing any
	if err := dec.Decode(&trailing); !errors.Is(err, io.EOF) {
		if err == nil {
			return v, model.E(model.CodeBadRequest, "unexpected data after JSON body")
		}
		return v, jsonBodyError(err)
	}
	return v, nil
}

func ensureSlice[T any](items []T) []T {
	if items == nil {
		return []T{}
	}
	return items
}

// newCSRFSecret seeds a random per-process HMAC key used to derive human CSRF
// tokens from session tokens; no CSRF state is stored.
func newCSRFSecret() []byte {
	tok, err := security.RandomToken(24)
	if err != nil {
		tok = time.Now().Format(time.RFC3339Nano)
	}
	return []byte(tok)
}
