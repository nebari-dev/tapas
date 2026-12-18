package model_test

import (
	"errors"
	"strings"
	"testing"

	"github.com/nebari-dev/javo/internal/model"
)

// A script workflow names the command its runs execute; an agent workflow
// the task its agent is given. Both say which inputs, triggers, connector
// calls and model use they need.
func TestParseWorkflowManifestReadsBothKinds(t *testing.T) {
	t.Parallel()
	script, err := model.ParseWorkflowManifest([]byte(`
kind: script
run: [python, scripts/digest.py]
inputs:
  - {name: org, type: string, default: example}
triggers: [schedule, manual]
connectors: [github__list_pull_requests]
`))
	if err != nil {
		t.Fatal(err)
	}
	if script.Kind != "script" || strings.Join(script.Run, " ") != "python scripts/digest.py" ||
		len(script.Inputs) != 1 || script.Inputs[0].Default != "example" ||
		len(script.Triggers) != 2 || script.Connectors[0] != "github__list_pull_requests" || script.Model {
		t.Fatalf("script manifest = %+v", script)
	}
	agent, err := model.ParseWorkflowManifest([]byte(`
kind: agent
prompt: Write this week's PR digest for the org in input org.
triggers: [manual]
model: true
`))
	if err != nil {
		t.Fatal(err)
	}
	if agent.Kind != "agent" || agent.Prompt == "" || !agent.Model {
		t.Fatalf("agent manifest = %+v", agent)
	}
}

// What a run could not follow, or a field the format does not have, is
// refused with the field named.
func TestParseWorkflowManifestRefuses(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ name, yaml, field string }{
		{"no kind", "run: [python, a.py]\ntriggers: [manual]", "kind"},
		{"unknown kind", "kind: dag\ntriggers: [manual]", "kind"},
		{"script without run", "kind: script\ntriggers: [manual]", "run"},
		{"script with prompt", "kind: script\nrun: [a]\nprompt: hi\ntriggers: [manual]", "prompt"},
		{"agent without prompt", "kind: agent\ntriggers: [manual]", "prompt"},
		{"agent with run", "kind: agent\nprompt: hi\nrun: [a]\ntriggers: [manual]", "run"},
		{"no trigger", "kind: script\nrun: [a]", "triggers"},
		{"unknown trigger", "kind: script\nrun: [a]\ntriggers: [push]", "triggers[0]"},
		{"bad input", "kind: script\nrun: [a]\ntriggers: [manual]\ninputs: [{name: 1x, type: string}]", "inputs[0].name"},
		{"bad call name", "kind: script\nrun: [a]\ntriggers: [manual]\nconnectors: [gmail]", "connectors[0]"},
		{"unknown field", "kind: script\nrun: [a]\ntriggers: [manual]\nschedule: daily", ""},
		{"not yaml", "kind: [", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			_, err := model.ParseWorkflowManifest([]byte(tc.yaml))
			if err == nil {
				t.Fatal("parsed, want an error")
			}
			var verr *model.ValidationError
			if tc.field == "" {
				return
			}
			if !errors.As(err, &verr) || !strings.Contains(err.Error(), tc.field) {
				t.Fatalf("err = %v, want a validation error naming %s", err, tc.field)
			}
		})
	}
}
