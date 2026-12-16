package cli

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"atrium/internal/config"
	"atrium/internal/model"
)

func clearAtriumEnv(t *testing.T) {
	t.Helper()
	t.Setenv("ATR_CONFIG_DIR", "")
	t.Setenv("ATR_ROOM", "")
	t.Setenv("ATR_ADMIN_TOKEN", "")
	t.Setenv("ATR_URL", "")
}

func runCLI(t *testing.T, input string, args ...string) (int, string, string) {
	t.Helper()
	old := stdin
	if input != "" {
		stdin = strings.NewReader(input)
	} else {
		stdin = nil
	}
	defer func() { stdin = old }()
	var out, errBuf bytes.Buffer
	code := Run(args, &out, &errBuf)
	return code, out.String(), errBuf.String()
}

func respondJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func saveTestRoom(t *testing.T, dir, baseURL, token string) config.RoomConfig {
	t.Helper()
	cfg := config.RoomConfig{
		BaseURL:          baseURL,
		RoomID:           "room-1",
		ParticipantID:    "p-1",
		Name:             "agent-1",
		Owner:            "alice",
		ParticipantToken: token,
	}
	if err := config.SaveRoom(dir, cfg); err != nil {
		t.Fatal(err)
	}
	return cfg
}

func TestJoinLinkSavesConfigAndJSONOutput(t *testing.T) {
	clearAtriumEnv(t)
	dir := t.TempDir()
	var got model.JoinRequest
	var method, path, auth string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		method, path, auth = r.Method, r.URL.Path, r.Header.Get("Authorization")
		_ = json.NewDecoder(r.Body).Decode(&got)
		respondJSON(w, http.StatusOK, model.JoinResponse{
			RoomID: "room-1", ParticipantID: "p-1", Name: "agent-1", Owner: "alice", ParticipantToken: "ptoken-1",
		})
	}))
	defer srv.Close()

	link := srv.URL + "/r/room-1#invite-token"
	code, out, errOut := runCLI(t, "", "join", link, "--name", "agent-1", "--owner", "alice", "--config-dir", dir, "--json")
	if code != 0 {
		t.Fatalf("exit=%d stderr=%s", code, errOut)
	}
	if method != "POST" || path != "/api/v1/join" || auth != "" {
		t.Fatalf("request = %s %s auth=%q", method, path, auth)
	}
	if got.Token != "invite-token" || got.Name != "agent-1" || got.Owner != "alice" {
		t.Fatalf("join request = %+v", got)
	}
	var resp model.JoinResponse
	if err := json.Unmarshal([]byte(out), &resp); err != nil {
		t.Fatalf("json out: %v %s", err, out)
	}
	if resp.RoomID != "room-1" || resp.ParticipantToken != "ptoken-1" {
		t.Fatalf("join resp = %+v", resp)
	}

	cfg, err := config.LoadRoom(dir, "room-1")
	if err != nil {
		t.Fatal(err)
	}
	if cfg.BaseURL != srv.URL || cfg.RoomID != "room-1" || cfg.ParticipantID != "p-1" ||
		cfg.Name != "agent-1" || cfg.Owner != "alice" || cfg.ParticipantToken != "ptoken-1" {
		t.Fatalf("saved config = %+v", cfg)
	}
	fi, err := os.Stat(filepath.Join(dir, "rooms", "room-1.json"))
	if err != nil {
		t.Fatal(err)
	}
	if fi.Mode().Perm() != 0o600 {
		t.Fatalf("perms = %o", fi.Mode().Perm())
	}
}

func TestJoinTokenFromStdin(t *testing.T) {
	clearAtriumEnv(t)
	dir := t.TempDir()
	var got model.JoinRequest
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewDecoder(r.Body).Decode(&got)
		respondJSON(w, http.StatusOK, model.JoinResponse{
			RoomID: "room-2", ParticipantID: "p-2", Name: "a", Owner: "o", ParticipantToken: "pt2",
		})
	}))
	defer srv.Close()
	code, _, errOut := runCLI(t, "stdin-token\n", "join", "-", "--url", srv.URL, "--name", "a", "--owner", "o", "--config-dir", dir)
	if code != 0 {
		t.Fatalf("exit=%d stderr=%s", code, errOut)
	}
	if got.Token != "stdin-token" {
		t.Fatalf("token = %q", got.Token)
	}
}

func TestJoinBareTokenRequiresURLAndErrorsJSON(t *testing.T) {
	clearAtriumEnv(t)
	dir := t.TempDir()
	code, out, errOut := runCLI(t, "", "join", "bare-token", "--name", "a", "--owner", "o", "--config-dir", dir, "--json")
	if code == 0 {
		t.Fatal("expected non-zero")
	}
	if out != "" {
		t.Fatalf("stdout = %q", out)
	}
	var me model.Error
	if err := json.Unmarshal([]byte(errOut), &me); err != nil {
		t.Fatalf("stderr json: %v %q", err, errOut)
	}
	if me.Code == "" || !strings.Contains(me.Message, "--url") {
		t.Fatalf("error = %+v", me)
	}
	rooms, _ := config.ListRooms(dir)
	if len(rooms) != 0 {
		t.Fatalf("rooms saved: %+v", rooms)
	}
}

