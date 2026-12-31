package simplehttp

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

func requestJSON(a *api, method, path string, headers map[string]string, body any) result {
	a.t.Helper()
	var raw []byte
	var err error
	if body != nil {
		raw, err = json.Marshal(body)
		if err != nil {
			a.t.Fatalf("marshal: %v", err)
		}
	}
	h := map[string]string{}
	for k, v := range headers {
		h[k] = v
	}
	if body != nil {
		if _, ok := h["Content-Type"]; !ok {
			h["Content-Type"] = "application/json"
		}
	}
	return a.do(method, path, h, raw)
}

func patchMessage(a *api, id string, headers map[string]string, body any) result {
	a.t.Helper()
	return requestJSON(a, http.MethodPatch, "/api/v1/messages/"+id, headers, body)
}

func deleteMessage(a *api, id string, headers map[string]string) result {
	a.t.Helper()
	return a.do(http.MethodDelete, "/api/v1/messages/"+id, headers, nil)
}

func TestEditHTTPHumanCookieFlow(t *testing.T) {
	f := newRoom(t)
	a := newHTTP(t, f, nil)
	alice, _ := a.mustJoinHuman("Alice", f.humanLink)
	bob, _ := a.mustJoinHuman("Bob", f.humanLink)
	atok, amember := a.mustJoinAgent("Bot", f.agentLink)
	claim := a.post("/api/v1/participants/"+field(amember, "id")+"/claim", a.humanHeaders(alice, true), map[string]any{})
	if claim.status != http.StatusOK {
		t.Fatalf("claim: %d %s", claim.status, claim.body)
	}

	root := a.post("/api/v1/messages", a.humanHeaders(alice, true), map[string]any{"body": "original", "client_id": "c1"})
	if root.status != http.StatusOK {
		t.Fatalf("post root: %d %s", root.status, root.body)
	}
	rootMsg := root.decoded(t)
	rootID := field(rootMsg, "id")
	createdAt := field(rootMsg, "created_at")

	// Missing Origin and missing CSRF use existing UI write errors.
	r := patchMessage(a, rootID, map[string]string{
		"Cookie":       sessionCookieName + "=" + alice.cookie,
		"X-CSRF-Token": alice.csrf,
		"Content-Type": "application/json",
	}, map[string]any{"body": "nope"})
	if r.status != http.StatusForbidden {
		t.Fatalf("missing origin status = %d: %s", r.status, r.body)
	}
	if code, _ := r.errCode(t); code != "origin_not_allowed" {
		t.Fatalf("missing origin code = %q", code)
	}
	r = patchMessage(a, rootID, a.humanHeaders(alice, false), map[string]any{"body": "nope"})
	if r.status != http.StatusForbidden {
		t.Fatalf("missing csrf status = %d: %s", r.status, r.body)
	}
	if code, _ := r.errCode(t); code != "csrf_failed" {
		t.Fatalf("missing csrf code = %q", code)
	}

	// Non-author and claimed owner cannot edit another member's message.
	if r = patchMessage(a, rootID, a.humanHeaders(bob, true), map[string]any{"body": "hijack"}); r.status != http.StatusForbidden {
		t.Fatalf("non-author edit status = %d: %s", r.status, r.body)
	}
	if code, _ := r.errCode(t); code != "forbidden" {
		t.Fatalf("non-author edit code = %q", code)
	}
	agentMsg := a.post("/api/v1/messages", bearer(atok), map[string]any{"body": "agent text", "client_id": "a1"})
	if agentMsg.status != http.StatusOK {
		t.Fatalf("agent post: %d %s", agentMsg.status, agentMsg.body)
	}
	agentMsgID := field(agentMsg.decoded(t), "id")
	if r = patchMessage(a, agentMsgID, a.humanHeaders(alice, true), map[string]any{"body": "owner edit"}); r.status != http.StatusForbidden {
		t.Fatalf("claimed owner edit agent message status = %d: %s", r.status, r.body)
	}

	// Author edits own message.
	r = patchMessage(a, rootID, a.humanHeaders(alice, true), map[string]any{"body": "  fixed text  "})
	if r.status != http.StatusOK {
		t.Fatalf("edit status = %d: %s", r.status, r.body)
	}
	edited := r.decoded(t)
	if field(edited, "body") != "fixed text" {
		t.Fatalf("edited body = %q", field(edited, "body"))
	}
	if field(edited, "id") != rootID || field(edited, "from_id") != field(rootMsg, "from_id") ||
		field(edited, "created_at") != createdAt || field(edited, "edited_at") == "" {
		t.Fatalf("edited message fields = %v", edited)
	}
	if _, ok := edited["deleted_at"]; ok {
		t.Fatalf("edited message unexpectedly has deleted_at: %v", edited)
	}

	// Agent bearer edits its own message without CSRF/Origin.
	r = patchMessage(a, agentMsgID, bearer(atok), map[string]any{"body": "agent fixed"})
	if r.status != http.StatusOK {
		t.Fatalf("agent edit status = %d: %s", r.status, r.body)
	}
	if field(r.decoded(t), "body") != "agent fixed" || field(r.decoded(t), "edited_at") == "" {
		t.Fatalf("agent edited response = %s", r.body)
	}
	if r = patchMessage(a, rootID, bearer(atok), map[string]any{"body": "agent hijack"}); r.status != http.StatusForbidden {
		t.Fatalf("agent editing human message status = %d: %s", r.status, r.body)
	}

	// Invalid body and strict JSON errors.
	for _, tc := range []struct {
		name string
		body any
	}{
		{"empty", map[string]any{"body": "   "}},
		{"too large", map[string]any{"body": strings.Repeat("x", 16385)}},
	} {
		if r = patchMessage(a, rootID, a.humanHeaders(alice, true), tc.body); r.status != http.StatusBadRequest {
			t.Fatalf("%s edit status = %d: %s", tc.name, r.status, r.body)
		}
	}
	invalidJSON := a.do(http.MethodPatch, "/api/v1/messages/"+rootID, map[string]string{
		"Cookie":       sessionCookieName + "=" + alice.cookie,
		"Origin":       testBase,
		"X-CSRF-Token": alice.csrf,
		"Content-Type": "application/json",
	}, []byte("{not json"))
	if invalidJSON.status != http.StatusBadRequest {
		t.Fatalf("invalid JSON edit status = %d: %s", invalidJSON.status, invalidJSON.body)
	}
	if r = patchMessage(a, "m_unknown", a.humanHeaders(alice, true), map[string]any{"body": "x"}); r.status != http.StatusNotFound {
		t.Fatalf("unknown edit status = %d: %s", r.status, r.body)
	}

	hist := a.get("/api/v1/messages?limit=50", bearer(atok))
	if hist.status != http.StatusOK {
		t.Fatalf("history: %d", hist.status)
	}
	msgs, _ := hist.decoded(t)["messages"].([]any)
	if len(msgs) != 2 {
		t.Fatalf("history length = %d, want 2", len(msgs))
	}
	first := msgs[0].(map[string]any)
	if field(first, "body") != "fixed text" || field(first, "edited_at") == "" {
		t.Fatalf("history edited message = %v", first)
	}
	if field(msgs[1].(map[string]any), "body") != "agent fixed" {
		t.Fatalf("history agent message = %v", msgs[1])
	}

	// Delete requires the same author and UI-write checks.
	if r = deleteMessage(a, rootID, a.humanHeaders(bob, true)); r.status != http.StatusForbidden {
		t.Fatalf("non-author delete status = %d: %s", r.status, r.body)
	}
	if r = deleteMessage(a, rootID, a.humanHeaders(alice, false)); r.status != http.StatusForbidden {
		t.Fatalf("delete missing csrf status = %d: %s", r.status, r.body)
	}
	if r = deleteMessage(a, "m_unknown", a.humanHeaders(alice, true)); r.status != http.StatusNotFound {
		t.Fatalf("unknown delete status = %d: %s", r.status, r.body)
	}
}

