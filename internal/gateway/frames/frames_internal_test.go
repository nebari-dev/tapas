package frames

import (
	"reflect"
	"testing"
)

// list_frames answers one line per Frame; anything else in the text, such
// as Frames' sentence for none, is not a Frame.
func TestSummariesReadFramesLines(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, text string
		want       []FrameSummary
	}{
		{"none", "No readable Frames in your organization.", []FrameSummary{}},
		{"empty", "", []FrameSummary{}},
		{"a colon in the description", "- style@1.0.0: Voice: plain\n", []FrameSummary{{"style", "1.0.0", "Voice: plain"}}},
		{"no description", "- style@1.0.0:\n", []FrameSummary{{"style", "1.0.0", ""}}},
		{"a pre-release version", "- style@2.0.0-rc.1: Next\n", []FrameSummary{{"style", "2.0.0-rc.1", "Next"}}},
		{"a line that is not a Frame", "- Not a frame\n- style@1.0.0: Voice\n", []FrameSummary{{"style", "1.0.0", "Voice"}}},
		{"Windows line ends", "- a@1: A\r\n- b@2: B\r\n", []FrameSummary{{"a", "1", "A"}, {"b", "2", "B"}}},
	} {
		if got := summaries(tc.text); !reflect.DeepEqual(got, tc.want) {
			t.Errorf("%s: %+v, want %+v", tc.name, got, tc.want)
		}
	}
}
