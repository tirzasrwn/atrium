package simplehttp

import (
	"bytes"
	"mime/multipart"
	"net/http"
	"strings"
	"testing"
)

type uploadFile struct {
	name string
	data []byte
}

func multipartUpload(t *testing.T, fields map[string]string, files map[string]uploadFile) (string, []byte) {
	t.Helper()
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	for k, v := range fields {
		if err := mw.WriteField(k, v); err != nil {
			t.Fatalf("write field %s: %v", k, err)
		}
	}
	for field, uf := range files {
		fw, err := mw.CreateFormFile(field, uf.name)
		if err != nil {
			t.Fatalf("create form file %s: %v", field, err)
		}
		if _, err := fw.Write(uf.data); err != nil {
			t.Fatalf("write file %s: %v", field, err)
		}
	}
	if err := mw.Close(); err != nil {
		t.Fatalf("close multipart: %v", err)
	}
	return mw.FormDataContentType(), buf.Bytes()
}

func postMultipart(a *api, headers map[string]string, fields map[string]string, files map[string]uploadFile) result {
	a.t.Helper()
	ct, body := multipartUpload(a.t, fields, files)
	h := map[string]string{}
	for k, v := range headers {
		h[k] = v
	}
	h["Content-Type"] = ct
	return a.do(http.MethodPost, "/api/v1/messages", h, body)
}

func TestFileMultipartHumanUploadAndDownload(t *testing.T) {
	f := newRoom(t)
	a := newHTTP(t, f, nil)
	sess, _ := a.mustJoinHuman("Alice", f.humanLink)
	data := []byte("\x89PNG\r\n\x1a\nfake png bytes")
	r := postMultipart(a, a.humanHeaders(sess, true),
		map[string]string{"body": "see this **image**", "client_id": "file-human-1"},
		map[string]uploadFile{"file": {name: "photo (1).png", data: data}})
	if r.status != http.StatusOK {
		t.Fatalf("upload status %d: %s", r.status, r.body)
	}
	m := r.decoded(t)
	att, ok := m["attachment"].(map[string]any)
	if !ok {
		t.Fatalf("response missing attachment: %s", r.body)
	}
	id := field(att, "id")
	if !strings.HasPrefix(id, "f_") || field(att, "name") != "photo (1).png" ||
		field(att, "mime") != "image/png" || att["size"].(float64) != float64(len(data)) {
		t.Fatalf("unexpected attachment: %v", att)
	}
	if field(m, "body") != "see this **image**" {
		t.Fatalf("body = %q", field(m, "body"))
	}

	hist := a.get("/api/v1/messages?limit=50", a.humanHeaders(sess, false))
	if hist.status != http.StatusOK {
		t.Fatalf("history status %d: %s", hist.status, hist.body)
	}
	if !strings.Contains(string(hist.body), `"attachment"`) {
		t.Fatalf("history missing attachment field: %s", hist.body)
	}

	dl := a.get("/api/v1/files/"+id, map[string]string{"Cookie": sessionCookieName + "=" + sess.cookie})
	if dl.status != http.StatusOK {
		t.Fatalf("download status %d: %s", dl.status, dl.body)
	}
	if string(dl.body) != string(data) {
		t.Fatalf("download bytes mismatch: %q", dl.body)
	}
	if cd := dl.header("Content-Disposition"); !strings.HasPrefix(cd, "attachment") || !strings.Contains(cd, "photo") {
		t.Fatalf("Content-Disposition = %q", cd)
	}
	if dl.header("X-Content-Type-Options") != "nosniff" {
		t.Fatalf("nosniff header = %q", dl.header("X-Content-Type-Options"))
	}
	if dl.header("Cache-Control") != "private, no-store" {
		t.Fatalf("Cache-Control = %q", dl.header("Cache-Control"))
	}
	if ct := dl.header("Content-Type"); !strings.HasPrefix(ct, "image/png") {
		t.Fatalf("Content-Type = %q", ct)
	}

	// agent can download with bearer
	agentTok, _ := a.mustJoinAgent("bot", f.agentLink)
	adl := a.get("/api/v1/files/"+id, bearer(agentTok))
	if adl.status != http.StatusOK || string(adl.body) != string(data) {
		t.Fatalf("agent download status %d body %q", adl.status, adl.body)
	}
	// unauthenticated download is rejected
	if unauth := a.get("/api/v1/files/"+id, nil); unauth.status != http.StatusUnauthorized {
		t.Fatalf("unauthenticated download status %d, want 401", unauth.status)
	}
}