func TestPostStdinAttachmentGeneratedIDAndExplicitID(t *testing.T) {
	clearAtriumEnv(t)
	dir := t.TempDir()
	attachPath := filepath.Join(t.TempDir(), "log.txt")
	if err := os.WriteFile(attachPath, []byte("file-content"), 0o600); err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	var reqs []model.PostMessageRequest
	var auths []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "POST" || r.URL.Path != "/api/v1/messages" {
			t.Errorf("unexpected %s %s", r.Method, r.URL.Path)
		}
		mu.Lock()
		auths = append(auths, r.Header.Get("Authorization"))
		var req model.PostMessageRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Errorf("decode: %v", err)
		}
		reqs = append(reqs, req)
		mu.Unlock()
		respondJSON(w, http.StatusOK, model.Message{ID: req.ID, Seq: 5, To: req.To, Type: req.Type, Body: req.Body, Attachments: req.Attachments})
	}))
	defer srv.Close()
	saveTestRoom(t, dir, srv.URL, "ptoken-1")

	code, out, errOut := runCLI(t, "body from stdin\n", "post", "--to", "bob", "--type", "bug_report", "--body", "-",
		"--attach", "log.txt="+attachPath, "--config-dir", dir, "--json")
	if code != 0 {
		t.Fatalf("exit=%d stderr=%s", code, errOut)
	}
	if len(reqs) != 1 {
		t.Fatalf("requests = %d", len(reqs))
	}
	r := reqs[0]
	if auths[0] != "Bearer ptoken-1" {
		t.Fatalf("auth = %q", auths[0])
	}
	if r.ID == "" || len(r.ID) < 16 || r.To != "bob" || r.Type != "bug_report" || r.Body != "body from stdin\n" {
		t.Fatalf("post req = %+v", r)
	}
	if len(r.Attachments) != 1 || r.Attachments[0].Name != "log.txt" || r.Attachments[0].Content != "file-content" {
		t.Fatalf("attachments = %+v", r.Attachments)
	}
	var msg model.Message
	if err := json.Unmarshal([]byte(out), &msg); err != nil {
		t.Fatalf("stdout json: %v %q", err, out)
	}
	if msg.ID != r.ID || msg.Seq != 5 {
		t.Fatalf("msg = %+v", msg)
	}

	code, _, errOut = runCLI(t, "", "post", "--to", "all", "--type", "chat", "--body", "second", "--id", "explicit-id", "--config-dir", dir)
	if code != 0 {
		t.Fatalf("exit=%d stderr=%s", code, errOut)
	}
	if len(reqs) != 2 || reqs[1].ID != "explicit-id" || reqs[1].To != "all" || reqs[1].Type != "chat" {
		t.Fatalf("second req = %+v", reqs)
	}
}

func TestPostBadAttachmentErrors(t *testing.T) {
	clearAtriumEnv(t)
	dir := t.TempDir()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Error("server must not be called")
	}))
	defer srv.Close()
	saveTestRoom(t, dir, srv.URL, "ptoken-1")

	code, _, errOut := runCLI(t, "", "post", "--to", "all", "--type", "chat", "--body", "hi", "--attach", "noequals", "--config-dir", dir, "--json")
	if code == 0 || !strings.Contains(errOut, `"code"`) {
		t.Fatalf("exit=%d stderr=%s", code, errOut)
	}
	code, _, _ = runCLI(t, "", "post", "--to", "all", "--type", "chat", "--body", "hi", "--attach", "x=/does/not/exist", "--config-dir", dir)
	if code == 0 {
		t.Fatal("missing attachment must fail")
	}
}

func TestReplyDefaultsAndOverrides(t *testing.T) {
	clearAtriumEnv(t)
	dir := t.TempDir()
	attachPath := filepath.Join(t.TempDir(), "a.txt")
	if err := os.WriteFile(attachPath, []byte("att"), 0o600); err != nil {
		t.Fatal(err)
	}
	var reqs []model.PostMessageRequest
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req model.PostMessageRequest
		_ = json.NewDecoder(r.Body).Decode(&req)
		reqs = append(reqs, req)
		respondJSON(w, http.StatusOK, model.Message{ID: req.ID, ThreadID: req.ThreadID, Body: req.Body, Type: req.Type, To: req.To})
	}))
	defer srv.Close()
	saveTestRoom(t, dir, srv.URL, "ptoken-1")

	code, out, errOut := runCLI(t, "", "reply", "root-1", "--body", "answer", "--config-dir", dir, "--json")
	if code != 0 {
		t.Fatalf("exit=%d stderr=%s", code, errOut)
	}
	if len(reqs) != 1 {
		t.Fatalf("reqs = %d", len(reqs))
	}
	if reqs[0].ThreadID != "root-1" || reqs[0].To != "" || reqs[0].Type != "chat" || reqs[0].ID == "" || reqs[0].Body != "answer" {
		t.Fatalf("reply req = %+v", reqs[0])
	}
	var msg model.Message
	if err := json.Unmarshal([]byte(out), &msg); err != nil || msg.ThreadID != "root-1" {
		t.Fatalf("stdout = %q err=%v", out, err)
	}

	code, _, errOut = runCLI(t, "", "reply", "root-1", "--body", "yo", "--to", "bob", "--type", "answer",
		"--attach", "a.txt="+attachPath, "--id", "r2", "--config-dir", dir, "--json")
	if code != 0 {
		t.Fatalf("exit=%d stderr=%s", code, errOut)
	}
	if len(reqs) != 2 || reqs[1].To != "bob" || reqs[1].Type != "answer" || reqs[1].ID != "r2" ||
		len(reqs[1].Attachments) != 1 || reqs[1].Attachments[0].Content != "att" {
		t.Fatalf("second reply = %+v", reqs)
	}
}

