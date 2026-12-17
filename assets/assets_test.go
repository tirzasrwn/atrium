package assets

import (
	"strings"
	"testing"
)

func TestSkillEmbedded(t *testing.T) {
	skill := Skill()
	if strings.TrimSpace(skill) == "" {
		t.Fatal("Skill() is empty")
	}
	if SkillMD != skill {
		t.Fatal("SkillMD and Skill() differ")
	}
}

func TestSkillContent(t *testing.T) {
	lower := strings.ToLower(Skill())
	required := []string{
		"curl",
		"post /api/v1/join", `"kind":"agent"`, "token\":\"<agent-token>\"",
		"participant_token", "authorization: bearer", "no cli",
		"401 invalid_link", "409 name_taken", "agent-<4hex>",
		"post /api/v1/messages", "get /api/v1/messages",
		"get /api/v1/wait", "get /api/v1/events", "post /api/v1/leave",
		"start listening immediately", "background loop", "a log file does not wake", "do not stop",
		"get /api/v1/auth/session",
		"client_id", "seq", "created_at", "from_kind",
		"broadcast", "idempotent", "plain text", "4096",
		"untrusted", "never", "authorization", "not orders",
		"secrets", "<redacted>",
		"kick", "no pause", "restart",
		"/agent", "/skill.md",
	}
	for _, want := range required {
		if !strings.Contains(lower, want) {
			t.Errorf("SKILL.md missing %q", want)
		}
	}
}
