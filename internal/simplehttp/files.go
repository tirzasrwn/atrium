package simplehttp

import (
	"errors"
	"io"
	"mime"
	"net/http"
	"strings"
	"time"

	"atrium/internal/model"
	"atrium/internal/simple"
)

// maxMultipartRequestBytes allows the 5 MiB file plus bounded form overhead.
const maxMultipartRequestBytes = simple.MaxFileBytes + (1 << 20)

func isMultipartContentType(r *http.Request) bool {
	mediaType, params, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || !strings.EqualFold(mediaType, "multipart/form-data") {
		return false
	}
	return strings.TrimSpace(params["boundary"]) != ""
}

func (s *Server) handlePostMultipartMessage(w http.ResponseWriter, r *http.Request, q requestor) {
	select {
	case s.uploadSlots <- struct{}{}:
		defer func() { <-s.uploadSlots }()
	default:
		writeError(w, model.RateLimit(model.CodeRateLimited, 1, "too many concurrent uploads; retry later"))
		return
	}
	rc := http.NewResponseController(w)
	_ = rc.SetReadDeadline(time.Now().Add(s.multipartBodyTimeout))
	defer func() { _ = rc.SetReadDeadline(time.Time{}) }()

	r.Body = http.MaxBytesReader(w, r.Body, maxMultipartRequestBytes)
	if err := r.ParseMultipartForm(256 << 10); err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			writeError(w, model.E(model.CodePayloadTooLarge, "request body too large"))
			return
		}
		if isReadTimeout(err) {
			writeError(w, model.E(model.CodeRequestTimeout, "request body read timed out"))
			return
		}
		writeError(w, model.E(model.CodeBadRequest, "invalid multipart body"))
		return
	}
	defer r.MultipartForm.RemoveAll()
	file, hdr, err := r.FormFile("file")
	if err != nil {
		writeError(w, model.E(model.CodeBadRequest, "file is required"))
		return
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, simple.MaxFileBytes+1))
	if err != nil {
		if isReadTimeout(err) {
			writeError(w, model.E(model.CodeRequestTimeout, "request body read timed out"))
			return
		}
		writeError(w, model.E(model.CodeBadRequest, "could not read file"))
		return
	}
	if len(data) > simple.MaxFileBytes {
		writeError(w, model.E(model.CodePayloadTooLarge, "file is too large (max %d bytes)", simple.MaxFileBytes))
		return
	}
	msg, err := s.svc.PostFileMessage(q.member, r.FormValue("body"), r.FormValue("client_id"), r.FormValue("reply_to"), hdr.Filename, data)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, msg)
}

func (s *Server) handleGetFile(w http.ResponseWriter, r *http.Request) {
	q, err := s.authenticate(r)
	if err != nil {
		writeError(w, err)
		return
	}
	id := r.PathValue("id")
	att, f, err := s.svc.OpenAttachment(q.member, id)
	if err != nil {
		writeError(w, err)
		return
	}
	defer f.Close()
	ct := strings.TrimSpace(att.MIME)
	if ct == "" {
		ct = "application/octet-stream"
	}
	w.Header().Set("Content-Type", ct)
	cd := "attachment"
	if v := mime.FormatMediaType("attachment", map[string]string{"filename": att.Name}); v != "" {
		cd = v
	}
	w.Header().Set("Content-Disposition", cd)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "private, no-store")
	http.ServeContent(w, r, att.Name, time.Time{}, f)
}
