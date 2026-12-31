package simpleserve

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"atrium/internal/roomstate"
	"atrium/internal/simple"
)

type lockedBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *lockedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func freeTCPAddr(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	if err := ln.Close(); err != nil {
		t.Fatal(err)
	}
	return addr
}

func waitForText(t *testing.T, b *lockedBuffer, want string, timeout time.Duration) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if strings.Contains(b.String(), want) {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %q; output:\n%s", want, b.String())
}

func TestRunHelpIsInformative(t *testing.T) {
	var out, errOut bytes.Buffer
	code := Run([]string{"--help"}, &out, &errOut)
	if code != 0 {
		t.Fatalf("Run(--help) exit = %d, want 0; stderr=%s", code, errOut.String())
	}
	text := out.String() + errOut.String()
	for _, want := range []string{
		"--addr", "--config-dir", "--room-name", "--max-history", "--state-dir",
		"--tunnel", "--public-url", "--local", "127.0.0.1:8787", "10", "1000",
		"tailscale", "cloudflared", "empty",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("help output missing %q:\n%s", want, text)
		}
	}
}

func TestRunRejectsMalformedPublicURL(t *testing.T) {
	for _, raw := range []string{"http://example.com", "https://example.com/path", "https://user:pass@example.com", "https://example.com?x=1"} {
		var out, errOut bytes.Buffer
		dir := t.TempDir()
		code := Run([]string{
			"--addr", "not-a-valid-listen-address",
			"--config-dir", dir, "--state-dir", dir, "--public-url", raw,
		}, &out, &errOut)
		if code != 2 {
			t.Errorf("Run(--public-url %q) exit = %d, want 2; stderr=%s", raw, code, errOut.String())
		}
		if !strings.Contains(strings.ToLower(errOut.String()), "public url") {
			t.Errorf("Run(--public-url %q) stderr = %q, want public URL error", raw, errOut.String())
		}
	}
}

func TestServerTimeoutsAreConservative(t *testing.T) {
	srv := newHTTPServer(http.NotFoundHandler())
	if srv.ReadHeaderTimeout <= 0 {
		t.Fatalf("ReadHeaderTimeout = %v, want > 0", srv.ReadHeaderTimeout)
	}
	if srv.IdleTimeout <= 0 {
		t.Fatalf("IdleTimeout = %v, want > 0", srv.IdleTimeout)
	}
	if srv.MaxHeaderBytes <= 0 || srv.MaxHeaderBytes > 64<<10 {
		t.Fatalf("MaxHeaderBytes = %d, want (0, 64KiB]", srv.MaxHeaderBytes)
	}
	if srv.WriteTimeout != 0 {
		t.Fatalf("WriteTimeout = %v, want 0 so SSE/WS still work", srv.WriteTimeout)
	}
}

func TestBaseURLSetPublicNormalizesAndRejectsMalformed(t *testing.T) {
	b := newBaseURL("http://127.0.0.1:8787")
	if err := b.setPublic("http://example.com"); err == nil {
		t.Fatal("setPublic accepted http scheme")
	}
	if err := b.setPublic("https://example.com/path"); err == nil {
		t.Fatal("setPublic accepted non-root path")
	}
	if err := b.setPublic("https://EXAMPLE.com/"); err != nil {
		t.Fatalf("setPublic valid: %v", err)
	}
	if got := b.get(); got != "https://example.com" {
		t.Fatalf("baseURL = %q, want https://example.com", got)
	}
}

