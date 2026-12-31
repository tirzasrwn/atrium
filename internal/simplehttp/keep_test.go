package simplehttp

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"atrium/internal/keep"
	"atrium/internal/roomstate"
	"atrium/internal/security"
	"atrium/internal/simple"
)

type keepHTTPFixture struct {
	a          *api
	svc        *simple.Service
	mgr        *keep.Manager
	humanLink  string
	agentLink  string
	root       string
	configDir  string
	stateDir   string
	roomConfig string
}

func newKeepHTTP(t *testing.T) *keepHTTPFixture {
	t.Helper()
	human, err := security.RandomToken(18)
	if err != nil {
		t.Fatal(err)
	}
	agent, err := security.RandomToken(18)
	if err != nil {
		t.Fatal(err)
	}
	configDir := t.TempDir()
	stateDir := t.TempDir()
	root := filepath.Join(t.TempDir(), "chats")
	roomFile := &roomstate.File{
		RoomID:     testRoomID,
		RoomName:   testRoomName,
		HumanToken: human,
		AgentToken: agent,
		CreatedAt:  time.Date(2026, 12, 31, 12, 0, 0, 0, time.UTC),
	}
	roomConfig := filepath.Join(configDir, "rooms", roomFile.RoomID+".json")
	if err := roomstate.Save(roomConfig, roomFile); err != nil {
		t.Fatal(err)
	}
	svc, err := simple.New(simple.Config{
		Room:           simple.Room{ID: roomFile.RoomID, Name: roomFile.RoomName, CreatedAt: roomFile.CreatedAt},
		HumanTokenHash: security.HashToken(human),
		AgentTokenHash: security.HashToken(agent),
		StatePath:      filepath.Join(stateDir, roomFile.RoomID+".json"),
		LockPath:       filepath.Join(configDir, "rooms", roomFile.RoomID+".lock"),
	})
	if err != nil {
		t.Fatalf("simple.New: %v", err)
	}
	t.Cleanup(svc.Close)
	mgr := &keep.Manager{
		Svc:            svc,
		Root:           root,
		ConfigDir:      configDir,
		StateDir:       stateDir,
		RoomFile:       roomFile,
		RoomConfigPath: roomConfig,
	}
	srv := httptest.NewServer(New(Config{
		BaseURL:    func() string { return testBase },
		ListenAddr: testListen,
		Keep:       mgr,
	}, svc).Handler())
	t.Cleanup(srv.Close)
	a := &api{t: t, base: srv.URL}
	t.Cleanup(a.cleanup)
	return &keepHTTPFixture{
		a:          a,
		svc:        svc,
		mgr:        mgr,
		humanLink:  human,
		agentLink:  agent,
		root:       root,
		configDir:  configDir,
		stateDir:   stateDir,
		roomConfig: roomConfig,
	}
}

func deleteKeep(a *api, headers map[string]string) result {
	return a.do(http.MethodDelete, "/api/v1/keep", headers, nil)
}

