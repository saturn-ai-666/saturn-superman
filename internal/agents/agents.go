// Package agents finds the AI agents on this computer and adds Superman to
// them as an MCP server, when the person asks for it in Settings › Agents:
// with an agent's own command where it has one (claude mcp add), or by
// changing its settings file, which Superman backs up first and changes only
// in Superman's entry, refusing a file it cannot read. It installs Superman's
// skill (docs/SKILL.md) where an agent reads one and keeps the copies it
// installed current (RefreshSkills), says whether each agent
// has Superman, and takes Superman out again.
package agents

// Server is the MCP server Superman adds to agents: the command that starts
// it over stdio, by this Superman's full path, and its arguments (mcp).
type Server struct {
	Command string
	Args    []string
}

// Name is the name of Superman's entry in agents' settings.
const Name = "superman"