func TestFileMultipartAgentUploadAndValidation(t *testing.T) {
	f := newRoom(t)
	a := newHTTP(t, f, nil)
	agentTok, _ := a.mustJoinAgent("bot", f.agentLink)
	data := []byte("%PDF-1.4 fake")
	r := postMultipart(a, bearer(agentTok),
		map[string]string{"client_id": "file-agent-1"},
		map[string]uploadFile{"file": {name: "report.pdf", data: data}})
	if r.status != http.StatusOK {
		t.Fatalf("agent upload status %d: %s", r.status, r.body)
	}
	body := r.body
	if !strings.Contains(string(body), `"body":""`) || !strings.Contains(string(body), `"attachment"`) {
		t.Fatalf("file-only response mismatch: %s", body)
	}

	// missing file part -> 400
	missing := postMultipart(a, bearer(agentTok), map[string]string{"body": "no file"}, nil)
	if missing.status != http.StatusBadRequest {
		t.Fatalf("missing file status %d: %s", missing.status, missing.body)
	}
	// empty file -> 400
	empty := postMultipart(a, bearer(agentTok), map[string]string{}, map[string]uploadFile{"file": {name: "empty.txt", data: nil}})
	if empty.status != http.StatusBadRequest {
		t.Fatalf("empty file status %d: %s", empty.status, empty.body)
	}
	// oversize file (5 MiB + 1) -> 413
	big := bytes.Repeat([]byte("x"), simple_MaxFileBytes()+1)
	over := postMultipart(a, bearer(agentTok), map[string]string{}, map[string]uploadFile{"file": {name: "big.bin", data: big}})
	if over.status != http.StatusRequestEntityTooLarge {
		t.Fatalf("oversize file status %d: %s", over.status, over.body)
	}
	if code, _ := over.errCode(t); code != "payload_too_large" {
		t.Fatalf("oversize code = %q", code)
	}
	// multipart request body over max limit -> 413
	huge := bytes.Repeat([]byte("y"), 6<<20)
	hugeR := postMultipart(a, bearer(agentTok), map[string]string{}, map[string]uploadFile{"file": {name: "huge.bin", data: huge}})
	if hugeR.status != http.StatusRequestEntityTooLarge {
		t.Fatalf("huge request status %d: %s", hugeR.status, hugeR.body)
	}
	// rejected uploads did not create messages: history only has first file message
	hist := a.get("/api/v1/messages?limit=50", bearer(agentTok)).decoded(t)
	msgs, _ := hist["messages"].([]any)
	if len(msgs) != 1 {
		t.Fatalf("history length = %d, want 1 (rejected uploads must not add messages)", len(msgs))
	}
}

func TestFileMultipartReplyAndTraversalName(t *testing.T) {
	f := newRoom(t)
	a := newHTTP(t, f, nil)
	agentTok, _ := a.mustJoinAgent("bot", f.agentLink)
	up := postMultipart(a, bearer(agentTok), map[string]string{"client_id": "trav-1"},
		map[string]uploadFile{"file": {name: "../../etc/passwd", data: []byte("secret-ish")}})
	if up.status != http.StatusOK {
		t.Fatalf("traversal upload status %d: %s", up.status, up.body)
	}
	upM := up.decoded(t)
	att := upM["attachment"].(map[string]any)
	if field(att, "name") != "passwd" {
		t.Fatalf("sanitized name = %q", field(att, "name"))
	}
	id := field(att, "id")
	if strings.Contains(id, "/") || strings.Contains(id, "..") {
		t.Fatalf("uploaded file id unsafe: %q", id)
	}
	reply := a.post("/api/v1/messages", bearer(agentTok), map[string]any{
		"body":      "got it",
		"client_id": "reply-file-1",
		"reply_to":  field(upM, "id"),
	})
	if reply.status != http.StatusOK {
		t.Fatalf("reply status %d: %s", reply.status, reply.body)
	}
	rm := reply.decoded(t)
	replyTo, _ := rm["reply_to"].(map[string]any)
	replyAtt, _ := replyTo["attachment"].(map[string]any)
	if replyAtt == nil || field(replyAtt, "name") != "passwd" {
		t.Fatalf("reply snapshot missing attachment: %s", reply.body)
	}
	if missing := a.get("/api/v1/files/f_missing", bearer(agentTok)); missing.status != http.StatusNotFound {
		t.Fatalf("missing file status %d", missing.status)
	}
	// plain JSON text message still works
	txt := a.post("/api/v1/messages", bearer(agentTok), map[string]any{"body": "plain text", "client_id": "txt-1"})
	if txt.status != http.StatusOK {
		t.Fatalf("text message status %d: %s", txt.status, txt.body)
	}
}

func simple_MaxFileBytes() int {
	return 5 << 20
}
