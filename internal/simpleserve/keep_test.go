package simpleserve

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"atrium/internal/roomstate"
)

func writeKeptChat(t *testing.T, xdg, slug string, messages ...string) (*roomstate.File, string) {
	t.Helper()
	root := filepath.Join(xdg, "atrium", "chats")
	dir := filepath.Join(root, slug)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	roomFile := &roomstate.File{
		RoomID:     "room_keptstart1",
		RoomName:   "kept-start-room",
		HumanToken: "kept-human-link",
		AgentToken: "kept-agent-link",
		CreatedAt:  time.Date(2026, 12, 31, 12, 0, 0, 0, time.UTC),
	}
	if err := roomstate.Save(filepath.Join(dir, "room.json"), roomFile); err != nil {
		t.Fatal(err)
	}
	history := make([]map[string]any, 0, len(messages))
	for i, body := range messages {
		history = append(history, map[string]any{
			"seq":        i + 1,
			"id":         fmt.Sprintf("m_%d", i+1),
			"from_id":    "hum_seed",
			"from":       "seed",
			"from_kind":  "human",
			"body":       body,
			"created_at": "2026-12-31T12:00:00Z",
		})
	}
	state := map[string]any{
		"version":     1,
		"room_id":     roomFile.RoomID,
		"seq":         len(messages),
		"csrf_secret": strings.Repeat("ab", 32),
		"history":     history,
		"members":     []any{},
	}
	data, err := json.Marshal(state)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "state.json"), data, 0o600); err != nil {
		t.Fatal(err)
	}
	return roomFile, dir
}

