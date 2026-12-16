package cli

import (
	"io"
	"strings"
)

// SkillText returns the embedded skill/instruction text. The lead replaces
// this with assets.Skill after integration.
var SkillText = func() string { return "Run atr serve and fetch /skill.md" }

func runSkill(w io.Writer) error {
	text := SkillText()
	if !strings.HasSuffix(text, "\n") {
		text += "\n"
	}
	_, err := io.WriteString(w, text)
	return err
}
