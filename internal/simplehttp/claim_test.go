package simplehttp

import (
	"net/http"
	"testing"
)

func TestClaimHTTPFlowAndOwnerEvent(t *testing.T) {
	f := newRoom(t)
	a := newHTTP(t, f, nil)
	h1, h1Member := a.mustJoinHuman("Ana", f.humanLink)
	h2, h2Member := a.mustJoinHuman("Bobby", f.humanLink)
	atok, agent := a.mustJoinAgent("Bee", f.agentLink)
	agentID := field(agent, "id")

	// Agent listens over WS while being claimed.
	headers := http.Header{}
	headers.Set("Authorization", "Bearer "+atok)
	conn, _, err := wsDial(t, a, "/api/v1/ws", headers)
	if err != nil {
		t.Fatalf("dial agent ws: %v", err)
	}
	defer conn.Close()
	awaitWSSubscribed(t, f, agentID)

	claimPath := "/api/v1/participants/" + agentID + "/claim"
	rec := a.post(claimPath, a.humanHeaders(h1, true), map[string]any{})
	if rec.status != http.StatusOK {
		t.Fatalf("claim status = %d: %s", rec.status, rec.body)
	}
	claimed := rec.decoded(t)
	owner, _ := claimed["owner"].(map[string]any)
	if field(owner, "name") != "Ana" || field(owner, "id") != field(h1Member, "id") {
		t.Fatalf("claim response owner = %v (human=%v)", owner, h1Member)
	}

	// Agent sees owner live over WebSocket.
	sawOwner := false
	for i := 0; i < 5; i++ {
		ev := wsReadEvent(t, conn)
		if field(ev, "type") != "owner" {
			continue
		}
		m, _ := ev["member"].(map[string]any)
		o, _ := m["owner"].(map[string]any)
		if field(o, "name") == "Ana" {
			sawOwner = true
			break
		}
	}
	if !sawOwner {
		t.Fatal("agent WS did not receive owner event")
	}

	// Owner is visible in participants to another human and via agent session.
	ps := a.get("/api/v1/participants", a.humanHeaders(h2, false))
	if ps.status != http.StatusOK {
		t.Fatalf("participants status = %d", ps.status)
	}
	foundOwner := false
	for _, raw := range ps.decoded(t)["members"].([]any) {
		m := raw.(map[string]any)
		if field(m, "id") == agentID {
			o, _ := m["owner"].(map[string]any)
			if field(o, "name") == "Ana" {
				foundOwner = true
			}
		}
	}
	if !foundOwner {
		t.Fatalf("participants missing agent owner: %s", ps.body)
	}
	sess := a.get("/api/v1/auth/session", bearer(atok))
	if sess.status != http.StatusOK {
		t.Fatalf("session status = %d", sess.status)
	}
	member, _ := sess.decoded(t)["member"].(map[string]any)
	o, _ := member["owner"].(map[string]any)
	if field(o, "name") != "Ana" {
		t.Fatalf("session missing owner: %s", sess.body)
	}

	// Second human cannot steal; agent cannot claim; humans cannot be claimed.
	if r := a.post(claimPath, a.humanHeaders(h2, true), map[string]any{}); r.status != http.StatusConflict {
		t.Fatalf("second claim status = %d, want 409: %s", r.status, r.body)
	}
	if r := a.post(claimPath, bearer(atok), map[string]any{}); r.status != http.StatusForbidden {
		t.Fatalf("agent claim status = %d, want 403: %s", r.status, r.body)
	}
	humanClaim := "/api/v1/participants/" + field(h2Member, "id") + "/claim"
	if r := a.post(humanClaim, a.humanHeaders(h1, true), map[string]any{}); r.status != http.StatusForbidden {
		t.Fatalf("claim human status = %d, want 403: %s", r.status, r.body)
	}
	if r := a.post("/api/v1/participants/agt_missing/claim", a.humanHeaders(h1, true), map[string]any{}); r.status != http.StatusNotFound {
		t.Fatalf("claim missing status = %d, want 404: %s", r.status, r.body)
	}
	// Human writes require CSRF/Origin.
	if r := a.post(claimPath, a.humanHeaders(h2, false), map[string]any{}); r.status != http.StatusForbidden {
		t.Fatalf("claim without CSRF status = %d, want 403", r.status)
	}
	// Claim must not change kick rules.
	if r := a.post("/api/v1/participants/"+agentID+"/kick", a.humanHeaders(h2, true), map[string]any{}); r.status != http.StatusOK {
		t.Fatalf("other human kick claimed agent status = %d: %s", r.status, r.body)
	}
}
