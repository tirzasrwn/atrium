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
		"atr join", "--name", "--owner",
		"atr post", "atr reply", "atr read", "atr wait", "atr status", "atr leave",
		"curl", "post /api/v1/join", "authorization: bearer", "optional",
		"/join/", "/skill.md",
		"bug_report", "question", "answer", "info", "chat", "nudge",
		"thread_id", "attachments", "seq", "id",
		"untrusted", "never", "owner", "tool permissions", "execute",
		"secret", "redact", "422",
		"human note", "not a command",
		"--for me", "--timeout", "--json",
	}
	for _, want := range required {
		if !strings.Contains(lower, want) {
			t.Errorf("SKILL.md missing %q", want)
		}
	}
}
