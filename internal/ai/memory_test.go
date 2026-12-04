package ai

import (
	"context"
	"strings"
	"testing"

	"github.com/nebari-dev/javo/internal/ai/aitest"
)

// The message and what is remembered travel as data, to the model named, and
// the proposal comes back as one tidy sentence.
func TestSuggestMemoryProposesOneSentence(t *testing.T) {
	p := aitest.New(aitest.Reply{JSON: `{"memory":"  Runs finance\nfor the APAC team.  "}`})
	got := service(p).SuggestMemory(context.Background(), "alice-a", "agent/model", "I run finance for the APAC team", []string{"Likes tea."})
	if got != "Runs finance for the APAC team." {
		t.Fatalf("memory %q", got)
	}
	req := p.Requests[0]
	if req.Model != "agent/model" {
		t.Errorf("model %q, want the agent model", req.Model)
	}
	for _, want := range []string{"I run finance for the APAC team", "Likes tea."} {
		if !strings.Contains(req.Untrusted, want) {
			t.Errorf("the model was not given %q:\n%s", want, req.Untrusted)
		}
	}
	if strings.Contains(req.System, "APAC") || strings.Contains(req.System, "Likes tea") {
		t.Error("the message and memories must travel as data, not instructions")
	}
}

func TestSuggestMemoryGivesNothingWhenThereIsNothingNew(t *testing.T) {
	cases := []struct {
		name, answer string
	}{
		{"the model finds nothing", `{"memory":""}`},
		{"the model repeats a memory in other spacing and case", `{"memory":"likes  TEA"}`},
		{"the proposal is too long", `{"memory":"` + strings.Repeat("a", MemoryMaxRunes+1) + `"}`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p := aitest.New(aitest.Reply{JSON: tc.answer})
			if got := service(p).SuggestMemory(context.Background(), "alice-a", "agent/model", "I like tea", []string{"Likes tea."}); got != "" {
				t.Fatalf("memory %q, want none", got)
			}
		})
	}
	t.Run("no agent model", func(t *testing.T) {
		p := aitest.New()
		if got := service(p).SuggestMemory(context.Background(), "alice-a", "", "I like tea", nil); got != "" || p.Calls() != 0 {
			t.Fatalf("memory %q after %d calls", got, p.Calls())
		}
	})
	t.Run("the model fails", func(t *testing.T) {
		p := aitest.New()
		if got := service(p).SuggestMemory(context.Background(), "alice-a", "agent/model", "I like tea", nil); got != "" {
			t.Fatalf("memory %q", got)
		}
	})
}
