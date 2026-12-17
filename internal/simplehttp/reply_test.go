package simplehttp

import (
	"net/http"
	"testing"
)

func TestReplyHTTPFlowAndValidation(t *testing.T) {
	f := newRoom(t)
	a := newHTTP(t, f, nil)
	h, _ := a.mustJoinHuman("Ana", f.humanLink)
	atok, _ := a.mustJoinAgent("Bee", f.agentLink)

	root := a.post("/api/v1/messages", a.humanHeaders(h, true), map[string]any{"body": "root message", "client_id": "r1"})
	if root.status != http.StatusOK {
		t.Fatalf("root post: %d %s", root.status, root.body)
	}
	rootID := field(root.decoded(t), "id")
	reply := a.post("/api/v1/messages", bearer(atok), map[string]any{
		"body": "answering root", "client_id": "r2", "reply_to": rootID,
	})
	if reply.status != http.StatusOK {
		t.Fatalf("reply post: %d %s", reply.status, reply.body)
	}
	rm := reply.decoded(t)
	ref, _ := rm["reply_to"].(map[string]any)
	if field(ref, "id") != rootID || field(ref, "from") != "Ana" || field(ref, "from_kind") != "human" || field(ref, "body") != "root message" {
		t.Fatalf("reply_to snapshot = %v", ref)
	}

	// GET history includes reply_to.
	list := a.get("/api/v1/messages?limit=10", bearer(atok))
	if list.status != http.StatusOK {
		t.Fatalf("list: %d", list.status)
	}
	msgs := list.decoded(t)["messages"].([]any)
	if len(msgs) != 2 {
		t.Fatalf("messages count = %d", len(msgs))
	}
	second := msgs[1].(map[string]any)
	ref2, _ := second["reply_to"].(map[string]any)
	if field(ref2, "id") != rootID {
		t.Fatalf("listed reply_to = %v", ref2)
	}

	// Invalid parent -> 404, no message appended.
	bad := a.post("/api/v1/messages", bearer(atok), map[string]any{
		"body": "orphan", "client_id": "r3", "reply_to": "m_missing",
	})
	if bad.status != http.StatusNotFound {
		t.Fatalf("invalid reply_to status = %d, want 404: %s", bad.status, bad.body)
	}
	list = a.get("/api/v1/messages?limit=10", bearer(atok))
	if len(list.decoded(t)["messages"].([]any)) != 2 {
		t.Fatalf("invalid reply appended a message: %s", list.body)
	}

	// Duplicate client_id is idempotent and returns original reply_to.
	dup := a.post("/api/v1/messages", bearer(atok), map[string]any{
		"body": "changed", "client_id": "r2", "reply_to": "m_missing",
	})
	if dup.status != http.StatusOK {
		t.Fatalf("duplicate reply: %d %s", dup.status, dup.body)
	}
	dm := dup.decoded(t)
	dref, _ := dm["reply_to"].(map[string]any)
	if field(dm, "body") != "answering root" || field(dref, "id") != rootID {
		t.Fatalf("duplicate response changed: %v", dm)
	}

}
