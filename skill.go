package superman

import _ "embed"

// Skill is docs/SKILL.md, the guide agents read before they use a phone
// through Superman. Settings › Agents installs it where an agent reads skills
// (~/.claude/skills/superman/SKILL.md for Claude Code), and each start of
// Superman brings those copies up to this text.
//
//go:embed docs/SKILL.md
var Skill string
