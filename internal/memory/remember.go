package memory

import (
	"regexp"
	"strings"
)

// rememberRE matches a message that asks for something to be stored as
// written: one that starts with "remember:" or "please remember that". A bare
// "remember that ..." is not enough, because people open ordinary questions
// with it ("Remember that bug we fixed yesterday? It's back"). The chat UI
// mirrors it (ui/src/features/chat/MemoryNote.tsx).
var rememberRE = regexp.MustCompile(`(?is)^\s*(?:remember:|please\s+remember\s+that)\s+(.+)$`)

// ExplicitRemember returns what follows "remember:" or "please remember that"
// at the start of text. It is false when nothing follows.
func ExplicitRemember(text string) (string, bool) {
	m := rememberRE.FindStringSubmatch(text)
	if m == nil {
		return "", false
	}
	got := strings.TrimSpace(m[1])
	return got, got != ""
}