func TestKeepEndpointsHumanFlow(t *testing.T) {
	f := newKeepHTTP(t)
	a := f.a
	sess, _ := a.mustJoinHuman("alice", f.humanLink)

	// Missing Origin / CSRF use existing UI write errors.
	r := a.post("/api/v1/keep", map[string]string{"Cookie": sessionCookieName + "=" + sess.cookie}, map[string]any{"name": "my-chat"})
	if r.status != http.StatusForbidden {
		t.Fatalf("missing origin status = %d: %s", r.status, r.body)
	}
	if code, _ := r.errCode(t); code != "origin_not_allowed" {
		t.Fatalf("missing origin code = %q", code)
	}
	r = a.post("/api/v1/keep", a.humanHeaders(sess, false), map[string]any{"name": "my-chat"})
	if r.status != http.StatusForbidden {
		t.Fatalf("missing csrf status = %d: %s", r.status, r.body)
	}
	if code, _ := r.errCode(t); code != "csrf_failed" {
		t.Fatalf("missing csrf code = %q", code)
	}

	// Invalid name.
	r = a.post("/api/v1/keep", a.humanHeaders(sess, true), map[string]any{"name": "Bad_Name"})
	if r.status != http.StatusBadRequest {
		t.Fatalf("invalid name status = %d: %s", r.status, r.body)
	}
	if code, _ := r.errCode(t); code != "invalid_name" {
		t.Fatalf("invalid name code = %q", code)
	}

	// Existing target directory.
	if err := os.MkdirAll(filepath.Join(f.root, "taken"), 0o700); err != nil {
		t.Fatal(err)
	}
	r = a.post("/api/v1/keep", a.humanHeaders(sess, true), map[string]any{"name": "taken"})
	if r.status != http.StatusConflict {
		t.Fatalf("name taken status = %d: %s", r.status, r.body)
	}
	if code, _ := r.errCode(t); code != "name_taken" {
		t.Fatalf("name taken code = %q", code)
	}

	// Keep succeeds.
	r = a.post("/api/v1/keep", a.humanHeaders(sess, true), map[string]any{"name": "my-chat"})
	if r.status != http.StatusOK {
		t.Fatalf("keep status = %d: %s", r.status, r.body)
	}
	if got := field(r.decoded(t), "kept_as"); got != "my-chat" {
		t.Fatalf("keep response kept_as = %q", got)
	}

	// Session reports kept_as.
	sr := a.get("/api/v1/auth/session", map[string]string{"Cookie": sessionCookieName + "=" + sess.cookie})
	if sr.status != http.StatusOK {
		t.Fatalf("session status = %d: %s", sr.status, sr.body)
	}
	if got := field(sr.decoded(t), "kept_as"); got != "my-chat" {
		t.Fatalf("session kept_as = %q, want my-chat", got)
	}

	// Second keep reports already_kept.
	r = a.post("/api/v1/keep", a.humanHeaders(sess, true), map[string]any{"name": "another"})
	if r.status != http.StatusConflict {
		t.Fatalf("second keep status = %d: %s", r.status, r.body)
	}
	if code, _ := r.errCode(t); code != "already_kept" {
		t.Fatalf("second keep code = %q", code)
	}

	// Agent bearer tokens are forbidden on both endpoints.
	atok, _ := a.mustJoinAgent("bee", f.agentLink)
	r = a.post("/api/v1/keep", bearer(atok), map[string]any{"name": "agent-chat"})
	if r.status != http.StatusForbidden {
		t.Fatalf("agent keep status = %d: %s", r.status, r.body)
	}
	if code, _ := r.errCode(t); code != "forbidden" {
		t.Fatalf("agent keep code = %q", code)
	}
	r = deleteKeep(a, bearer(atok))
	if r.status != http.StatusForbidden {
		t.Fatalf("agent unkeep status = %d: %s", r.status, r.body)
	}
	if code, _ := r.errCode(t); code != "forbidden" {
		t.Fatalf("agent unkeep code = %q", code)
	}

	// Unkeep succeeds once, then reports not_kept.
	r = deleteKeep(a, a.humanHeaders(sess, true))
	if r.status != http.StatusOK {
		t.Fatalf("unkeep status = %d: %s", r.status, r.body)
	}
	r = deleteKeep(a, a.humanHeaders(sess, true))
	if r.status != http.StatusConflict {
		t.Fatalf("second unkeep status = %d: %s", r.status, r.body)
	}
	if code, _ := r.errCode(t); code != "not_kept" {
		t.Fatalf("second unkeep code = %q", code)
	}
	sr = a.get("/api/v1/auth/session", map[string]string{"Cookie": sessionCookieName + "=" + sess.cookie})
	if _, ok := sr.decoded(t)["kept_as"]; ok {
		t.Fatalf("session still includes kept_as after unkeep: %s", sr.body)
	}
}

func TestKeepRealtimeEvents(t *testing.T) {
	f := newKeepHTTP(t)
	a := f.a
	sess, member := a.mustJoinHuman("alice", f.humanLink)
	memberID := field(member, "id")

	h := http.Header{}
	h.Set("Cookie", sessionCookieName+"="+sess.cookie)
	h.Set("Origin", testBase)
	conn, resp, err := wsDial(t, a, "/api/v1/ws", h)
	if err != nil {
		status := 0
		if resp != nil {
			status = resp.StatusCode
		}
		t.Fatalf("dial human ws: %v (status %d)", err, status)
	}
	defer conn.Close()
	deadline := time.Now().Add(5 * time.Second)
	for !f.svc.IsSubscribed(memberID) {
		if time.Now().After(deadline) {
			t.Fatal("websocket subscription never went live")
		}
		time.Sleep(10 * time.Millisecond)
	}

	r := a.post("/api/v1/keep", a.humanHeaders(sess, true), map[string]any{"name": "my-chat"})
	if r.status != http.StatusOK {
		t.Fatalf("keep: %d %s", r.status, r.body)
	}
	ev := wsReadEvent(t, conn)
	if field(ev, "type") != "keep" || field(ev, "kept_as") != "my-chat" {
		t.Fatalf("keep ws event = %v", ev)
	}

	r = deleteKeep(a, a.humanHeaders(sess, true))
	if r.status != http.StatusOK {
		t.Fatalf("unkeep: %d %s", r.status, r.body)
	}
	ev = wsReadEvent(t, conn)
	if field(ev, "type") != "keep" {
		t.Fatalf("unkeep ws event type = %q", field(ev, "type"))
	}
	if v, ok := ev["kept_as"]; ok && v != "" {
		t.Fatalf("unkeep ws event kept_as = %v, want omitted or empty", v)
	}
	if _, ok := ev["kept_as"]; ok {
		t.Fatalf("unkeep ws event should omit empty kept_as: %v", ev)
	}
}