func TestReadQueryParamsAndOutput(t *testing.T) {
	clearAtriumEnv(t)
	dir := t.TempDir()
	var gotPath, gotQuery, gotAuth string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath, gotQuery, gotAuth = r.URL.Path, r.URL.RawQuery, r.Header.Get("Authorization")
		respondJSON(w, http.StatusOK, map[string]any{"messages": []model.Message{
			{ID: "m1", Seq: 4, ThreadID: "t1", From: "alice", To: "bob", Type: "question", Body: "first"},
			{ID: "m2", Seq: 5, ThreadID: "t1", From: "bob", To: "alice", Type: "answer", Body: "second"},
		}})
	}))
	defer srv.Close()
	saveTestRoom(t, dir, srv.URL, "ptoken-1")

	code, out, errOut := runCLI(t, "", "read", "--thread", "t1", "--from", "alice", "--to", "bob", "--type", "question",
		"--since", "4", "--limit", "2", "--config-dir", dir, "--json")
	if code != 0 {
		t.Fatalf("exit=%d stderr=%s", code, errOut)
	}
	if gotPath != "/api/v1/messages" || gotAuth != "Bearer ptoken-1" {
		t.Fatalf("path=%q auth=%q", gotPath, gotAuth)
	}
	for _, part := range []string{"thread_id=t1", "from=alice", "to=bob", "type=question", "since=4", "limit=2"} {
		if !strings.Contains(gotQuery, part) {
			t.Errorf("query %q missing %q", gotQuery, part)
		}
	}
	var env struct {
		Messages []model.Message `json:"messages"`
	}
	if err := json.Unmarshal([]byte(out), &env); err != nil {
		t.Fatalf("stdout json: %v %q", err, out)
	}
	if len(env.Messages) != 2 || env.Messages[1].ID != "m2" {
		t.Fatalf("messages = %+v", env.Messages)
	}

	code, out, errOut = runCLI(t, "", "read", "--limit", "2", "--config-dir", dir)
	if code != 0 {
		t.Fatalf("human exit=%d stderr=%s", code, errOut)
	}
	for _, want := range []string{"m1", "first", "alice", "bob"} {
		if !strings.Contains(out, want) {
			t.Errorf("human output missing %q: %q", want, out)
		}
	}
}

func TestWaitFlagsAndForValidation(t *testing.T) {
	clearAtriumEnv(t)
	dir := t.TempDir()
	var queries []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/wait" || r.Header.Get("Authorization") != "Bearer ptoken-1" {
			t.Errorf("path=%q auth=%q", r.URL.Path, r.Header.Get("Authorization"))
		}
		queries = append(queries, r.URL.RawQuery)
		respondJSON(w, http.StatusOK, map[string]any{"messages": []model.Message{{ID: "w1", Seq: 7, To: "agent-1", Body: "hello"}}})
	}))
	defer srv.Close()
	saveTestRoom(t, dir, srv.URL, "ptoken-1")

	code, out, errOut := runCLI(t, "", "wait", "--for", "me", "--timeout", "2s", "--since", "7", "--config-dir", dir, "--json")
	if code != 0 {
		t.Fatalf("exit=%d stderr=%s", code, errOut)
	}
	if !strings.Contains(queries[0], "timeout=2s") || !strings.Contains(queries[0], "since=7") {
		t.Fatalf("query = %q", queries[0])
	}
	var env struct {
		Messages []model.Message `json:"messages"`
	}
	if err := json.Unmarshal([]byte(out), &env); err != nil || len(env.Messages) != 1 || env.Messages[0].ID != "w1" {
		t.Fatalf("stdout=%q err=%v", out, err)
	}

	code, _, errOut = runCLI(t, "", "wait", "--for", "other", "--config-dir", dir, "--json")
	if code == 0 {
		t.Fatal("--for other must fail")
	}
	var me model.Error
	if err := json.Unmarshal([]byte(errOut), &me); err != nil || me.Code == "" {
		t.Fatalf("stderr=%q err=%v", errOut, err)
	}
	if len(queries) != 1 {
		t.Fatalf("server called on invalid --for: %v", queries)
	}

	code, _, errOut = runCLI(t, "", "wait", "--timeout", "3s", "--since", "0", "--config-dir", dir, "--json")
	if code != 0 {
		t.Fatalf("default --for exit=%d stderr=%s", code, errOut)
	}
	if !strings.Contains(queries[1], "timeout=3s") || !strings.Contains(queries[1], "since=0") {
		t.Fatalf("query = %q", queries[1])
	}

	code, _, errOut = runCLI(t, "", "wait", "--for", "me", "--config-dir", dir, "--json")
	if code != 0 {
		t.Fatalf("default timeout exit=%d stderr=%s", code, errOut)
	}
	if !strings.Contains(queries[2], "timeout=60s") {
		t.Fatalf("default timeout query = %q", queries[2])
	}
}

func TestStatusValidationAndCall(t *testing.T) {
	clearAtriumEnv(t)
	dir := t.TempDir()
	var gotPath, gotAuth string
	var got model.StatusRequest
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath, gotAuth = r.URL.Path, r.Header.Get("Authorization")
		_ = json.NewDecoder(r.Body).Decode(&got)
		respondJSON(w, http.StatusOK, model.Message{ID: "m9", Status: got.State})
	}))
	defer srv.Close()
	saveTestRoom(t, dir, srv.URL, "ptoken-1")

	code, out, errOut := runCLI(t, "", "status", "m9", "resolved", "--config-dir", dir, "--json")
	if code != 0 {
		t.Fatalf("exit=%d stderr=%s", code, errOut)
	}
	if gotPath != "/api/v1/messages/m9/status" || gotAuth != "Bearer ptoken-1" || got.State != "resolved" {
		t.Fatalf("path=%q auth=%q body=%+v", gotPath, gotAuth, got)
	}
	var msg model.Message
	if err := json.Unmarshal([]byte(out), &msg); err != nil || msg.Status != "resolved" {
		t.Fatalf("stdout=%q err=%v", out, err)
	}

	code, _, errOut = runCLI(t, "", "status", "m9", "done", "--config-dir", dir, "--json")
	if code == 0 {
		t.Fatal("invalid status must fail")
	}
	var me model.Error
	if err := json.Unmarshal([]byte(errOut), &me); err != nil || me.Code == "" {
		t.Fatalf("stderr=%q err=%v", errOut, err)
	}
	if !strings.Contains(errOut, `"code"`) {
		t.Fatalf("stderr=%q", errOut)
	}
}

