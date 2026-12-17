package httpapi

import (
	"context"
	"io"
	"net/http"

	"atrium/internal/model"
)

func (s *Server) handlePause(paused bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		actor, _, err := s.requireAdmin(r, true)
		if err != nil {
			writeError(w, err)
			return
		}
		if err := s.svc.PauseRoom(r.Context(), actor, paused); err != nil {
			writeError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true})
	}
}

func (s *Server) handleResumeThread(w http.ResponseWriter, r *http.Request) {
	actor, _, err := s.requireAdmin(r, true)
	if err != nil {
		writeError(w, err)
		return
	}
	if err := s.svc.ResumeThread(r.Context(), actor, r.PathValue("threadID")); err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleKick(w http.ResponseWriter, r *http.Request) {
	actor, _, err := s.requireAdmin(r, true)
	if err != nil {
		writeError(w, err)
		return
	}
	if err := s.svc.Kick(r.Context(), actor, r.PathValue("id")); err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleRevokeHuman(w http.ResponseWriter, r *http.Request) {
	actor, _, err := s.requireAdmin(r, true)
	if err != nil {
		writeError(w, err)
		return
	}
	if err := s.svc.RevokeHuman(r.Context(), actor, r.PathValue("id")); err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleListTokens(w http.ResponseWriter, r *http.Request) {
	actor, _, err := s.requireAdmin(r, false)
	if err != nil {
		writeError(w, err)
		return
	}
	tokens, err := s.svc.ListTokens(r.Context(), actor)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"tokens": ensureSlice(tokens)})
}

func (s *Server) handleCreateToken(w http.ResponseWriter, r *http.Request) {
	actor, _, err := s.requireAdmin(r, true)
	if err != nil {
		writeError(w, err)
		return
	}
	req, err := decodeJSON[model.CreateTokenRequest](w, r)
	if err != nil {
		writeError(w, err)
		return
	}
	issued, err := s.svc.CreateToken(r.Context(), actor, req)
	if err != nil {
		writeError(w, err)
		return
	}
	if err := s.fillTokenLink(r.Context(), &issued); err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, issued)
}

func (s *Server) handleRotateToken(w http.ResponseWriter, r *http.Request) {
	actor, _, err := s.requireAdmin(r, true)
	if err != nil {
		writeError(w, err)
		return
	}
	issued, err := s.svc.RotateToken(r.Context(), actor, r.PathValue("id"))
	if err != nil {
		writeError(w, err)
		return
	}
	if err := s.fillTokenLink(r.Context(), &issued); err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, issued)
}

func (s *Server) fillTokenLink(ctx context.Context, issued *model.IssuedToken) error {
	if issued.Link != "" {
		return nil
	}
	room, err := s.svc.Room(ctx)
	if err != nil {
		return err
	}
	issued.Link = s.baseURL() + "/r/" + room.ID + "#" + issued.Secret
	if issued.Kind == model.TokenKindAgent {
		issued.Link = s.baseURL() + "/join/" + room.ID + "#" + issued.Secret
	}
	return nil
}

func (s *Server) handleRevokeToken(w http.ResponseWriter, r *http.Request) {
	actor, _, err := s.requireAdmin(r, true)
	if err != nil {
		writeError(w, err)
		return
	}
	if err := s.svc.RevokeToken(r.Context(), actor, r.PathValue("id")); err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleAudit(w http.ResponseWriter, r *http.Request) {
	actor, _, err := s.requireAdmin(r, false)
	if err != nil {
		writeError(w, err)
		return
	}
	entries, err := s.svc.AuditLog(r.Context(), actor)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"entries": ensureSlice(entries)})
}

func (s *Server) handleMetrics(w http.ResponseWriter, r *http.Request) {
	actor, _, err := s.requireAdmin(r, false)
	if err != nil {
		writeError(w, err)
		return
	}
	metrics, err := s.svc.Metrics(r.Context(), actor)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, metrics)
}

func (s *Server) handleExport(w http.ResponseWriter, r *http.Request) {
	_, _, err := s.requireAdmin(r, false)
	if err != nil {
		writeError(w, err)
		return
	}
	md, err := s.svc.ExportMarkdown(r.Context())
	if err != nil {
		writeError(w, err)
		return
	}
	w.Header().Set("Content-Type", "text/markdown; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_, _ = io.WriteString(w, md)
}
