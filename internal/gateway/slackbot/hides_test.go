package slackbot

import "testing"

// What does not show is refused, whatever its class; ordinary emoji and
// scripts are not.
func TestWhatHides(t *testing.T) {
	t.Parallel()
	for _, s := range []string{
		"a\ufe00", "a\ufe0f", "a\ufe0e", "\u2764\ufe0f\ufe0f", "\u2764\ufe0e\ufe0f", "\u2764\ufe01", "a\U000e0100", "a\U000e01ef", "a\u034f", "a\u180b", "a\u180d",
		"a\u17b4", "a\u17b5", "a\u2065", "a\ufff0", "a\U000e0041", "a\u200b", "a\u200d", "a\u200db", "\U0001f469\u200d", "\U0001f469\u200d\u200d\U0001f4bb", "+\u200d+", "1\ufe0f", "a\u2800", "a\u202e", "a\r",
	} {
		if !hides(s) {
			t.Errorf("%+q passes", s)
		}
	}
	for _, s := range []string{
		"plain\n\ttext", "\u2764\ufe0f", "\u2194\ufe0f", "1\ufe0f\u20e3 #\ufe0f\u20e3", "\u203c\ufe0f", "\U0001f44d\U0001f3fd", "\U0001f1ee\U0001f1f3",
		"\U0001f469\u200d\U0001f4bb", "\U0001f469\U0001f3fd\u200d\U0001f680", "\u2764\ufe0f\u200d\U0001f525", "\U0001f3f3\ufe0f\u200d\U0001f308",
		"\U0001f468\u200d\U0001f469\u200d\U0001f467", "\U0001f937\u200d\u2642\ufe0f", "e\u0301", "\u0928\u092e\u0938\u094d\u0924\u0947", "\u65e5\u672c", "",
	} {
		if hides(s) {
			t.Errorf("%+q is refused", s)
		}
	}
}