func TestResolveKeptChat(t *testing.T) {
	xdg := t.TempDir()
	t.Setenv("XDG_DATA_HOME", xdg)
	roomFile, chatDir := writeKeptChat(t, xdg, "my-chat", "remembered message")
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
			"--chat", "my-chat", "--local",
		}, &out, &errOut)
	}()
	waitForText(t, &out, "Atrium is running", 5*time.Second)
	for _, want := range []string{
		"Chat dir: " + chatDir,
		"Human link: http://" + addr + "/chat#" + roomFile.HumanToken,
		"Agent link: http://" + addr + "/agent#" + roomFile.AgentToken,
		"Resume this kept chat later with: atr serve --chat my-chat",
	} {
		if !strings.Contains(out.String(), want) {
			t.Fatalf("startup output missing %q:\n%s", want, out.String())
		}
	}

	base := "http://" + addr
	joinBody, _ := json.Marshal(map[string]any{"kind": "agent", "name": "bee", "token": roomFile.AgentToken})
	resp, err := http.Post(base+"/api/v1/join", "application/json", bytes.NewReader(joinBody))
	if err != nil {
		t.Fatalf("join: %v", err)
	}
	var joinResp struct {
		ParticipantToken string `json:"participant_token"`
		KeptAs           string `json:"kept_as"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&joinResp); err != nil {
		resp.Body.Close()
		t.Fatal(err)
	}
	resp.Body.Close()
	if joinResp.ParticipantToken == "" {
		t.Fatal("missing participant token")
	}
	if joinResp.KeptAs != "my-chat" {
		t.Fatalf("join kept_as = %q, want my-chat", joinResp.KeptAs)
	}

	req, _ := http.NewRequest(http.MethodGet, base+"/api/v1/messages?limit=50", nil)
	req.Header.Set("Authorization", "Bearer "+joinResp.ParticipantToken)
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("list messages: %v", err)
	}
	raw, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	var listResp struct {
		Messages []struct {
			Body string `json:"body"`
		} `json:"messages"`
	}
	if err := json.Unmarshal(raw, &listResp); err != nil {
		t.Fatalf("parse messages: %v (%s)", err, raw)
	}
	if len(listResp.Messages) != 1 || listResp.Messages[0].Body != "remembered message" {
		t.Fatalf("kept history not loaded: %+v", listResp.Messages)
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
	if _, err := os.Stat(filepath.Join(stateDir, roomFile.RoomID+".json")); !os.IsNotExist(err) {
		t.Fatalf("ephemeral state file created during --chat run: %v", err)
	}
	if _, err := os.Stat(filepath.Join(chatDir, "state.json")); err != nil {
		t.Fatalf("kept state missing: %v", err)
	}
}

func TestChatAndRoomNameConflict(t *testing.T) {
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	var out, errOut bytes.Buffer
	code := run(context.Background(), []string{"--chat", "my-chat", "--room-name", "room-a"}, &out, &errOut)
	if code != 2 {
		t.Fatalf("exit = %d, want 2; stderr=%s", code, errOut.String())
	}
	if !strings.Contains(errOut.String(), "mutually exclusive") {
		t.Fatalf("stderr = %q, want mutually exclusive error", errOut.String())
	}
}

func TestKeptChatMissingAndMalformed(t *testing.T) {
	xdg := t.TempDir()
	t.Setenv("XDG_DATA_HOME", xdg)
	runQuiet := func(slug string) (int, string) {
		var out, errOut bytes.Buffer
		code := run(context.Background(), []string{
			"--addr", "127.0.0.1:0", "--config-dir", t.TempDir(), "--state-dir", t.TempDir(),
			"--chat", slug, "--local",
		}, &out, &errOut)
		return code, errOut.String()
	}
	code, errText := runQuiet("missing-chat")
	if code != 1 || !strings.Contains(errText, "chat not found") {
		t.Fatalf("missing chat: code=%d stderr=%q", code, errText)
	}

	brokenDir := filepath.Join(xdg, "atrium", "chats", "broken")
	if err := os.MkdirAll(brokenDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(brokenDir, "room.json"), []byte("not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	code, errText = runQuiet("broken")
	if code != 1 || !strings.Contains(errText, "malformed") {
		t.Fatalf("malformed room.json: code=%d stderr=%q", code, errText)
	}

	noStateDir := filepath.Join(xdg, "atrium", "chats", "no-state")
	if err := os.MkdirAll(noStateDir, 0o700); err != nil {
		t.Fatal(err)
	}
	validRoom := &roomstate.File{
		RoomID: "room_nostate1", RoomName: "no-state", HumanToken: "h", AgentToken: "a",
		CreatedAt: time.Date(2026, 12, 31, 12, 0, 0, 0, time.UTC),
	}
	if err := roomstate.Save(filepath.Join(noStateDir, "room.json"), validRoom); err != nil {
		t.Fatal(err)
	}
	code, errText = runQuiet("no-state")
	if code != 1 || !strings.Contains(errText, "malformed") {
		t.Fatalf("missing state.json: code=%d stderr=%q", code, errText)
	}
}

func TestUnkeepFromChatStart(t *testing.T) {
	xdg := t.TempDir()
	t.Setenv("XDG_DATA_HOME", xdg)
	roomFile, chatDir := writeKeptChat(t, xdg, "my-chat")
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
			"--chat", "my-chat", "--local",
		}, &out, &errOut)
	}()
	waitForText(t, &out, "Atrium is running", 5*time.Second)

	base := "http://" + addr
	joinBody, _ := json.Marshal(map[string]any{"kind": "human", "name": "alice", "token": roomFile.HumanToken})
	resp, err := http.Post(base+"/api/v1/join", "application/json", bytes.NewReader(joinBody))
	if err != nil {
		cancel()
		t.Fatalf("join: %v", err)
	}
	var joinResp struct {
		CSRFToken string `json:"csrf_token"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&joinResp); err != nil {
		resp.Body.Close()
		cancel()
		t.Fatal(err)
	}
	resp.Body.Close()
	if len(resp.Cookies()) == 0 || joinResp.CSRFToken == "" {
		cancel()
		t.Fatal("join did not return session cookie and csrf token")
	}
	cookie := resp.Cookies()[0]

	req, _ := http.NewRequest(http.MethodDelete, base+"/api/v1/keep", nil)
	req.Header.Set("Cookie", cookie.Name+"="+cookie.Value)
	req.Header.Set("Origin", base)
	req.Header.Set("X-CSRF-Token", joinResp.CSRFToken)
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		cancel()
		t.Fatalf("unkeep: %v", err)
	}
	raw, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		cancel()
		t.Fatalf("unkeep status = %d: %s", resp.StatusCode, raw)
	}
	if _, err := os.Stat(chatDir); !os.IsNotExist(err) {
		cancel()
		t.Fatalf("kept dir still present after unkeep: %v", err)
	}
	restored, ok, err := roomstate.Load(filepath.Join(cfgDir, "rooms", roomFile.RoomID+".json"))
	if err != nil || !ok || *restored != *roomFile {
		cancel()
		t.Fatalf("room config not restored: ok=%v err=%v got=%+v", ok, err, restored)
	}
	statePath := filepath.Join(stateDir, roomFile.RoomID+".json")
	if _, err := os.Stat(statePath); err != nil {
		cancel()
		t.Fatalf("ephemeral state not written: %v", err)
	}

	hresp, err := http.Get(base + "/healthz")
	if err != nil {
		cancel()
		t.Fatalf("healthz after unkeep: %v", err)
	}
	hresp.Body.Close()
	if hresp.StatusCode != http.StatusOK {
		cancel()
		t.Fatalf("healthz status after unkeep = %d", hresp.StatusCode)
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

func TestKeptChatIsLockedAcrossStateDirs(t *testing.T) {
	xdg := t.TempDir()
	t.Setenv("XDG_DATA_HOME", xdg)
	_, chatDir := writeKeptChat(t, xdg, "locked-chat")
	cfgDir := t.TempDir()
	addr := freeTCPAddr(t)
	var out, errOut lockedBuffer
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan int, 1)
	go func() {
		done <- run(ctx, []string{
			"--addr", addr, "--config-dir", cfgDir, "--state-dir", t.TempDir(),
			"--chat", "locked-chat", "--local",
		}, &out, &errOut)
	}()
	waitForText(t, &out, "Atrium is running", 5*time.Second)

	var out2, errOut2 bytes.Buffer
	code := run(context.Background(), []string{
		"--addr", freeTCPAddr(t), "--config-dir", cfgDir, "--state-dir", t.TempDir(),
		"--chat", "locked-chat", "--local",
	}, &out2, &errOut2)
	if code != 1 || !strings.Contains(errOut2.String(), "already locked") {
		cancel()
		t.Fatalf("second kept run: code=%d stderr=%q", code, errOut2.String())
	}
	if _, err := os.Stat(filepath.Join(chatDir, "state.json")); err != nil {
		cancel()
		t.Fatalf("kept state missing after lock refusal: %v", err)
	}
	cancel()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("first run did not exit after cancel")
	}
}