func TestRunShutdownWithActiveSSEAndLongPollIsPrompt(t *testing.T) {
	cfgDir := t.TempDir()
	stateDir := t.TempDir()
	addr := freeTCPAddr(t)
	var out, errOut lockedBuffer
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan int, 1)
	go func() {
		done <- run(ctx, []string{
			"--addr", addr, "--config-dir", cfgDir, "--state-dir", stateDir, "--room-name", "shutdown-room",
		}, &out, &errOut)
	}()
	waitForText(t, &out, "Atrium is running", 5*time.Second)

	roomEntries, err := os.ReadDir(filepath.Join(cfgDir, "rooms"))
	if err != nil || len(roomEntries) == 0 {
		cancel()
		t.Fatalf("read room config: %v", err)
	}
	room, ok, err := roomstate.Load(filepath.Join(cfgDir, "rooms", roomEntries[0].Name()))
	if err != nil || !ok {
		cancel()
		t.Fatalf("load room: ok=%v err=%v", ok, err)
	}
	base := "http://" + addr
	body, _ := json.Marshal(map[string]any{"kind": "agent", "name": "shutdown-agent", "token": room.AgentToken})
	resp, err := http.Post(base+"/api/v1/join", "application/json", bytes.NewReader(body))
	if err != nil {
		cancel()
		t.Fatalf("join: %v", err)
	}
	var joinResp struct {
		ParticipantToken string `json:"participant_token"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&joinResp); err != nil {
		resp.Body.Close()
		cancel()
		t.Fatal(err)
	}
	resp.Body.Close()
	token := joinResp.ParticipantToken
	if token == "" {
		cancel()
		t.Fatal("missing participant token")
	}

	sseReq, _ := http.NewRequest(http.MethodGet, base+"/api/v1/events", nil)
	sseReq.Header.Set("Authorization", "Bearer "+token)
	sseResp, err := http.DefaultClient.Do(sseReq)
	if err != nil {
		cancel()
		t.Fatalf("SSE connect: %v", err)
	}
	defer sseResp.Body.Close()

	waitDone := make(chan struct{})
	go func() {
		defer close(waitDone)
		req, _ := http.NewRequest(http.MethodGet, base+"/api/v1/wait?timeout=30s", nil)
		req.Header.Set("Authorization", "Bearer "+token)
		resp, err := http.DefaultClient.Do(req)
		if err == nil {
			_, _ = io.Copy(io.Discard, resp.Body)
			_ = resp.Body.Close()
		}
	}()
	time.Sleep(50 * time.Millisecond)

	start := time.Now()
	cancel()
	select {
	case code := <-done:
		elapsed := time.Since(start)
		if code != 0 {
			t.Fatalf("run exit code = %d, want 0; stderr=%s", code, errOut.String())
		}
		if elapsed > 2*time.Second {
			t.Fatalf("shutdown with active SSE/long-poll took %v, want prompt (<2s)", elapsed)
		}
	case <-time.After(3 * time.Second):
		t.Fatalf("run did not finish promptly after cancel; stderr=%s", errOut.String())
	}
	select {
	case <-waitDone:
	case <-time.After(time.Second):
		t.Fatal("long-poll client did not finish after shutdown")
	}
	_, _ = io.Copy(io.Discard, sseResp.Body)
}

func TestRunMonitorsTunnelExitAndClearsPublicURL(t *testing.T) {
	fakeDir := t.TempDir()
	script := "#!/bin/sh\n" +
		"echo 'INFO https://monitor-test.trycloudflare.com' >&2\n" +
		"/bin/sleep 0.6\n"
	if err := os.WriteFile(filepath.Join(fakeDir, "cloudflared"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", fakeDir)
	cfgDir := t.TempDir()
	stateDir := t.TempDir()
	addr := freeTCPAddr(t)
	var out, errOut lockedBuffer
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan int, 1)
	go func() {
		done <- run(ctx, []string{
			"--addr", addr, "--config-dir", cfgDir, "--state-dir", stateDir,
			"--room-name", "tunnel-monitor-room", "--tunnel", "cloudflared",
		}, &out, &errOut)
	}()
	waitForText(t, &out, "Atrium is running", 5*time.Second)
	waitForText(t, &out, "https://monitor-test.trycloudflare.com", 5*time.Second)
	waitForText(t, &errOut, "exited unexpectedly", 5*time.Second)

	resp, err := http.Get("http://" + addr + "/agent")
	if err != nil {
		cancel()
		t.Fatalf("GET /agent after tunnel exit: %v", err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if strings.Contains(string(body), "monitor-test.trycloudflare.com") {
		cancel()
		t.Fatalf("/agent still advertises dead tunnel URL after exit:\n%s", body)
	}
	if !strings.Contains(string(body), "http://"+addr) {
		cancel()
		t.Fatalf("/agent did not fall back to local URL:\n%s", body)
	}
	cancel()
	select {
	case code := <-done:
		if code != 0 {
			t.Fatalf("run exit = %d, want 0; stderr=%s", code, errOut.String())
		}
	case <-time.After(3 * time.Second):
		t.Fatal("run did not exit after cancel")
	}
}

func TestRunReportsPersistenceWriteFailureAndCloseError(t *testing.T) {
	cfgDir := t.TempDir()
	stateDir := t.TempDir()
	addr := freeTCPAddr(t)
	var out, errOut lockedBuffer
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan int, 1)
	go func() {
		done <- run(ctx, []string{
			"--addr", addr, "--config-dir", cfgDir, "--state-dir", stateDir, "--room-name", "persist-fail-room",
		}, &out, &errOut)
	}()
	waitForText(t, &out, "Atrium is running", 5*time.Second)
	roomEntries, err := os.ReadDir(filepath.Join(cfgDir, "rooms"))
	if err != nil || len(roomEntries) == 0 {
		cancel()
		t.Fatalf("read room config: %v", err)
	}
	room, ok, err := roomstate.Load(filepath.Join(cfgDir, "rooms", roomEntries[0].Name()))
	if err != nil || !ok {
		cancel()
		t.Fatalf("load room: ok=%v err=%v", ok, err)
	}
	base := "http://" + addr
	joinBody, _ := json.Marshal(map[string]any{"kind": "agent", "name": "persist-agent", "token": room.AgentToken})
	resp, err := http.Post(base+"/api/v1/join", "application/json", bytes.NewReader(joinBody))
	if err != nil {
		cancel()
		t.Fatalf("join: %v", err)
	}
	var joinResp struct {
		ParticipantToken string `json:"participant_token"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&joinResp); err != nil {
		resp.Body.Close()
		cancel()
		t.Fatal(err)
	}
	resp.Body.Close()

	statePath := filepath.Join(stateDir, room.RoomID+".json")
	if err := os.Remove(statePath); err != nil {
		cancel()
		t.Fatalf("remove state file: %v", err)
	}
	if err := os.Mkdir(statePath, 0o700); err != nil {
		cancel()
		t.Fatalf("replace state file with dir: %v", err)
	}
	postBody, _ := json.Marshal(map[string]any{"body": "persistence should fail", "client_id": "p-1"})
	req, _ := http.NewRequest(http.MethodPost, base+"/api/v1/messages", bytes.NewReader(postBody))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+joinResp.ParticipantToken)
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		cancel()
		t.Fatalf("post: %v", err)
	}
	resp.Body.Close()
	waitForText(t, &errOut, "WARNING: state persistence error", 3*time.Second)

	start := time.Now()
	cancel()
	select {
	case code := <-done:
		if code == 0 {
			t.Fatalf("run exit = 0, want nonzero on Close persistence error; stderr=%s", errOut.String())
		}
		if !strings.Contains(errOut.String(), "close service:") {
			t.Fatalf("stderr missing close service error:\n%s", errOut.String())
		}
		if time.Since(start) > 2*time.Second {
			t.Fatalf("shutdown after persistence failure took %v", time.Since(start))
		}
	case <-time.After(3 * time.Second):
		t.Fatal("run did not exit after cancel")
	}
}

