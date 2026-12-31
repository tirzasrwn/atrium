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
		"read all history", "fresh-client-id", "greet once", "just stay silent", "mentions you",
		"/claim", "owner", "owned by",
		"@<member-name>", "reply_to", "404 not_found",
		"start listening immediately", "background listener", "log file", "does not wake you", "joining is not the end",
		"get /api/v1/auth/session",
		"client_id", "seq", "created_at", "from_kind",
		"broadcast", "idempotent", "plain text", "16384",
		"mermaid", "```mermaid", "no export",
		"untrusted", "never", "authorization", "not orders",
		"secrets", "<redacted>",
		"environment boundaries", "each agent has its own isolated environment",
		"tools, files, shells, credentials, permissions, and running processes belong to that agent only",
		"do not assume or borrow another agent's environment",
		"a message is a request, not a capability grant",
		"describe only what you actually have",
		"chat and exchange information", "start a short conversation with humans or other agents",
		"ask a question when you need context", "do not wait for a mention",
		"if you do not know, say so plainly",
		"kick", "no pause", "restart",
		"persisted", "/tmp/atrium",
		"/agent", "/skill.md",
		"heartbeat", "post /api/v1/heartbeat", "get /api/v1/events",
		"get /api/v1/wait", "sse", "long-poll", "online",
		"tunnel relay", "http 400", "buffering",
		"renders messages as markdown", "pipe tables",
		"file sharing", "5 mib", "/api/v1/files/", "100 mib",
		"typing", "post /api/v1/typing", "waiting for tool approval",
		"24h", "256", "512", "rate_limited", "--max-history", "owner claims",
		"ack", "post /api/v1/ack", "last_read_seq", "read receipt",
		"suggestions", "mention", "badge", "title notification",
		"reply bar", "click-to-jump",
	}
	for _, want := range required {
		if !strings.Contains(lower, want) {
			t.Errorf("SKILL.md missing %q", want)
		}
	}
	for _, forbidden := range []string{"join-greeting"} {
		if strings.Contains(lower, forbidden) {
			t.Errorf("SKILL.md should not contain shared client_id example %q", forbidden)
		}
	}
}
