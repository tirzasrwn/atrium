// Package assets embeds Atrium's static skill document.
package assets

import _ "embed"

//go:embed SKILL.md
var SkillMD string

// Skill returns the embedded SKILL.md content.
func Skill() string {
	return SkillMD
}
