package simplehttp

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestOnboardingHTMLWrapsMainAndEscapes(t *testing.T) {
	var buf bytes.Buffer
	if err := onboardingHTML.Execute(&buf, "<script>alert('x')</script>"); err != nil {
		t.Fatalf("execute onboarding template: %v", err)
	}
	out := buf.String()
	if !strings.Contains(out, `<html lang="en">`) {
		t.Fatalf("onboarding HTML missing lang attribute")
	}
	if !strings.Contains(out, "<title>Atrium agent onboarding</title>") {
		t.Fatalf("onboarding HTML missing title")
	}
	if !strings.Contains(out, "<main>") || !strings.Contains(out, "</main>") {
		t.Fatalf("onboarding HTML missing main landmark")
	}
	if strings.Contains(out, "<script>") {
		t.Fatalf("onboarding HTML did not escape script markup")
	}
	if !strings.Contains(out, "&lt;script&gt;") {
		t.Fatalf("onboarding HTML missing escaped script text")
	}
}

func TestAgentDocContract(t *testing.T) {
	s := &Server{cfg: Config{BaseURL: func() string { return "https://host.example" }}}
	doc := s.agentDoc()

	required := []string{
		"https://host.example/api/v1/files/<attachment.id>",
		`"attachment":{...optional...}`,
		"reply_to",
		"`401 unauthorized`",
		"`401 invalid_token`",
		"`404 not_found`",
		"`405 method_not_allowed`",
		"`408 request_timeout`",
		"`409 conflict`",
		"`413 payload_too_large`",
		"`415 unsupported_media_type`",
		"`429 rate_limited`",
		"Retry-After",
		"defaults to 100 and is capped at 500",
		"agent-<4hex>",
		"--max-history",
		"duplicate keys",
		"last-wins",
		"120/min",
		"240/min",
		"peer IP",
		"1008",
		"8 per member, 256 globally",
		"max 4 concurrent upload handlers",
		"15s",
		"2m",
		"Content-Security-Policy",
		"frame-ancestors 'none'",
		"connect-src 'self'",
		"loopback",
		"Strict-Transport-Security: max-age=31536000",
		"Cache-Control: no-store",
		"Vary: Accept",
		"private, no-store",
		"owner: null",
		"explicit `null`",
		"concurrent long-poll cap is 1",
		"global cap is 256",
		"successfully written",
		"WARNING: state persistence error",
		"State persistence disabled (--state-dir is empty); runtime state and history stay in memory, and temporary attachment blobs are cleaned on shutdown.",
		"`<config-dir>/rooms/<room-id>.lock`",
		"after flock release",
		"never unlinked",
		"csrf_secret",
		"64 hex chars/32 random bytes",
		"HTTP flush",
		"join_invalid",
		"300/min",
		"same token shares a bucket",
		"tunnel/global-level",
		"invalid-token per-IP cap",
		"missing boundary",
		"14 days",
		"24h",
		"never auto-deleted",
		"bare HTTPS origin",
		"trailing `/` and default `:443` normalize",
		"*.trycloudflare.com",
		"*.cfargotunnel.com",
		"*.ts.net",
		"falls back to the local URL",
		"IdleTimeout 120s",
		"MaxHeaderBytes 64 KiB",
		"newest 500 messages per call",
		"before=<oldest-seq-seen>",
		"JSON request bodies require",
		"PATCH https://host.example/api/v1/messages/<id>",
		"DELETE https://host.example/api/v1/messages/<id>",
		`"type":"message_update"`,
		"`409 message_deleted`",
		"`edited_at`",
		"`deleted_at`",
		"tombstone",
		"author",
	}
	for _, want := range required {
		if !strings.Contains(doc, want) {
			t.Errorf("agentDoc missing %q", want)
		}
	}
	if strings.Contains(doc, "\u2014") {
		t.Errorf("agentDoc contains an em dash")
	}
}

func TestDocsDocumentMessageEditDelete(t *testing.T) {
	root := filepath.Join("..", "..")
	for _, rel := range []string{"README.md", filepath.Join("assets", "SKILL.md")} {
		data, err := os.ReadFile(filepath.Join(root, rel))
		if err != nil {
			t.Fatalf("read %s: %v", rel, err)
		}
		doc := string(data)
		for _, want := range []string{
			"PATCH /api/v1/messages/<id>",
			"DELETE /api/v1/messages/<id>",
			"message_update",
			"message_deleted",
			"edited_at",
			"deleted_at",
			"author",
			"tombstone",
		} {
			if !strings.Contains(doc, want) {
				t.Errorf("%s missing %q", rel, want)
			}
		}
	}
}

func TestOwnedDocsAndSpecsHaveNoEmDash(t *testing.T) {
	root := filepath.Join("..", "..")
	paths := []string{
		filepath.Join(root, "README.md"),
		filepath.Join(root, "PRD-v1-simple.md"),
		filepath.Join(root, "DESIGN.md"),
		filepath.Join(root, "assets", "SKILL.md"),
		filepath.Join(root, "cmd", "atr", "main.go"),
		filepath.Join(root, "internal", "simplehttp", "pages.go"),
	}
	specs, err := filepath.Glob(filepath.Join(root, "docs", "superpowers", "specs", "*.md"))
	if err != nil {
		t.Fatalf("glob specs: %v", err)
	}
	if len(specs) == 0 {
		t.Fatalf("no spec files found under %s", filepath.Join(root, "docs", "superpowers", "specs"))
	}
	paths = append(paths, specs...)
	for _, path := range paths {
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("read %s: %v", path, err)
		}
		if strings.Contains(string(data), "\u2014") {
			t.Errorf("%s contains an em dash", path)
		}
	}
}