func TestChatsCommandLists(t *testing.T) {
	xdg := t.TempDir()
	t.Setenv("XDG_DATA_HOME", xdg)
	var out, errOut bytes.Buffer
	if code := Chats(nil, &out, &errOut); code != 0 {
		t.Fatalf("Chats empty exit = %d; stderr=%s", code, errOut.String())
	}
	if !strings.Contains(out.String(), "No kept chats") {
		t.Fatalf("empty Chats output = %q", out.String())
	}

	writeKeptChat(t, xdg, "beta", "one", "two")
	writeKeptChat(t, xdg, "alpha", "one")
	broken := filepath.Join(xdg, "atrium", "chats", "broken")
	if err := os.MkdirAll(broken, 0o700); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	errOut.Reset()
	if code := Chats(nil, &out, &errOut); code != 0 {
		t.Fatalf("Chats exit = %d; stderr=%s", code, errOut.String())
	}
	if !strings.Contains(errOut.String(), "warning") || !strings.Contains(errOut.String(), "broken") {
		t.Fatalf("Chats stderr = %q, want warning naming broken", errOut.String())
	}
	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	if len(lines) != 2 {
		t.Fatalf("Chats lines = %v", lines)
	}
	for i, tc := range []struct {
		name     string
		messages string
	}{
		{"alpha", "1 messages"},
		{"beta", "2 messages"},
	} {
		parts := strings.Split(lines[i], "\t")
		if len(parts) != 3 {
			t.Fatalf("line %d = %q, want 3 tab-separated columns", i, lines[i])
		}
		if parts[0] != tc.name || parts[1] != tc.messages {
			t.Fatalf("line %d = %q, want %s / %s", i, lines[i], tc.name, tc.messages)
		}
		if _, err := time.Parse(time.RFC3339, parts[2]); err != nil {
			t.Fatalf("line %d timestamp %q not RFC3339: %v", i, parts[2], err)
		}
	}
}