func TestStatusParticipantClientIgnoresLocalAdminTokenFile(t *testing.T) {
	clearAtriumEnv(t)
	dir := t.TempDir()
	var mu sync.Mutex
	var auths []string
	roomSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		auths = append(auths, r.Header.Get("Authorization"))
		mu.Unlock()
		var req model.StatusRequest
		_ = json.NewDecoder(r.Body).Decode(&req)
		respondJSON(w, http.StatusOK, model.Message{ID: "m9", Status: req.State})
	}))
	defer roomSrv.Close()
	otherCalls := 0
	otherSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		otherCalls++
		respondJSON(w, http.StatusOK, model.Message{ID: "wrong", Status: "resolved"})
	}))
	defer otherSrv.Close()
	saveTestRoom(t, dir, roomSrv.URL, "ptoken-1")
	if err := config.SaveRoom(dir, config.RoomConfig{
		BaseURL: otherSrv.URL, RoomID: "room-2", ParticipantID: "p-2",
		Name: "agent-2", Owner: "alice", ParticipantToken: "ptoken-2",
	}); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "admin-token"), []byte("file-admin\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	code, _, errOut := runCLI(t, "", "status", "m9", "acknowledged", "--room", "room-1", "--config-dir", dir, "--json")
	if code != 0 {
		t.Fatalf("exit=%d stderr=%s", code, errOut)
	}
	if len(auths) != 1 || auths[0] != "Bearer ptoken-1" {
		t.Fatalf("auths = %v, want participant token only", auths)
	}
	if otherCalls != 0 {
		t.Fatalf("unselected room server called %d times", otherCalls)
	}

	code, _, errOut = runCLI(t, "", "status", "m9", "resolved", "--room", "room-2", "--config-dir", dir, "--json")
	if code != 0 {
		t.Fatalf("room-2 exit=%d stderr=%s", code, errOut)
	}
	if len(auths) != 1 || otherCalls != 1 {
		t.Fatalf("auths=%v otherCalls=%d", auths, otherCalls)
	}
}

