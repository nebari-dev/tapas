// Package guidetest reads the commands a section of the API guide
// (internal/controller/workspace/agents_guide.md) tells a coding agent to
// run, so tests run them exactly as written.
package guidetest

import "strings"

// Section is the text under the guide's "## heading", up to the next
// second-level heading.
func Section(guide, heading string) (string, bool) {
	_, rest, ok := strings.Cut(guide, "\n## "+heading+"\n")
	if !ok {
		return "", false
	}
	section, _, _ := strings.Cut(rest, "\n## ")
	return section, true
}

// Commands are the lines of the sh code blocks in text, each without its
// trailing comment.
func Commands(text string) []string {
	var out []string
	in := false
	for _, line := range strings.Split(text, "\n") {
		trimmed := strings.TrimSpace(line)
		switch {
		case strings.HasPrefix(trimmed, "```sh"):
			in = true
		case strings.HasPrefix(trimmed, "```"):
			in = false
		case in && trimmed != "":
			cmd, _, _ := strings.Cut(trimmed, " #")
			out = append(out, strings.TrimSpace(cmd))
		}
	}
	return out
}

// Find is the command of commands that starts with prefix, or that is
// prefix without its "$" when prefix ends in "$".
func Find(commands []string, prefix string) (string, bool) {
	exact, whole := strings.CutSuffix(prefix, "$")
	for _, c := range commands {
		if c == exact || !whole && strings.HasPrefix(c, prefix) {
			return c, true
		}
	}
	return "", false
}
