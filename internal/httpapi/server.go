package httpapi

import (
	"bytes"
	"embed"
	"encoding/json"
	"errors"
	"html"
	"html/template"
	"io"
	"io/fs"
	"net/http"
	"strconv"
	"strings"
	"time"

	"atrium/internal/model"
)

const (
	sessionCookieName = "atr_session"
	maxRequestBody    = 2 << 20
	maxWaitTimeout    = 5 * time.Minute
)

// Config configures the HTTP layer. BaseURL is dynamic so a tunnel URL can be
// updated after startup. SkillMD and RenderMarkdown are injected so this
// package does not depend on sibling domain packages.
type Config struct {
	BaseURL        func() string
	ListenAddr     string
	SkillMD        string
	RenderMarkdown func(string) string
	// IsAdminToken optionally reports whether a token string is the server
	// admin token. Used to reject admin exchange from non-local requests.
	IsAdminToken func(string) bool
}

// Server exposes the Atrium REST, SSE, and embedded Web UI handler.
type Server struct {
	cfg    Config
	svc    model.Service
	mux    *http.ServeMux
	tmpl   *template.Template
	webJS  []byte
	webCSS []byte
}

// New builds the HTTP handler for svc.
func New(cfg Config, svc model.Service) *Server {
	s := &Server{
		cfg:    cfg,
		svc:    svc,
		mux:    http.NewServeMux(),
		tmpl:   indexTemplate,
		webJS:  mustWebFile("app.js"),
		webCSS: mustWebFile("style.css"),
	}
	s.routes()
	return s
}

// Handler returns the root http.Handler.
func (s *Server) Handler() http.Handler { return s.mux }

func (s *Server) routes() {
	m := s.mux

	m.HandleFunc("GET /{$}", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/healthz", http.StatusFound)
	})
	m.HandleFunc("GET /healthz", s.handleHealthz)
	m.HandleFunc("GET /r/{roomID}", s.handleObserverShell)
	m.HandleFunc("GET /join/{roomID}", s.handleJoinPage)
	m.HandleFunc("GET /admin", s.handleAdminShell)
	m.HandleFunc("GET /skill.md", s.handleSkill)
	m.HandleFunc("GET /assets/app.js", s.handleAppJS)
	m.HandleFunc("GET /assets/style.css", s.handleStyleCSS)

	m.HandleFunc("POST /auth/exchange", s.handleExchange)
	m.HandleFunc("GET /api/v1/auth/session", s.handleSession)

	m.HandleFunc("GET /api/v1/room", s.handleRoom)
	m.HandleFunc("GET /api/v1/participants", s.handleParticipants)
	m.HandleFunc("GET /api/v1/humans", s.handleHumans)
	m.HandleFunc("GET /api/v1/threads", s.handleThreads)
	m.HandleFunc("GET /api/v1/messages", s.handleListMessages)
	m.HandleFunc("GET /api/v1/messages/{id}/attachments/{index}", s.handleAttachment)
	m.HandleFunc("GET /api/v1/ui/events", s.handleUIEvents)
	m.HandleFunc("GET /api/v1/events", s.handleAgentEvents)

	m.HandleFunc("POST /api/v1/nudge", s.handleNudge)
	m.HandleFunc("POST /api/v1/participants/{id}/mute", s.handleMute(true))
	m.HandleFunc("POST /api/v1/participants/{id}/unmute", s.handleMute(false))

	m.HandleFunc("POST /api/v1/admin/pause", s.handlePause(true))
	m.HandleFunc("POST /api/v1/admin/unpause", s.handlePause(false))
	m.HandleFunc("POST /api/v1/admin/threads/{threadID}/resume", s.handleResumeThread)
	m.HandleFunc("POST /api/v1/participants/{id}/kick", s.handleKick)
	m.HandleFunc("POST /api/v1/humans/{id}/revoke", s.handleRevokeHuman)
	m.HandleFunc("GET /api/v1/admin/tokens", s.handleListTokens)
	m.HandleFunc("POST /api/v1/admin/tokens", s.handleCreateToken)
	m.HandleFunc("POST /api/v1/admin/tokens/{id}/rotate", s.handleRotateToken)
	m.HandleFunc("POST /api/v1/admin/tokens/{id}/revoke", s.handleRevokeToken)
	m.HandleFunc("GET /api/v1/admin/audit", s.handleAudit)
	m.HandleFunc("GET /api/v1/admin/metrics", s.handleMetrics)
	m.HandleFunc("GET /api/v1/admin/export", s.handleExport)

	m.HandleFunc("POST /api/v1/join", s.handleJoin)
	m.HandleFunc("POST /api/v1/messages", s.handlePostMessage)
	m.HandleFunc("GET /api/v1/wait", s.handleWait)
	m.HandleFunc("POST /api/v1/messages/{id}/status", s.handleStatus)
	m.HandleFunc("POST /api/v1/leave", s.handleLeave)
}

//go:embed web/*
var webFS embed.FS

var (
	indexTemplate = template.Must(template.New("index.html").Parse(string(mustWebFile("index.html"))))
)

func mustWebFile(name string) []byte {
	b, err := fs.ReadFile(webFS, "web/"+name)
	if err != nil {
		panic(err)
	}
	return b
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

func (s *Server) renderMarkdown(body string) string {
	if s.cfg.RenderMarkdown != nil {
		return s.cfg.RenderMarkdown(body)
	}
	return html.EscapeString(body)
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

func decodeJSON[T any](w http.ResponseWriter, r *http.Request) (T, error) {
	var v T
	r.Body = http.MaxBytesReader(w, r.Body, maxRequestBody)
	dec := json.NewDecoder(r.Body)
	if err := dec.Decode(&v); err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			return v, model.E(model.CodePayloadTooLarge, "request body too large")
		}
		if errors.Is(err, io.EOF) {
			return v, model.E(model.CodeBadRequest, "request body is required")
		}
		return v, model.E(model.CodeBadRequest, "invalid JSON body")
	}
	return v, nil
}

func ensureSlice[T any](items []T) []T {
	if items == nil {
		return []T{}
	}
	return items
}

type uiMessage struct {
	model.Message
	BodyHTML string `json:"body_html"`
}

func (s *Server) renderShell(w http.ResponseWriter, page, roomID string) {
	var buf bytes.Buffer
	if err := s.tmpl.Execute(&buf, struct {
		Page   string
		RoomID string
	}{Page: page, RoomID: roomID}); err != nil {
		writeError(w, err)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(buf.Bytes())
}