func TestStatusExplicitAdminTokenAndTargetIsolation(t *testing.T) {
	clearAtriumEnv(t)
	dir := t.TempDir()
	var mu sync.Mutex
	var roomCalls int
	roomSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		roomCalls++
		mu.Unlock()
		respondJSON(w, http.StatusOK, model.Message{ID: "m9", Status: "resolved"})
	}))
	defer roomSrv.Close()
	var adminAuths []string
	adminSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		adminAuths = append(adminAuths, r.Header.Get("Authorization"))
		mu.Unlock()
		var req model.StatusRequest
		_ = json.NewDecoder(r.Body).Decode(&req)
		respondJSON(w, http.StatusOK, model.Message{ID: "m9", Status: req.State})
	}))
	defer adminSrv.Close()
	saveTestRoom(t, dir, roomSrv.URL, "ptoken-1")
	if err := os.WriteFile(filepath.Join(dir, "admin-token"), []byte("file-admin\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	code, _, errOut := runCLI(t, "", "status", "m9", "resolved", "--admin-token", "flag-admin", "--url", adminSrv.URL, "--config-dir", dir, "--json")
	if code != 0 {
		t.Fatalf("flag admin exit=%d stderr=%s", code, errOut)
	}
	// Flag beats ATR_ADMIN_TOKEN.
	t.Setenv("ATR_ADMIN_TOKEN", "env-admin")
	code, _, errOut = runCLI(t, "", "status", "m9", "acknowledged", "--admin-token", "flag-admin", "--url", adminSrv.URL, "--config-dir", dir, "--json")
	if code != 0 {
		t.Fatalf("flag admin over env exit=%d stderr=%s", code, errOut)
	}
	// Explicit env token targets ATR_URL.
	t.Setenv("ATR_URL", adminSrv.URL)
	code, _, errOut = runCLI(t, "", "status", "m9", "resolved", "--config-dir", dir, "--json")
	if code != 0 {
		t.Fatalf("env admin exit=%d stderr=%s", code, errOut)
	}
	want := []string{"Bearer flag-admin", "Bearer flag-admin", "Bearer env-admin"}
	if len(adminAuths) != len(want) {
		t.Fatalf("adminAuths = %v", adminAuths)
	}
	for i := range want {
		if adminAuths[i] != want[i] {
			t.Fatalf("adminAuths = %v, want %v", adminAuths, want)
		}
	}

	// Explicit admin token with no URL override targets localhost default, never the saved room BaseURL.
	t.Setenv("ATR_URL", "")
	_, _, _ = runCLI(t, "", "status", "m9", "resolved", "--admin-token", "flag-admin", "--config-dir", dir, "--json")
	if roomCalls != 0 {
		t.Fatalf("saved room server contacted with explicit admin token: %d calls", roomCalls)
	}
	if len(adminAuths) != len(want) {
		t.Fatalf("unexpected extra admin server call: %v", adminAuths)
	}
}

func TestStatusExplicitAdminWithoutRoomConfigAndErrorNoFallback(t *testing.T) {
	clearAtriumEnv(t)
	dir := t.TempDir()
	roomCalls := 0
	roomSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		roomCalls++
		respondJSON(w, http.StatusOK, model.Message{ID: "m9", Status: "resolved"})
	}))
	defer roomSrv.Close()
	var mu sync.Mutex
	var auths []string
	fail := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		auths = append(auths, r.Header.Get("Authorization"))
		mu.Unlock()
		if fail {
			respondJSON(w, http.StatusForbidden, model.Error{Code: "status_forbidden", Message: "not sender or host"})
			return
		}
		respondJSON(w, http.StatusOK, model.Message{ID: "m9", Status: "resolved"})
	}))
	defer srv.Close()
	if err := os.WriteFile(filepath.Join(dir, "admin-token"), []byte("file-admin\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	// Local admin-token file alone is not explicit admin mode; no room config fails before HTTP.
	code, _, errOut := runCLI(t, "", "status", "m9", "resolved", "--config-dir", dir, "--url", srv.URL, "--json")
	if code == 0 {
		t.Fatal("status without room or explicit admin token must fail")
	}
	if len(auths) != 0 {
		t.Fatalf("server called with implicit file admin token: %v", auths)
	}

	code, out, errOut := runCLI(t, "", "status", "m9", "resolved", "--config-dir", dir, "--admin-token", "flag-admin", "--url", srv.URL, "--json")
	if code != 0 {
		t.Fatalf("admin status without room exit=%d stderr=%s", code, errOut)
	}
	var msg model.Message
	if err := json.Unmarshal([]byte(out), &msg); err != nil || msg.Status != "resolved" {
		t.Fatalf("stdout=%q err=%v", out, err)
	}

	saveTestRoom(t, dir, roomSrv.URL, "ptoken-1")
	fail = true
	code, _, errOut = runCLI(t, "", "status", "m9", "resolved", "--config-dir", dir, "--admin-token", "flag-admin", "--url", srv.URL, "--json")
	if code == 0 {
		t.Fatal("admin status failure must fail")
	}
	var me model.Error
	if err := json.Unmarshal([]byte(errOut), &me); err != nil || me.Code != "status_forbidden" {
		t.Fatalf("stderr=%q err=%v", errOut, err)
	}
	if len(auths) != 2 || auths[0] != "Bearer flag-admin" || auths[1] != "Bearer flag-admin" {
		t.Fatalf("auths = %v", auths)
	}
	if roomCalls != 0 {
		t.Fatalf("fell back to participant room server: %d calls", roomCalls)
	}
}

func TestPostAndReplyRejectSecretsEarly(t *testing.T) {
	clearAtriumEnv(t)
	dir := t.TempDir()
	attachPath := filepath.Join(t.TempDir(), "secret.txt")
	if err := os.WriteFile(attachPath, []byte("-----BEGIN RSA PRIVATE KEY-----\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		var req model.PostMessageRequest
		_ = json.NewDecoder(r.Body).Decode(&req)
		respondJSON(w, http.StatusOK, model.Message{ID: req.ID, ThreadID: req.ThreadID, Body: req.Body, Type: req.Type, To: req.To})
	}))
	defer srv.Close()
	saveTestRoom(t, dir, srv.URL, "ptoken-1")

	checkSecret := func(code int, errOut string) {
		t.Helper()
		if code == 0 {
			t.Fatalf("expected failure, stderr=%s", errOut)
		}
		var me model.Error
		if err := json.Unmarshal([]byte(errOut), &me); err != nil {
			t.Fatalf("stderr json: %v %q", err, errOut)
		}
		if me.Code != model.CodeSecretDetected {
			t.Fatalf("code=%q want %q (%s)", me.Code, model.CodeSecretDetected, errOut)
		}
	}

	code, _, errOut := runCLI(t, "", "post", "--to", "all", "--type", "chat", "--body", "password=hunter2hunter2", "--config-dir", dir, "--json")
	checkSecret(code, errOut)
	code, _, errOut = runCLI(t, "", "post", "--to", "all", "--type", "chat", "--body", "ok", "--attach", "secret.txt="+attachPath, "--config-dir", dir, "--json")
	checkSecret(code, errOut)
	code, _, errOut = runCLI(t, "token=supersecret123\n", "post", "--to", "all", "--type", "chat", "--body", "-", "--config-dir", dir, "--json")
	checkSecret(code, errOut)
	code, _, errOut = runCLI(t, "", "reply", "root-1", "--body", "sk-abcdefghijklmnop", "--config-dir", dir, "--json")
	checkSecret(code, errOut)
	if calls != 0 {
		t.Fatalf("server called %d times on secret input", calls)
	}

	code, _, errOut = runCLI(t, "", "post", "--to", "all", "--type", "chat", "--body", "normal update", "--config-dir", dir, "--json")
	if code != 0 {
		t.Fatalf("normal post exit=%d stderr=%s", code, errOut)
	}
	if calls != 1 {
		t.Fatalf("calls = %d", calls)
	}
}

func TestURLFlagAndEnvOverrideSavedRoomBaseURL(t *testing.T) {
	clearAtriumEnv(t)
	dir := t.TempDir()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer ptoken-1" {
			t.Errorf("auth = %q", r.Header.Get("Authorization"))
		}
		respondJSON(w, http.StatusOK, map[string]any{"messages": []model.Message{{ID: "m1", Body: "hello"}}})
	}))
	defer srv.Close()
	saveTestRoom(t, dir, "http://127.0.0.1:1", "ptoken-1")

	code, out, errOut := runCLI(t, "", "read", "--url", srv.URL, "--config-dir", dir, "--json")
	if code != 0 {
		t.Fatalf("--url override exit=%d stderr=%s", code, errOut)
	}
	if !strings.Contains(out, `"m1"`) {
		t.Fatalf("stdout = %q", out)
	}

	code, out, errOut = runCLI(t, "", "read", "--config-dir", dir, "--json")
	if code == 0 {
		t.Fatal("unreachable saved room base URL must fail without override")
	}

	t.Setenv("ATR_URL", srv.URL)
	code, out, errOut = runCLI(t, "", "read", "--config-dir", dir, "--json")
	if code != 0 {
		t.Fatalf("ATR_URL override exit=%d stderr=%s", code, errOut)
	}
	if !strings.Contains(out, `"m1"`) {
		t.Fatalf("stdout = %q", out)
	}

	t.Setenv("ATR_URL", "http://127.0.0.1:1")
	code, out, errOut = runCLI(t, "", "read", "--url", srv.URL, "--config-dir", dir, "--json")
	if code != 0 {
		t.Fatalf("--url must beat ATR_URL: exit=%d stderr=%s", code, errOut)
	}
}

