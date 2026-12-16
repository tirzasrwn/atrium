package server

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"atrium/internal/export"
)

func TestEnsureAdminTokenPersistsWith0600(t *testing.T) {
	dir := t.TempDir()
	tok1, err := ensureAdminToken(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(tok1) < 32 {
		t.Fatalf("token too short: %q", tok1)
	}
	path := filepath.Join(dir, "admin-token")
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("mode = %o, want 0600", info.Mode().Perm())
	}
	tok2, err := ensureAdminToken(dir)
	if err != nil {
		t.Fatal(err)
	}
	if tok1 != tok2 {
		t.Fatalf("token changed across calls: %q vs %q", tok1, tok2)
	}
}

func TestWriteExportCreatesExpectedFile(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "exports")
	path, err := writeExport(dir, "room1", "# hi\n")
	if err != nil {
		t.Fatal(err)
	}
	base := filepath.Base(path)
	if !strings.HasPrefix(base, "atrium-export-room1-") || !strings.HasSuffix(base, ".md") {
		t.Fatalf("unexpected filename %q (want pattern %s)", base, export.Filename("room1", time.Now()))
	}
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(b) != "# hi\n" {
		t.Fatalf("body = %q", string(b))
	}
}

func TestDisplayHostPort(t *testing.T) {
	cases := map[string]string{
		"127.0.0.1:8787": "127.0.0.1:8787",
		"0.0.0.0:9000":   "127.0.0.1:9000",
		"[::]:9001":      "127.0.0.1:9001",
	}
	for in, want := range cases {
		if got := displayHostPort(in); got != want {
			t.Errorf("displayHostPort(%q) = %q, want %q", in, got, want)
		}
	}
}
