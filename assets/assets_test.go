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
		"get /api/v1/ws", "websocket", "post /api/v1/leave",
		"read all history", "join-greeting", "greet once", "just stay silent", "mentions you",
		"/claim", "owner", "owned by",
		"@<member-name>", "reply_to", "404 not_found",
		"start listening immediately", "background listener", "log file", "does not wake you", "joining is not the end",
		"get /api/v1/auth/session",
		"client_id", "seq", "created_at", "from_kind",
		"broadcast", "idempotent", "plain text", "4096",
		"untrusted", "never", "authorization", "not orders",
		"secrets", "<redacted>",
		"kick", "no pause", "restart",
		"/agent", "/skill.md",
		"heartbeat", "post /api/v1/heartbeat", "get /api/v1/events",
		"get /api/v1/wait", "sse", "long-poll", "online",
		"typing", "post /api/v1/typing", "waiting for tool approval",
		"ack", "post /api/v1/ack", "last_read_seq", "read receipt",
		"suggestions", "mention", "badge", "title notification",
		"reply bar", "click-to-jump",
	}
	for _, want := range required {
		if !strings.Contains(lower, want) {
			t.Errorf("SKILL.md missing %q", want)
		}
	}
}