func TestChatFlagExplicitEmptyRejected(t *testing.T) {
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	for _, args := range [][]string{
		{"--chat", "", "--local"},
		{"--chat=", "--local"},
		{"--chat", "   ", "--local"},
	} {
		var out, errOut bytes.Buffer
		code := run(context.Background(), args, &out, &errOut)
		if code != 2 {
			t.Fatalf("args %v exit = %d, want 2; stderr=%s", args, code, errOut.String())
		}
		if !strings.Contains(errOut.String(), "--chat requires") {
			t.Fatalf("args %v stderr = %q, want --chat requires error", args, errOut.String())
		}
	}
}

func TestStartupWithoutHomeUsesExplicitDirs(t *testing.T) {
	t.Setenv("HOME", "")
	t.Setenv("XDG_DATA_HOME", "")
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
			"--room-name", "no-home-room", "--local",
		}, &out, &errOut)
	}()
	waitForText(t, &out, "Atrium is running", 5*time.Second)
	resp, err := http.Get("http://" + addr + "/healthz")
	if err != nil {
		cancel()
		t.Fatalf("healthz: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		cancel()
		t.Fatalf("healthz status = %d", resp.StatusCode)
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

func writeKeptChatWithAttachment(t *testing.T, xdg, slug string) (*roomstate.File, string, string, []byte) {
	t.Helper()
	root := filepath.Join(xdg, "atrium", "chats")
	dir := filepath.Join(root, slug)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	roomFile := &roomstate.File{
		RoomID: "room_keptfile1", RoomName: "kept-file-room",
		HumanToken: "kept-file-human", AgentToken: "kept-file-agent",
		CreatedAt: time.Date(2026, 12, 31, 12, 0, 0, 0, time.UTC),
	}
	if err := roomstate.Save(filepath.Join(dir, "room.json"), roomFile); err != nil {
		t.Fatal(err)
	}
	data := []byte("kept attachment bytes")
	attID := "f_keptfile1"
	state := map[string]any{
		"version":     1,
		"room_id":     roomFile.RoomID,
		"seq":         1,
		"csrf_secret": strings.Repeat("cd", 32),
		"history": []any{map[string]any{
			"seq": 1, "id": "m_file_seed", "from_id": "hum_seed", "from": "seed",
			"from_kind": "human", "body": "file message", "created_at": "2026-12-31T12:00:00Z",
			"attachment": map[string]any{
				"id": attID, "name": "notes.txt", "size": len(data), "mime": "text/plain",
			},
		}},
		"members": []any{},
	}
	raw, err := json.Marshal(state)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "state.json"), raw, 0o600); err != nil {
		t.Fatal(err)
	}
	blobDir := filepath.Join(dir, roomFile.RoomID+"-files")
	if err := os.MkdirAll(blobDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(blobDir, attID), data, 0o600); err != nil {
		t.Fatal(err)
	}
	return roomFile, dir, attID, data
}

func fetchAttachment(t *testing.T, base, bearerToken, id string) []byte {
	t.Helper()
	req, err := http.NewRequest(http.MethodGet, base+"/api/v1/files/"+id, nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+bearerToken)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("download attachment: %v", err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("download attachment status = %d: %s", resp.StatusCode, raw)
	}
	return raw
}

