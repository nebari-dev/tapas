package memory_test

import (
	"testing"

	"github.com/nebari-dev/javo/internal/memory"
)

func TestExplicitRememberIsCaseInsensitiveAndNeedsText(t *testing.T) {
	tests := []struct {
		in   string
		want string
		ok   bool
	}{
		{"remember: I prefer tabs", "I prefer tabs", true},
		{"REMEMBER: use uv", "use uv", true},
		{"please remember that I prefer tabs", "I prefer tabs", true},
		{"PLEASE REMEMBER THAT use uv", "use uv", true},
		{"  Please remember that\n  multi\nline", "multi\nline", true},
		{"remember:   ", "", false},
		{"please remember that   ", "", false},
		{"remember to run tests", "", false},
		// "remember that" alone is ordinary English, not a request to store.
		{"remember that I prefer tabs", "", false},
		{"Remember that bug we fixed yesterday? It's back, look at auth.go", "", false},
		{"please remember x", "", false},
	}
	for _, tc := range tests {
		t.Run(tc.in, func(t *testing.T) {
			got, ok := memory.ExplicitRemember(tc.in)
			if got != tc.want || ok != tc.ok {
				t.Fatalf("got (%q, %v), want (%q, %v)", got, ok, tc.want, tc.ok)
			}
		})
	}
}
