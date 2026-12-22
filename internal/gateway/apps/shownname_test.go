package apps

import "testing"

// A chat app Home created as "pi chat" shows as Chat; every other name is
// the app's own, a chat app a person renamed included.
func TestShownName(t *testing.T) {
	for _, c := range []struct{ display, kind, want string }{
		{"pi chat", "chat", "Chat"},
		{"Chat", "chat", "Chat"},
		{"My helper", "chat", "My helper"},
		{"pi chat", "pi", "pi chat"},
		{"Sales dashboard", "streamlit", "Sales dashboard"},
	} {
		if got := shownName(c.display, c.kind); got != c.want {
			t.Errorf("shownName(%q, %q) = %q, want %q", c.display, c.kind, got, c.want)
		}
	}
}
