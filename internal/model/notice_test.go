package model

import (
	"strings"
	"testing"
)

// A notice is one line of visible text, as a question is, with an optional
// link that stays inside the platform: a path, never another site.
func TestANoticeIsOneLineWithALinkInsideThePlatform(t *testing.T) {
	for _, n := range []Notice{
		{Text: "The talk has ended."},
		{Text: "Your follow-ups are done.", Link: "/files/Workflows/meeting-follow-ups"},
		{Text: "See the run.", Link: "/jobs/talk?run=r-1"},
	} {
		if err := n.Validate(); err != nil {
			t.Errorf("%+v: %v", n, err)
		}
	}
	for name, n := range map[string]Notice{
		"no text":          {},
		"two lines":        {Text: "a\nb"},
		"too long":         {Text: strings.Repeat("a", MaxQuestionText+1)},
		"hidden text":      {Text: "a‮b"},
		"another site":     {Text: "x", Link: "https://evil.example/"},
		"no scheme":        {Text: "x", Link: "//evil.example/"},
		"a backslash":      {Text: "x", Link: "/\\evil.example"},
		"script":           {Text: "x", Link: "javascript:alert(1)"},
		"relative":         {Text: "x", Link: "files/x"},
		"a line break":     {Text: "x", Link: "/files/\nx"},
		"a link too long":  {Text: "x", Link: "/" + strings.Repeat("a", MaxNoticeLink)},
		"an encoded slash": {Text: "x", Link: "/%2F%2Fevil.example"},
	} {
		if n.Validate() == nil {
			t.Errorf("%s: %+v passed", name, n)
		}
	}
}
