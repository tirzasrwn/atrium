package simple

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"atrium/internal/model"
)

func fileTestConfig(t *testing.T) Config {
	t.Helper()
	dir := t.TempDir()
	return Config{
		Room:           Room{ID: "room_filetest1", Name: "atrium-room-file", CreatedAt: newFakeClock().t},
		HumanTokenHash: hashForTest(humanLinkToken),
		AgentTokenHash: hashForTest(agentLinkToken),
		MaxHistory:     500,
		StatePath:      filepath.Join(dir, "room_filetest1.json"),
	}
}

func newFileTestService(t *testing.T, mutate func(*Config)) (*Service, Member) {
	t.Helper()
	cfg := fileTestConfig(t)
	if mutate != nil {
		mutate(&cfg)
	}
	s, err := New(cfg)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	t.Cleanup(s.Close)
	_, m, err := s.JoinHuman(humanLinkToken, "Alice")
	if err != nil {
		t.Fatalf("JoinHuman: %v", err)
	}
	return s, m
}

func blobFileCount(t *testing.T, s *Service) int {
	t.Helper()
	entries, err := os.ReadDir(s.blobDir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return 0
		}
		t.Fatalf("read blob dir: %v", err)
	}
	return len(entries)
}

func TestSanitizeFileNameStripsBidiAndFormatControls(t *testing.T) {
	cases := map[string]string{
		"invoice\u202Egnp.exe":              "invoicegnp.exe",
		"a\u2066b\u2069c\u200Ed\u200Fe.txt": "abcde.txt",
		"zero\u200Dwidth\u200B.txt":         "zerowidth.txt",
		"c1\u0085control.txt":               "c1control.txt",
		"bidi\u202Aonly\u202B\u202C\u202D":  "bidionly",
		"\u202E\u2066\u200E":                "file",
		"résumé.pdf":                        "résumé.pdf",
		"  safe\u202Ename\u2066.txt  ":      "safename.txt",
	}
	for in, want := range cases {
		if got := sanitizeFileName(in); got != want {
			t.Errorf("sanitizeFileName(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestFilePostCreatesMessageAndBlob(t *testing.T) {
	s, m := newFileTestService(t, nil)
	data := []byte("\x89PNG\r\n\x1a\nfake-image-bytes")
	msg, err := s.PostFileMessage(m, "look at this", "cid-file-1", "", "photo (1).png", data)
	if err != nil {
		t.Fatalf("PostFileMessage: %v", err)
	}
	if msg.Attachment == nil {
		t.Fatal("attachment is nil")
	}
	att := msg.Attachment
	if !strings.HasPrefix(att.ID, "f_") || att.Name != "photo (1).png" || att.Size != int64(len(data)) || att.MIME != "image/png" {
		t.Fatalf("unexpected attachment: %+v", att)
	}
	if msg.Body != "look at this" {
		t.Fatalf("body = %q", msg.Body)
	}
	blob, err := os.ReadFile(s.blobPath(att.ID))
	if err != nil {
		t.Fatalf("read blob: %v", err)
	}
	if string(blob) != string(data) {
		t.Fatal("blob content mismatch")
	}
	info, err := os.Stat(s.blobPath(att.ID))
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("blob mode = %o, want 600", info.Mode().Perm())
	}
	dirInfo, err := os.Stat(s.blobDir)
	if err != nil {
		t.Fatal(err)
	}
	if dirInfo.Mode().Perm() != 0o700 {
		t.Fatalf("blob dir mode = %o, want 700", dirInfo.Mode().Perm())
	}
}

func TestFileValidationAndFilename(t *testing.T) {
	s, m := newFileTestService(t, nil)
	if _, err := s.PostFileMessage(m, "", "c1", "", "x.txt", nil); errCode(t, err) != model.CodeBadRequest {
		t.Fatalf("0-byte file: err = %v", err)
	}
	tooBig := make([]byte, MaxFileBytes+1)
	if _, err := s.PostFileMessage(m, "big", "c2", "", "big.bin", tooBig); errCode(t, err) != model.CodePayloadTooLarge {
		t.Fatalf("oversize file: err = %v", err)
	}
	if _, err := s.PostMessage(m, "", "c3"); errCode(t, err) != model.CodeBadRequest {
		t.Fatalf("empty text message should fail: %v", err)
	}
	msg, err := s.PostFileMessage(m, "", "c4", "", "../../etc/passwd", []byte("plain text"))
	if err != nil {
		t.Fatalf("traversal filename should be accepted with safe name: %v", err)
	}
	if msg.Attachment.Name != "passwd" {
		t.Fatalf("sanitized name = %q, want passwd", msg.Attachment.Name)
	}
	if strings.Contains(msg.Attachment.ID, "..") || strings.Contains(s.blobPath(msg.Attachment.ID), "..") {
		t.Fatalf("blob path must use generated id only: %q", s.blobPath(msg.Attachment.ID))
	}
	if msg.Attachment.MIME == "" || !strings.HasPrefix(msg.Attachment.MIME, "text/plain") {
		t.Fatalf("mime = %q, want sniffed text/plain", msg.Attachment.MIME)
	}
	// file-only message is allowed (empty caption)
	if msg.Body != "" {
		t.Fatalf("file-only body = %q, want empty", msg.Body)
	}
}

func TestFileIdempotencyNoDuplicateBlob(t *testing.T) {
	s, m := newFileTestService(t, nil)
	data := []byte("hello idempotent file")
	first, err := s.PostFileMessage(m, "first", "same-cid", "", "a.txt", data)
	if err != nil {
		t.Fatalf("first: %v", err)
	}
	second, err := s.PostFileMessage(m, "second", "same-cid", "", "b.txt", data)
	if err != nil {
		t.Fatalf("second: %v", err)
	}
	if first.Seq != second.Seq || first.ID != second.ID || second.Attachment.ID != first.Attachment.ID {
		t.Fatalf("replay should return original message: %+v vs %+v", first, second)
	}
	if n := blobFileCount(t, s); n != 1 {
		t.Fatalf("blob count = %d, want 1", n)
	}
}

func TestFileQuotaAndTrimFreesBlobs(t *testing.T) {
	s, m := newFileTestService(t, func(c *Config) {
		c.MaxRoomFileBytes = 10
	})
	if _, err := s.PostFileMessage(m, "", "q1", "", "a.bin", []byte("123456")); err != nil {
		t.Fatalf("first upload: %v", err)
	}
	if _, err := s.PostFileMessage(m, "", "q2", "", "b.bin", []byte("123456")); errCode(t, err) != model.CodePayloadTooLarge {
		t.Fatalf("quota exceeded err = %v", err)
	}
	if n := blobFileCount(t, s); n != 1 {
		t.Fatalf("rejected upload must not leave blob: count=%d", n)
	}

	s2, m2 := newFileTestService(t, func(c *Config) {
		c.MaxRoomFileBytes = 10
		c.MaxHistory = 1
	})
	first, err := s2.PostFileMessage(m2, "", "t1", "", "a.bin", []byte("123456"))
	if err != nil {
		t.Fatalf("trim first upload: %v", err)
	}
	if _, err := s2.PostMessage(m2, "text", "t2"); err != nil {
		t.Fatalf("trim text: %v", err)
	}
	if _, err := os.Stat(s2.blobPath(first.Attachment.ID)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("dropped message blob should be removed, stat err=%v", err)
	}
	if _, err := s2.PostFileMessage(m2, "", "t3", "", "c.bin", []byte("123456")); err != nil {
		t.Fatalf("quota should be free after trim: %v", err)
	}
}

func TestFilePersistenceAndOrphanCleanup(t *testing.T) {
	cfg := fileTestConfig(t)
	s, err := New(cfg)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	_, m, err := s.JoinHuman(humanLinkToken, "Alice")
	if err != nil {
		t.Fatalf("join: %v", err)
	}
	data := []byte("\x89PNG\r\n\x1a\npersisted")
	msg, err := s.PostFileMessage(m, "caption", "p1", "", "p.png", data)
	if err != nil {
		t.Fatalf("upload: %v", err)
	}
	blobDir := s.blobDir
	s.Close()

	stray := filepath.Join(blobDir, "f_stray")
	if err := os.WriteFile(stray, []byte("stray"), 0o600); err != nil {
		t.Fatal(err)
	}
	symlink := filepath.Join(blobDir, "f_link")
	if err := os.Symlink("/etc/hosts", symlink); err != nil && !errors.Is(err, os.ErrExist) {
		t.Fatal(err)
	}
	stateBytes, err := os.ReadFile(cfg.StatePath)
	if err != nil {
		t.Fatal(err)
	}
	if len(stateBytes) > 4096 || strings.Contains(string(stateBytes), "iVBORw0KGgo") {
		t.Fatalf("state JSON must stay metadata-only, size=%d", len(stateBytes))
	}

	s2, err := New(cfg)
	if err != nil {
		t.Fatalf("restart New: %v", err)
	}
	defer s2.Close()
	history, err := s2.ListMessages(ListFilter{Limit: 20})
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	if len(history) != 1 || history[0].Attachment == nil || history[0].Attachment.ID != msg.Attachment.ID {
		t.Fatalf("restored history attachment mismatch: %+v", history)
	}
	att, f, err := s2.OpenAttachment(m, msg.Attachment.ID)
	if err != nil {
		t.Fatalf("OpenAttachment: %v", err)
	}
	defer f.Close()
	got, err := io.ReadAll(f)
	if err != nil {
		t.Fatal(err)
	}
	if att.Name != "p.png" || string(got) != string(data) {
		t.Fatalf("restored file mismatch: att=%+v data=%q", att, got)
	}
	if _, err := os.Stat(stray); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("stray blob should be cleaned up, err=%v", err)
	}
	if _, err := os.Lstat(symlink); err != nil {
		t.Fatalf("symlink should be ignored, lstat err=%v", err)
	}
}

func TestFileReplySnapshotAndOpenMissing(t *testing.T) {
	s, m := newFileTestService(t, nil)
	fileMsg, err := s.PostFileMessage(m, "", "r1", "", "report.pdf", []byte("%PDF-1.4 fake"))
	if err != nil {
		t.Fatalf("upload: %v", err)
	}
	reply, err := s.PostMessageReply(m, "thanks", "r2", fileMsg.ID)
	if err != nil {
		t.Fatalf("reply: %v", err)
	}
	if reply.ReplyTo == nil || reply.ReplyTo.Attachment == nil || reply.ReplyTo.Attachment.Name != "report.pdf" {
		t.Fatalf("reply snapshot missing attachment: %+v", reply.ReplyTo)
	}
	if _, _, err := s.OpenAttachment(m, "f_missing"); errCode(t, err) != model.CodeNotFound {
		t.Fatalf("missing attachment err = %v", err)
	}
}