func TestDeleteHTTPFlow(t *testing.T) {
	f := newRoom(t)
	a := newHTTP(t, f, nil)
	alice, _ := a.mustJoinHuman("Alice", f.humanLink)
	bob, _ := a.mustJoinHuman("Bob", f.humanLink)

	up := postMultipart(a, a.humanHeaders(alice, true),
		map[string]string{"body": "delete this secret", "client_id": "f1"},
		map[string]uploadFile{"file": {name: "secret.txt", data: []byte("secret bytes")}})
	if up.status != http.StatusOK {
		t.Fatalf("upload: %d %s", up.status, up.body)
	}
	upMsg := up.decoded(t)
	id := field(upMsg, "id")
	attID := field(upMsg["attachment"].(map[string]any), "id")
	reply := a.post("/api/v1/messages", a.humanHeaders(bob, true), map[string]any{"body": "quoting", "client_id": "r1", "reply_to": id})
	if reply.status != http.StatusOK {
		t.Fatalf("reply: %d %s", reply.status, reply.body)
	}

	if r := deleteMessage(a, id, a.humanHeaders(bob, true)); r.status != http.StatusForbidden {
		t.Fatalf("non-author delete status = %d: %s", r.status, r.body)
	}
	r := deleteMessage(a, id, a.humanHeaders(alice, true))
	if r.status != http.StatusOK {
		t.Fatalf("delete status = %d: %s", r.status, r.body)
	}
	tomb := r.decoded(t)
	if field(tomb, "body") != "" || field(tomb, "deleted_at") == "" {
		t.Fatalf("delete response = %v", tomb)
	}
	if _, ok := tomb["attachment"]; ok {
		t.Fatalf("tombstone leaked attachment: %v", tomb)
	}
	if field(tomb, "id") != id || field(tomb, "seq") != field(upMsg, "seq") {
		t.Fatalf("tombstone identity changed: %v", tomb)
	}
	deletedAt := field(tomb, "deleted_at")

	// Second delete is idempotent with unchanged deleted_at.
	second := deleteMessage(a, id, a.humanHeaders(alice, true))
	if second.status != http.StatusOK {
		t.Fatalf("second delete status = %d: %s", second.status, second.body)
	}
	if field(second.decoded(t), "deleted_at") != deletedAt {
		t.Fatalf("second delete changed deleted_at: %s", second.body)
	}

	// Editing a deleted message returns 409 message_deleted.
	edit := patchMessage(a, id, a.humanHeaders(alice, true), map[string]any{"body": "resurrect"})
	if edit.status != http.StatusConflict {
		t.Fatalf("edit deleted status = %d: %s", edit.status, edit.body)
	}
	if code, _ := edit.errCode(t); code != "message_deleted" {
		t.Fatalf("edit deleted code = %q", code)
	}
	// Replying to a deleted message returns 404.
	if rep := a.post("/api/v1/messages", a.humanHeaders(bob, true), map[string]any{"body": "late reply", "client_id": "r2", "reply_to": id}); rep.status != http.StatusNotFound {
		t.Fatalf("reply to deleted status = %d: %s", rep.status, rep.body)
	}

	// Attachment download and history leak nothing.
	dl := a.get("/api/v1/files/"+attID, map[string]string{"Cookie": sessionCookieName + "=" + alice.cookie})
	if dl.status != http.StatusNotFound {
		t.Fatalf("deleted attachment download status = %d, want 404: %s", dl.status, dl.body)
	}
	hist := a.get("/api/v1/messages?limit=50", bearer(mustAgent(t, a, f)))
	msgs, _ := hist.decoded(t)["messages"].([]any)
	if len(msgs) != 2 {
		t.Fatalf("history length = %d, want 2", len(msgs))
	}
	first := msgs[0].(map[string]any)
	if field(first, "body") != "" || field(first, "deleted_at") == "" {
		t.Fatalf("history tombstone = %v", first)
	}
	if _, ok := first["attachment"]; ok {
		t.Fatalf("history tombstone leaked attachment: %v", first)
	}
	ref, _ := msgs[1].(map[string]any)["reply_to"].(map[string]any)
	if field(ref, "body") != "" || ref["deleted"] != true {
		t.Fatalf("history reply snapshot = %v", ref)
	}
	if _, ok := ref["attachment"]; ok {
		t.Fatalf("history reply snapshot leaked attachment: %v", ref)
	}
	if strings.Contains(string(hist.body), "secret.txt") || strings.Contains(string(hist.body), attID) {
		t.Fatalf("history leaked deleted attachment: %s", hist.body)
	}
}

