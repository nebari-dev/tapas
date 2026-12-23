package reasons

import (
	"regexp"
	"testing"
)

// productName finds the code base's name used as a word: Tapas in any case,
// or Javo capitalised. Identifiers stay (a /javo- command, $JAVO_URL, the
// javo CLI and object names such as javo-db-backup), as people type them.
var productName = regexp.MustCompile(`(?i:(?:^|[^\w/.$-])tapas(?:[^\w/.-]|\.(?:\W|$)|$))|(?:^|[^\w/.$-])Javo(?:[^\w/.-]|\.(?:\W|$)|$)`)

// The web UI shows this copy under the install's own name (branding.name),
// so it never names the code base.
func TestCopyDoesNotNameTheCodeBase(t *testing.T) {
	check := func(code, s string) {
		if m := productName.FindString(s); m != "" {
			t.Errorf("%s names the code base (%q): %q", code, m, s)
		}
	}
	for _, r := range All() {
		for _, s := range []string{r.Title, r.What, r.Todo, r.Blame, r.Who} {
			check(string(r.Code), s)
		}
	}
	for code, text := range AllMessages() {
		check(string(code), text)
	}
	for _, n := range AllNotices() {
		for _, s := range []string{n.Title, n.Text, n.Action, n.Detail} {
			check(string(n.Code), s)
		}
	}
}