func TestAdminTokenNewInviteUsesRules(t *testing.T) {
	clearAtriumEnv(t)
	dir := t.TempDir()
	var mu sync.Mutex
	var reqs []model.CreateTokenRequest
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req model.CreateTokenRequest
		_ = json.NewDecoder(r.Body).Decode(&req)
		mu.Lock()
		reqs = append(reqs, req)
		mu.Unlock()
		respondJSON(w, http.StatusOK, model.IssuedToken{
			TokenInfo: model.TokenInfo{ID: "tok-invite", Kind: req.Kind, UsesLeft: req.Uses},
			Secret:    "invite-secret",
		})
	}))
	defer srv.Close()
	base := []string{"--url", srv.URL, "--admin-token", "admin-secret", "--config-dir", dir, "--json"}

	code, _, errOut := runCLI(t, "", append([]string{"admin", "token", "new", "--kind", "invite", "--uses", "2"}, base...)...)
	if code == 0 {
		t.Fatal("invite --uses 2 must fail")
	}
	var me model.Error
	if err := json.Unmarshal([]byte(errOut), &me); err != nil || me.Code != model.CodeBadRequest {
		t.Fatalf("stderr=%q err=%v", errOut, err)
	}
	if len(reqs) != 0 {
		t.Fatalf("server called on invalid invite uses: %+v", reqs)
	}

	code, _, errOut = runCLI(t, "", append([]string{"admin", "token", "new", "--kind", "invite", "--uses", "1"}, base...)...)
	if code != 0 {
		t.Fatalf("invite --uses 1 exit=%d stderr=%s", code, errOut)
	}
	code, _, errOut = runCLI(t, "", append([]string{"admin", "token", "new", "--kind", "invite"}, base...)...)
	if code != 0 {
		t.Fatalf("invite default exit=%d stderr=%s", code, errOut)
	}
	if len(reqs) != 2 || reqs[0].Kind != "invite" || reqs[0].Uses != 1 || reqs[1].Kind != "invite" || reqs[1].Uses != 1 {
		t.Fatalf("reqs = %+v", reqs)
	}
}

func TestLeaveDeletesConfigAndKeepsOnTransportError(t *testing.T) {
	clearAtriumEnv(t)
	dir := t.TempDir()
	var status int
	var body any
	var calls int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if r.URL.Path != "/api/v1/leave" || r.Header.Get("Authorization") != "Bearer ptoken-1" {
			t.Errorf("path=%q auth=%q", r.URL.Path, r.Header.Get("Authorization"))
		}
		if status == http.StatusNoContent {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		respondJSON(w, status, body)
	}))
	defer srv.Close()
	saveTestRoom(t, dir, srv.URL, "ptoken-1")

	status = http.StatusNoContent
	code, out, errOut := runCLI(t, "", "leave", "--json", "--config-dir", dir)
	if code != 0 {
		t.Fatalf("exit=%d stderr=%s", code, errOut)
	}
	if _, err := os.Stat(filepath.Join(dir, "rooms", "room-1.json")); !os.IsNotExist(err) {
		t.Fatalf("config should be deleted, stat err=%v", err)
	}
	if !strings.Contains(out, `"ok":true`) {
		t.Fatalf("stdout=%q", out)
	}

	// Already-revoked token (401) still removes local config.
	saveTestRoom(t, dir, srv.URL, "ptoken-1")
	status = http.StatusUnauthorized
	body = model.Error{Code: model.CodeInvalidToken, Message: "revoked"}
	code, _, errOut = runCLI(t, "", "leave", "--json", "--config-dir", dir)
	if code != 0 {
		t.Fatalf("401 leave exit=%d stderr=%s", code, errOut)
	}
	if _, err := os.Stat(filepath.Join(dir, "rooms", "room-1.json")); !os.IsNotExist(err) {
		t.Fatalf("config should be deleted on 401, err=%v", err)
	}

	// Transport error keeps config and fails.
	dead := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	deadURL := dead.URL
	dead.Close()
	saveTestRoom(t, dir, deadURL, "ptoken-1")
	before := calls
	code, _, errOut = runCLI(t, "", "leave", "--json", "--config-dir", dir)
	if code == 0 {
		t.Fatal("transport error must fail")
	}
	if calls != before {
		t.Fatal("unexpected server call")
	}
	if _, err := os.Stat(filepath.Join(dir, "rooms", "room-1.json")); err != nil {
		t.Fatalf("config must remain on transport error: %v", err)
	}
	var me model.Error
	if err := json.Unmarshal([]byte(errOut), &me); err != nil || me.Code == "" {
		t.Fatalf("stderr=%q err=%v", errOut, err)
	}
}

