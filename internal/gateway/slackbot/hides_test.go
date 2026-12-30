package slackbot

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
)

// What does not show is refused, whatever its class, and blank space that
// could say something is in a post; ordinary emoji, scripts, code and tables
// are not. The agent's tool is held to the same list (chat-tell.test.mjs). A
// change to approve may hold any blank space (hides alone).
func TestWhatDoesNotShow(t *testing.T) {
	t.Parallel()
	b, err := os.ReadFile("testdata/unseen.json")
	if err != nil {
		t.Fatal(err)
	}
	var texts struct{ Hidden, Padded, Fine []string }
	if err := json.Unmarshal(b, &texts); err != nil {
		t.Fatal(err)
	}
	if len(texts.Hidden) == 0 || len(texts.Padded) == 0 || len(texts.Fine) == 0 {
		t.Fatal("no texts")
	}
	for _, s := range texts.Hidden {
		if !hides(s) {
			t.Errorf("%+q passes", s)
		}
	}
	for _, s := range texts.Padded {
		if hides(s) || !padded(s) {
			t.Errorf("%+q: hides %v, padded %v", s, hides(s), padded(s))
		}
	}
	for _, s := range texts.Fine {
		if hides(s) || padded(s) {
			t.Errorf("%+q: hides %v, padded %v", s, hides(s), padded(s))
		}
	}
	for _, s := range []string{strings.Repeat("a \t", 900), strings.Repeat(" ", 2900)} {
		if !padded("a" + s) {
			t.Errorf("%d blanks pass", len(s))
		}
	}
}
