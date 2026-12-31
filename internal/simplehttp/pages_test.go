package simplehttp

import (
	"bytes"
	"os"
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
		"successfully written",
		"WARNING: state persistence error",
		"State persistence disabled (--state-dir is empty); history clears on restart.",
		"exclusive lock",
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

func TestPagesSourceHasNoEmDash(t *testing.T) {
	data, err := os.ReadFile("pages.go")
	if err != nil {
		t.Fatalf("read pages.go: %v", err)
	}
	if strings.Contains(string(data), "\u2014") {
		t.Fatalf("pages.go contains an em dash")
	}
}