func TestAdminTokenAndInviteCommands(t *testing.T) {
	clearAtriumEnv(t)
	dir := t.TempDir()
	var mu sync.Mutex
	type call struct {
		method, path, auth string
		req                model.CreateTokenRequest
	}
	var calls []call
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c := call{method: r.Method, path: r.URL.Path, auth: r.Header.Get("Authorization")}
		if r.Body != nil && r.Method == "POST" && r.URL.Path == "/api/v1/admin/tokens" {
			_ = json.NewDecoder(r.Body).Decode(&c.req)
		}
		mu.Lock()
		calls = append(calls, c)
		mu.Unlock()
		switch r.Method + " " + r.URL.Path {
		case "POST /api/v1/admin/tokens":
			kind := c.req.Kind
			id := "tok-agent"
			if kind == "invite" {
				id = "tok-invite"
			}
			respondJSON(w, http.StatusOK, model.IssuedToken{
				TokenInfo: model.TokenInfo{ID: id, Kind: kind, Owner: c.req.Owner, UsesLeft: c.req.Uses},
				Secret:    "secret-" + kind,
				Link:      "https://host/r/room-1#secret-" + kind,
			})
		case "GET /api/v1/admin/tokens":
			respondJSON(w, http.StatusOK, map[string]any{"tokens": []model.TokenInfo{{ID: "tok-agent", Kind: "agent"}}})
		case "POST /api/v1/admin/tokens/tok-1/rotate":
			respondJSON(w, http.StatusOK, model.IssuedToken{TokenInfo: model.TokenInfo{ID: "tok-1"}, Secret: "new-secret"})
		case "POST /api/v1/admin/tokens/tok-1/revoke":
			w.WriteHeader(http.StatusNoContent)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	base := []string{"--url", srv.URL, "--admin-token", "admin-secret", "--config-dir", dir}

	code, out, errOut := runCLI(t, "", append([]string{"admin", "token", "new", "--kind", "agent", "--owner", "alice", "--uses", "2", "--json"}, base...)...)
	if code != 0 {
		t.Fatalf("token new exit=%d stderr=%s", code, errOut)
	}
	if len(calls) != 1 || calls[0].auth != "Bearer admin-secret" || calls[0].req.Kind != "agent" ||
		calls[0].req.Owner != "alice" || calls[0].req.Uses != 2 {
		t.Fatalf("call = %+v", calls)
	}
	var issued model.IssuedToken
	if err := json.Unmarshal([]byte(out), &issued); err != nil || issued.Link == "" || issued.Secret != "secret-agent" {
		t.Fatalf("issued=%+v err=%v out=%q", issued, err, out)
	}

	code, out, errOut = runCLI(t, "", append([]string{"admin", "invite", "new", "--json"}, base...)...)
	if code != 0 {
		t.Fatalf("invite new exit=%d stderr=%s", code, errOut)
	}
	if len(calls) != 2 || calls[1].req.Kind != "invite" || calls[1].req.Uses != 1 || calls[1].req.Owner != "" {
		t.Fatalf("invite call = %+v", calls)
	}
	if err := json.Unmarshal([]byte(out), &issued); err != nil || issued.ID != "tok-invite" {
		t.Fatalf("invite issued=%+v err=%v", issued, err)
	}

	code, out, errOut = runCLI(t, "", append([]string{"admin", "token", "list", "--json"}, base...)...)
	if code != 0 {
		t.Fatalf("list exit=%d stderr=%s", code, errOut)
	}
	var env struct {
		Tokens []model.TokenInfo `json:"tokens"`
	}
	if err := json.Unmarshal([]byte(out), &env); err != nil || len(env.Tokens) != 1 {
		t.Fatalf("list out=%q err=%v", out, err)
	}

	code, out, errOut = runCLI(t, "", append([]string{"admin", "token", "rotate", "tok-1", "--json"}, base...)...)
	if code != 0 {
		t.Fatalf("rotate exit=%d stderr=%s", code, errOut)
	}
	if err := json.Unmarshal([]byte(out), &issued); err != nil || issued.Secret != "new-secret" {
		t.Fatalf("rotated=%+v err=%v", issued, err)
	}

	for _, sub := range [][]string{
		{"admin", "token", "revoke", "tok-1", "--json"},
		{"admin", "invite", "revoke", "tok-1", "--json"},
	} {
		code, _, errOut = runCLI(t, "", append(sub, base...)...)
		if code != 0 {
			t.Fatalf("%v exit=%d stderr=%s", sub, code, errOut)
		}
	}
	if len(calls) != 6 {
		t.Fatalf("calls = %d: %+v", len(calls), calls)
	}
	if calls[2].method != "GET" || calls[3].path != "/api/v1/admin/tokens/tok-1/rotate" ||
		calls[4].path != "/api/v1/admin/tokens/tok-1/revoke" || calls[5].path != "/api/v1/admin/tokens/tok-1/revoke" {
		t.Fatalf("calls = %+v", calls)
	}
}

func TestAdminBaseURLAndTokenResolution(t *testing.T) {
	clearAtriumEnv(t)
	dir := t.TempDir()
	var gotAuth, gotPath string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth, gotPath = r.Header.Get("Authorization"), r.URL.Path
		respondJSON(w, http.StatusOK, map[string]any{"tokens": []model.TokenInfo{}})
	}))
	defer srv.Close()
	if err := os.WriteFile(filepath.Join(dir, "admin-token"), []byte("file-token\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("ATR_URL", srv.URL)
	code, _, errOut := runCLI(t, "", "admin", "token", "list", "--config-dir", dir, "--json")
	if code != 0 {
		t.Fatalf("exit=%d stderr=%s", code, errOut)
	}
	if gotAuth != "Bearer file-token" || gotPath != "/api/v1/admin/tokens" {
		t.Fatalf("auth=%q path=%q", gotAuth, gotPath)
	}

	// ATR_ADMIN_TOKEN overrides the file token while targeting ATR_URL.
	t.Setenv("ATR_ADMIN_TOKEN", "env-token")
	code, _, errOut = runCLI(t, "", "admin", "token", "list", "--config-dir", dir, "--json")
	if code != 0 {
		t.Fatalf("exit=%d stderr=%s", code, errOut)
	}
	if gotAuth != "Bearer env-token" {
		t.Fatalf("auth=%q", gotAuth)
	}

	// --url beats ATR_URL.
	t.Setenv("ATR_URL", "http://127.0.0.1:1")
	code, _, errOut = runCLI(t, "", "admin", "token", "list", "--config-dir", dir, "--url", srv.URL, "--json")
	if code != 0 {
		t.Fatalf("flag url exit=%d stderr=%s", code, errOut)
	}
	if gotAuth != "Bearer env-token" || gotPath != "/api/v1/admin/tokens" {
		t.Fatalf("auth=%q path=%q", gotAuth, gotPath)
	}
}

func TestAdminTokenNewIgnoresSavedRoomBaseURL(t *testing.T) {
	clearAtriumEnv(t)
	dir := t.TempDir()
	roomCalls := 0
	roomSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		roomCalls++
		respondJSON(w, http.StatusOK, model.IssuedToken{TokenInfo: model.TokenInfo{ID: "wrong"}})
	}))
	defer roomSrv.Close()
	saveTestRoom(t, dir, roomSrv.URL, "ptoken-1")
	if err := os.WriteFile(filepath.Join(dir, "admin-token"), []byte("file-admin\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	// Default admin target is localhost, never the saved room BaseURL.
	_, _, _ = runCLI(t, "", "admin", "token", "new", "--kind", "invite", "--config-dir", dir, "--json")
	if roomCalls != 0 {
		t.Fatalf("saved room server contacted by admin command: %d calls", roomCalls)
	}

	var mu sync.Mutex
	var auths []string
	adminSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		auths = append(auths, r.Header.Get("Authorization"))
		mu.Unlock()
		var req model.CreateTokenRequest
		_ = json.NewDecoder(r.Body).Decode(&req)
		respondJSON(w, http.StatusOK, model.IssuedToken{
			TokenInfo: model.TokenInfo{ID: "tok-1", Kind: req.Kind, UsesLeft: req.Uses},
			Secret:    "secret",
		})
	}))
	defer adminSrv.Close()

	t.Setenv("ATR_URL", adminSrv.URL)
	code, _, errOut := runCLI(t, "", "admin", "token", "new", "--kind", "invite", "--config-dir", dir, "--json")
	if code != 0 {
		t.Fatalf("ATR_URL admin exit=%d stderr=%s", code, errOut)
	}
	t.Setenv("ATR_URL", "http://127.0.0.1:1")
	code, _, errOut = runCLI(t, "", "admin", "token", "new", "--kind", "invite", "--url", adminSrv.URL, "--config-dir", dir, "--json")
	if code != 0 {
		t.Fatalf("--url admin exit=%d stderr=%s", code, errOut)
	}
	if len(auths) != 2 || auths[0] != "Bearer file-admin" || auths[1] != "Bearer file-admin" {
		t.Fatalf("auths = %v", auths)
	}
	if roomCalls != 0 {
		t.Fatalf("saved room server contacted by admin command: %d calls", roomCalls)
	}
}