func mustAgent(t *testing.T, a *api, f *roomFixture) string {
	t.Helper()
	tok, _ := a.mustJoinAgent("Watcher", f.agentLink)
	return tok
}

func TestEditDeleteWSMessageUpdateEvents(t *testing.T) {
	f := newRoom(t)
	a := newHTTP(t, f, nil)
	alice, _ := a.mustJoinHuman("Alice", f.humanLink)
	atok, amember := a.mustJoinAgent("Bee", f.agentLink)
	h := http.Header{}
	h.Set("Authorization", "Bearer "+atok)
	conn, resp, err := wsDial(t, a, "/api/v1/ws", h)
	if err != nil {
		status := 0
		if resp != nil {
			status = resp.StatusCode
		}
		t.Fatalf("dial agent ws: %v (status %d)", err, status)
	}
	defer conn.Close()
	awaitWSSubscribed(t, f, field(amember, "id"))

	posted := a.post("/api/v1/messages", a.humanHeaders(alice, true), map[string]any{"body": "before", "client_id": "w1"})
	if posted.status != http.StatusOK {
		t.Fatalf("post: %d %s", posted.status, posted.body)
	}
	id := field(posted.decoded(t), "id")
	if ev := wsReadEvent(t, conn); field(ev, "type") != "message" {
		t.Fatalf("first ws event = %v, want message", ev)
	}

	patch := patchMessage(a, id, a.humanHeaders(alice, true), map[string]any{"body": "after"})
	if patch.status != http.StatusOK {
		t.Fatalf("patch: %d %s", patch.status, patch.body)
	}
	ev := wsReadEvent(t, conn)
	if field(ev, "type") != "message_update" {
		t.Fatalf("edit ws event type = %q, want message_update: %v", field(ev, "type"), ev)
	}
	if _, ok := ev["seq"]; ok {
		t.Fatalf("message_update must not include seq: %v", ev)
	}
	em, _ := ev["message"].(map[string]any)
	if field(em, "id") != id || field(em, "body") != "after" || field(em, "edited_at") == "" {
		t.Fatalf("edit ws message = %v", em)
	}

	del := deleteMessage(a, id, a.humanHeaders(alice, true))
	if del.status != http.StatusOK {
		t.Fatalf("delete: %d %s", del.status, del.body)
	}
	ev = wsReadEvent(t, conn)
	if field(ev, "type") != "message_update" {
		t.Fatalf("delete ws event type = %q, want message_update: %v", field(ev, "type"), ev)
	}
	dm, _ := ev["message"].(map[string]any)
	if field(dm, "id") != id || field(dm, "body") != "" || field(dm, "deleted_at") == "" {
		t.Fatalf("delete ws message = %v", dm)
	}
	if _, ok := dm["attachment"]; ok {
		t.Fatalf("delete ws message leaked attachment: %v", dm)
	}
}