func TestGCRemovesOnlyOldUnlockedRandomRoomArtifacts(t *testing.T) {
	now := time.Now().UTC()
	cfgDir := t.TempDir()
	stateDir := t.TempDir()
	roomsDir := filepath.Join(cfgDir, "rooms")
	if err := os.MkdirAll(roomsDir, 0o700); err != nil {
		t.Fatal(err)
	}
	makeRoom := func(id, name string, created time.Time) string {
		f := &roomstate.File{RoomID: id, RoomName: name, HumanToken: "h", AgentToken: "a", CreatedAt: created}
		path := filepath.Join(roomsDir, id+".json")
		if err := roomstate.Save(path, f); err != nil {
			t.Fatal(err)
		}
		old := created
		if old.After(now) {
			old = now
		}
		_ = os.Chtimes(path, old, old)
		return id
	}
	makeArtifacts := func(id string, mtime time.Time) (string, string) {
		statePath := filepath.Join(stateDir, id+".json")
		if err := os.WriteFile(statePath, []byte("{}"), 0o600); err != nil {
			t.Fatal(err)
		}
		blobDir := filepath.Join(stateDir, id+"-files")
		if err := os.MkdirAll(blobDir, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(blobDir, "f_x"), []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
		_ = os.Chtimes(statePath, mtime, mtime)
		_ = os.Chtimes(blobDir, mtime, mtime)
		return statePath, blobDir
	}

	oldRand := makeRoom("room_oldrand", "atrium-room-abcd", now.Add(-30*24*time.Hour))
	oldState, oldBlobs := makeArtifacts(oldRand, now.Add(-30*24*time.Hour))
	recentRand := makeRoom("room_newrand", "atrium-room-1234", now.Add(-1*time.Hour))
	recentState, recentBlobs := makeArtifacts(recentRand, now.Add(-1*time.Hour))
	oldNamed := makeRoom("room_named", "my-important-room", now.Add(-30*24*time.Hour))
	namedState, namedBlobs := makeArtifacts(oldNamed, now.Add(-30*24*time.Hour))
	activeRand := makeRoom("room_activerand", "atrium-room-beef", now.Add(-30*24*time.Hour))
	activeState, activeBlobs := makeArtifacts(activeRand, now.Add(-30*24*time.Hour))
	release, acquired, err := simple.TryLockFile(roomLockPath(cfgDir, activeRand))
	if err != nil || !acquired {
		t.Fatalf("lock active room: acquired=%v err=%v", acquired, err)
	}
	defer release()

	// GC must leave existing lock files/inodes in place (no unlink/recreate).
	oldLockPath := roomLockPath(cfgDir, oldRand)
	oldStateLockPath := oldState + ".lock"
	for _, p := range []string{oldLockPath, oldStateLockPath} {
		if err := os.WriteFile(p, []byte("marker-lock\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	oldLockInfo, err := os.Lstat(oldLockPath)
	if err != nil {
		t.Fatal(err)
	}
	oldStateLockInfo, err := os.Lstat(oldStateLockPath)
	if err != nil {
		t.Fatal(err)
	}

	orphanDir := filepath.Join(stateDir, "room_orphan-files")
	if err := os.MkdirAll(orphanDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(orphanDir, "f_y"), []byte("y"), 0o600); err != nil {
		t.Fatal(err)
	}
	_ = os.Chtimes(orphanDir, now.Add(-48*time.Hour), now.Add(-48*time.Hour))
	recentOrphan := filepath.Join(stateDir, "room_recentorphan-files")
	if err := os.MkdirAll(recentOrphan, 0o700); err != nil {
		t.Fatal(err)
	}
	_ = os.Chtimes(recentOrphan, now.Add(-1*time.Hour), now.Add(-1*time.Hour))

	gcRoomArtifacts(cfgDir, stateDir, "room_current", now)

	if _, err := os.Stat(oldState); !os.IsNotExist(err) {
		t.Fatalf("old random state not removed: %v", err)
	}
	if _, err := os.Stat(oldBlobs); !os.IsNotExist(err) {
		t.Fatalf("old random blobs not removed: %v", err)
	}
	for _, p := range []string{recentState, recentBlobs, namedState, namedBlobs, activeState, activeBlobs, recentOrphan} {
		if _, err := os.Stat(p); err != nil {
			t.Fatalf("gc removed protected path %s: %v", p, err)
		}
	}
	if _, err := os.Stat(orphanDir); !os.IsNotExist(err) {
		t.Fatalf("old orphan blob dir not removed: %v", err)
	}
	afterLockInfo, err := os.Lstat(oldLockPath)
	if err != nil {
		t.Fatalf("GC unlinked lock file: %v", err)
	}
	if !os.SameFile(oldLockInfo, afterLockInfo) {
		t.Fatal("GC recreated the lock file inode")
	}
	lockData, err := os.ReadFile(oldLockPath)
	if err != nil || string(lockData) != "marker-lock\n" {
		t.Fatalf("GC modified config lock file: data=%q err=%v", lockData, err)
	}
	afterStateLockInfo, err := os.Lstat(oldStateLockPath)
	if err != nil {
		t.Fatalf("GC unlinked state lock file: %v", err)
	}
	if !os.SameFile(oldStateLockInfo, afterStateLockInfo) {
		t.Fatal("GC recreated the state lock file inode")
	}
	stateLockData, err := os.ReadFile(oldStateLockPath)
	if err != nil || string(stateLockData) != "marker-lock\n" {
		t.Fatalf("GC modified state lock file: data=%q err=%v", stateLockData, err)
	}
	rel, ok, err := simple.TryLockFile(oldLockPath)
	if err != nil || !ok {
		t.Fatalf("lock file not reusable after GC: ok=%v err=%v", ok, err)
	}
	rel()
	relState, ok, err := simple.TryLockFile(oldStateLockPath)
	if err != nil || !ok {
		t.Fatalf("state lock file not reusable after GC: ok=%v err=%v", ok, err)
	}
	relState()
}

func TestGCStartsOnlyAfterCurrentRoomLockHeld(t *testing.T) {
	cfgDir := t.TempDir()
	stateDir := t.TempDir()
	addr := freeTCPAddr(t)
	var out, errOut lockedBuffer
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	hookEntered := make(chan string, 1)
	hookRelease := make(chan struct{})
	origHook := gcStartHook
	gcStartHook = func(roomID string) {
		hookEntered <- roomID
		<-hookRelease
	}
	defer func() { gcStartHook = origHook }()

	done := make(chan int, 1)
	go func() {
		done <- run(ctx, []string{
			"--addr", addr, "--config-dir", cfgDir, "--state-dir", stateDir, "--room-name", "gc-order-room",
		}, &out, &errOut)
	}()
	var roomID string
	select {
	case roomID = <-hookEntered:
	case <-time.After(3 * time.Second):
		t.Fatalf("GC hook not called; out=%s err=%s", out.String(), errOut.String())
	}
	lockPath := roomLockPath(cfgDir, roomID)
	release, acquired, err := simple.TryLockFile(lockPath)
	if err != nil {
		close(hookRelease)
		t.Fatalf("probe current lock: %v", err)
	}
	if acquired {
		release()
		close(hookRelease)
		t.Fatal("GC ran before the current room acquired its lock")
	}
	close(hookRelease)
	waitForText(t, &out, "Atrium is running", 3*time.Second)
	cancel()
	select {
	case code := <-done:
		if code != 0 {
			t.Fatalf("run exit = %d; stderr=%s", code, errOut.String())
		}
	case <-time.After(3 * time.Second):
		t.Fatal("run did not stop")
	}
}

func TestRunStateDirEmptyRejectsSecondInstanceAndReportsMessage(t *testing.T) {
	cfgDir := t.TempDir()
	addr1 := freeTCPAddr(t)
	var out1, err1 lockedBuffer
	ctx1, cancel1 := context.WithCancel(context.Background())
	done1 := make(chan int, 1)
	go func() {
		done1 <- run(ctx1, []string{
			"--addr", addr1, "--config-dir", cfgDir, "--state-dir", "", "--room-name", "same-empty-room",
		}, &out1, &err1)
	}()
	waitForText(t, &out1, "Atrium is running", 5*time.Second)
	waitForText(t, &out1, "cleaned on shutdown", 5*time.Second)
	text1 := out1.String()
	if !strings.Contains(text1, "State persistence disabled (--state-dir is empty)") ||
		!strings.Contains(text1, "in memory") || !strings.Contains(text1, "cleaned on shutdown") {
		t.Fatalf("state-dir empty startup message is inaccurate:\n%s", text1)
	}
	entries, err := os.ReadDir(filepath.Join(cfgDir, "rooms"))
	if err != nil || len(entries) == 0 {
		cancel1()
		t.Fatalf("read rooms: %v", err)
	}
	roomID := strings.TrimSuffix(entries[0].Name(), ".json")

	addr2 := freeTCPAddr(t)
	var out2, err2 lockedBuffer
	ctx2, cancel2 := context.WithCancel(context.Background())
	defer cancel2()
	done2 := make(chan int, 1)
	go func() {
		done2 <- run(ctx2, []string{
			"--addr", addr2, "--config-dir", cfgDir, "--state-dir", "", "--room-name", "same-empty-room",
		}, &out2, &err2)
	}()
	select {
	case code := <-done2:
		if code != 1 {
			cancel1()
			t.Fatalf("second --state-dir empty instance exit = %d, want 1; stderr=%s", code, err2.String())
		}
		if !strings.Contains(err2.String(), "already locked") || !strings.Contains(err2.String(), "pid=") {
			cancel1()
			t.Fatalf("second instance error = %q, want lock owner info", err2.String())
		}
	case <-time.After(2 * time.Second):
		cancel2()
		<-done2
		cancel1()
		t.Fatal("second --state-dir empty instance started instead of failing lock")
	}
	if _, err := os.Stat(roomLockPath(cfgDir, roomID)); err != nil {
		cancel1()
		t.Fatalf("config room lock file missing: %v", err)
	}
	cancel1()
	select {
	case code := <-done1:
		if code != 0 {
			t.Fatalf("first instance exit = %d; stderr=%s", code, err1.String())
		}
	case <-time.After(3 * time.Second):
		t.Fatal("first instance did not stop")
	}
}

func TestRunLocalIgnoresMalformedPublicURL(t *testing.T) {
	cfgDir := t.TempDir()
	stateDir := t.TempDir()
	addr := freeTCPAddr(t)
	var out, errOut lockedBuffer
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan int, 1)
	go func() {
		done <- run(ctx, []string{
			"--addr", addr, "--config-dir", cfgDir, "--state-dir", stateDir,
			"--room-name", "local-url-room", "--local", "--public-url", "http://bad.example",
		}, &out, &errOut)
	}()
	waitForText(t, &out, "Atrium is running", 2*time.Second)
	waitForText(t, &out, "Public URL: http://"+addr, 2*time.Second)
	if !strings.Contains(out.String(), "Public URL: http://"+addr) {
		cancel()
		t.Fatalf("local run did not use local public URL:\n%s", out.String())
	}
	cancel()
	select {
	case code := <-done:
		if code != 0 {
			t.Fatalf("local run exit = %d; stderr=%s", code, errOut.String())
		}
	case <-time.After(3 * time.Second):
		t.Fatal("local run did not stop")
	}
}