func TestKeptChatAttachmentSurvivesRestartAndUnkeep(t *testing.T) {
	xdg := t.TempDir()
	t.Setenv("XDG_DATA_HOME", xdg)
	roomFile, chatDir, attID, data := writeKeptChatWithAttachment(t, xdg, "file-chat")
	cfgDir := t.TempDir()
	stateDir := t.TempDir()

	startRun := func(addr string) (context.CancelFunc, chan int, *lockedBuffer, *lockedBuffer) {
		var out, errOut lockedBuffer
		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan int, 1)
		go func() {
			done <- run(ctx, []string{
				"--addr", addr, "--config-dir", cfgDir, "--state-dir", stateDir,
				"--chat", "file-chat", "--local",
			}, &out, &errOut)
		}()
		waitForText(t, &out, "Atrium is running", 5*time.Second)
		return cancel, done, &out, &errOut
	}
	joinAgent := func(base string) string {
		body, _ := json.Marshal(map[string]any{"kind": "agent", "name": "bee", "token": roomFile.AgentToken})
		resp, err := http.Post(base+"/api/v1/join", "application/json", bytes.NewReader(body))
		if err != nil {
			t.Fatalf("join agent: %v", err)
		}
		defer resp.Body.Close()
		var jr struct {
			ParticipantToken string `json:"participant_token"`
		}
		if err := json.NewDecoder(resp.Body).Decode(&jr); err != nil {
			t.Fatal(err)
		}
		if jr.ParticipantToken == "" {
			t.Fatalf("join agent status=%d missing token", resp.StatusCode)
		}
		return jr.ParticipantToken
	}

	addr1 := freeTCPAddr(t)
	cancel1, done1, _, err1 := startRun(addr1)
	base1 := "http://" + addr1
	token := joinAgent(base1)
	if got := fetchAttachment(t, base1, token, attID); !bytes.Equal(got, data) {
		cancel1()
		t.Fatalf("attachment after --chat load = %q, want %q", got, data)
	}
	cancel1()
	select {
	case code := <-done1:
		if code != 0 {
			t.Fatalf("first run exit = %d; stderr=%s", code, err1.String())
		}
	case <-time.After(3 * time.Second):
		t.Fatal("first run did not exit")
	}

	addr2 := freeTCPAddr(t)
	cancel2, done2, _, err2 := startRun(addr2)
	defer cancel2()
	base2 := "http://" + addr2
	if got := fetchAttachment(t, base2, token, attID); !bytes.Equal(got, data) {
		t.Fatalf("attachment after --chat restart = %q, want %q", got, data)
	}

	// Unkeep with a human session and verify the attachment still downloads
	// from the restored ephemeral blob directory.
	joinBody, _ := json.Marshal(map[string]any{"kind": "human", "name": "alice", "token": roomFile.HumanToken})
	resp, err := http.Post(base2+"/api/v1/join", "application/json", bytes.NewReader(joinBody))
	if err != nil {
		t.Fatalf("join human: %v", err)
	}
	var joinResp struct {
		CSRFToken string `json:"csrf_token"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&joinResp); err != nil {
		resp.Body.Close()
		t.Fatal(err)
	}
	resp.Body.Close()
	if len(resp.Cookies()) == 0 || joinResp.CSRFToken == "" {
		t.Fatal("missing human cookie/csrf")
	}
	cookie := resp.Cookies()[0]
	delReq, _ := http.NewRequest(http.MethodDelete, base2+"/api/v1/keep", nil)
	delReq.Header.Set("Cookie", cookie.Name+"="+cookie.Value)
	delReq.Header.Set("Origin", base2)
	delReq.Header.Set("X-CSRF-Token", joinResp.CSRFToken)
	delResp, err := http.DefaultClient.Do(delReq)
	if err != nil {
		t.Fatalf("unkeep: %v", err)
	}
	delRaw, _ := io.ReadAll(delResp.Body)
	delResp.Body.Close()
	if delResp.StatusCode != http.StatusOK {
		t.Fatalf("unkeep status = %d: %s", delResp.StatusCode, delRaw)
	}
	if _, err := os.Stat(chatDir); !os.IsNotExist(err) {
		t.Fatalf("kept dir still present after unkeep: %v", err)
	}
	if got := fetchAttachment(t, base2, token, attID); !bytes.Equal(got, data) {
		t.Fatalf("attachment after unkeep = %q, want %q", got, data)
	}
	ephemeralBlob := filepath.Join(stateDir, roomFile.RoomID+"-files", attID)
	if got, err := os.ReadFile(ephemeralBlob); err != nil || !bytes.Equal(got, data) {
		t.Fatalf("ephemeral blob = %q err=%v", got, err)
	}
	cancel2()
	select {
	case code := <-done2:
		if code != 0 {
			t.Fatalf("second run exit = %d; stderr=%s", code, err2.String())
		}
	case <-time.After(3 * time.Second):
		t.Fatal("second run did not exit")
	}
}