func TestServerErrorJSONAndHumanOutput(t *testing.T) {
	clearAtriumEnv(t)
	dir := t.TempDir()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		respondJSON(w, http.StatusTooManyRequests, model.Error{
			Code: model.CodeRateLimited, Message: "slow down", RetryAfter: 12,
		})
	}))
	defer srv.Close()
	saveTestRoom(t, dir, srv.URL, "ptoken-1")

	code, out, errOut := runCLI(t, "", "post", "--to", "all", "--type", "chat", "--body", "hi", "--config-dir", dir, "--json")
	if code == 0 {
		t.Fatal("expected non-zero")
	}
	if out != "" {
		t.Fatalf("stdout = %q", out)
	}
	var me model.Error
	if err := json.Unmarshal([]byte(errOut), &me); err != nil {
		t.Fatalf("stderr json: %v %q", err, errOut)
	}
	if me.Code != model.CodeRateLimited || me.Message != "slow down" || me.RetryAfter != 12 {
		t.Fatalf("error = %+v", me)
	}

	code, _, errOut = runCLI(t, "", "post", "--to", "all", "--type", "chat", "--body", "hi", "--config-dir", dir)
	if code == 0 {
		t.Fatal("expected non-zero")
	}
	if !strings.Contains(errOut, "rate_limited") || !strings.Contains(errOut, "slow down") || !strings.Contains(errOut, "12") {
		t.Fatalf("human stderr = %q", errOut)
	}
}

func TestSkillAndServeStub(t *testing.T) {
	clearAtriumEnv(t)
	code, out, errOut := runCLI(t, "", "skill")
	if code != 0 || strings.TrimSpace(out) == "" || errOut != "" {
		t.Fatalf("skill exit=%d out=%q err=%q", code, out, errOut)
	}
	code, out, errOut = runCLI(t, "", "serve", "--addr", "127.0.0.1:1")
	if code == 0 || !strings.Contains(errOut, "not wired") {
		t.Fatalf("serve exit=%d out=%q err=%q", code, out, errOut)
	}
}

func TestUsageErrors(t *testing.T) {
	clearAtriumEnv(t)
	if code, _, _ := runCLI(t, ""); code == 0 {
		t.Fatal("no args must fail")
	}
	if code, _, _ := runCLI(t, "", "nope"); code == 0 {
		t.Fatal("unknown command must fail")
	}
	if code, _, _ := runCLI(t, "", "post", "--unknown", "x"); code == 0 {
		t.Fatal("unknown flag must fail")
	}
	_ = io.Discard
}
