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
		{"a colon in the description", "- style@1.0.0: Voice: plain\n", []FrameSummary{{"style", "1.0.0", "Voice: plain", nil}}},
		{"no description", "- style@1.0.0:\n", []FrameSummary{{"style", "1.0.0", "", nil}}},
		{"a pre-release version", "- style@2.0.0-rc.1: Next\n", []FrameSummary{{"style", "2.0.0-rc.1", "Next", nil}}},
		{"a line that is not a Frame", "- Not a frame\n- style@1.0.0: Voice\n", []FrameSummary{{"style", "1.0.0", "Voice", nil}}},
		{"Windows line ends", "- a@1: A\r\n- b@2: B\r\n", []FrameSummary{{"a", "1", "A", nil}, {"b", "2", "B", nil}}},
	} {
		if got := summaries(tc.text); !reflect.DeepEqual(got, tc.want) {
			t.Errorf("%s: %+v, want %+v", tc.name, got, tc.want)
		}
	}
}

// get_frame's "> Inherits from:" line names each parent as org/name@version.
func TestParentsReadTheInheritsLine(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, md string
		want     []FrameParent
	}{
		{"none", "# Frame: a\n\n> Version: 1.0.0\n> Resolved at: x\n", []FrameParent{}},
		{"one", "# Frame: a\n> Inherits from: acme/base@1.0.0\n", []FrameParent{{"acme/base", "base", "1.0.0"}}},
		{"two", "> Inherits from: acme/base@1.0.0, other/style@0.2.0-rc.1\n", []FrameParent{{"acme/base", "base", "1.0.0"}, {"other/style", "style", "0.2.0-rc.1"}}},
		{"no org", "> Inherits from: base@1.0.0\n", []FrameParent{{"base", "base", "1.0.0"}}},
		{"not in the header", "## Rules\n\n- > Inherits from: acme/base@1\n", []FrameParent{}},
	} {
		if got := parents(tc.md); !reflect.DeepEqual(got, tc.want) {
			t.Errorf("%s: %+v, want %+v", tc.name, got, tc.want)
		}
	}
}
