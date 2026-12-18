package model

import (
	"fmt"
	"regexp"

	"sigs.k8s.io/yaml"
)

// Workflow kinds: what runs a workflow folder.
const (
	// WorkflowScript runs fixed code: Run, in the folder, in the folder's
	// pixi environment.
	WorkflowScript = "script"
	// WorkflowAgent gives the template's coding agent Prompt, with the
	// folder's SKILL.md as its instructions; what it does may differ from
	// run to run.
	WorkflowAgent = "agent"
)

// Workflow triggers a manifest may list.
const (
	WorkflowTriggerSchedule = "schedule"
	WorkflowTriggerManual   = "manual"
)

// WorkflowManifestFile is the manifest's name at the root of a workflow
// folder.
const WorkflowManifestFile = "workflow.yaml"

// WorkflowManifest is a workflow folder's workflow.yaml: how the folder runs
// and what it needs. It holds no values that belong to whoever runs it: the
// inputs' values, the schedule, secrets and the connector approval are the
// installer's.
type WorkflowManifest struct {
	Kind string `json:"kind"`
	// Run is the argv of a script workflow, run in the folder without a
	// shell.
	Run []string `json:"run,omitempty"`
	// Prompt is an agent workflow's task.
	Prompt string `json:"prompt,omitempty"`
	// Inputs are the parameters a run gets, typed as a job's.
	Inputs []JobParameter `json:"inputs,omitempty"`
	// Triggers are the kinds of trigger that make sense for it; the
	// installer picks the one it gets.
	Triggers []string `json:"triggers"`
	// Connectors are the calls (<slug>__<tool>) it asks for. A request
	// only: the installer's approval grants them.
	Connectors []string `json:"connectors,omitempty"`
	// Model says whether its runs call the model. An agent workflow always
	// does.
	Model bool `json:"model,omitempty"`
}

var connectorCall = regexp.MustCompile(`^[a-z][a-z0-9]{1,30}__[A-Za-z0-9_.-]{1,128}$`)

// ParseWorkflowManifest reads a workflow.yaml. A field the format does not
// have is an error; a manifest that breaks a rule is a *ValidationError.
func ParseWorkflowManifest(b []byte) (WorkflowManifest, error) {
	var m WorkflowManifest
	if err := yaml.UnmarshalStrict(b, &m); err != nil {
		return WorkflowManifest{}, fmt.Errorf("%s: %w", WorkflowManifestFile, err)
	}
	return m, m.Validate()
}

// Validate checks the rules every manifest satisfies.
func (m *WorkflowManifest) Validate() error {
	var v validator
	v.oneOf("kind", m.Kind, false, WorkflowScript, WorkflowAgent)
	switch m.Kind {
	case WorkflowScript:
		if len(m.Run) == 0 || m.Run[0] == "" {
			v.add("run", "a script workflow names the command it runs")
		}
		if m.Prompt != "" {
			v.add("prompt", "prompt is only for an agent workflow")
		}
	case WorkflowAgent:
		if m.Prompt == "" {
			v.add("prompt", "an agent workflow gives its agent a prompt")
		}
		if len(m.Run) > 0 {
			v.add("run", "run is only for a script workflow")
		}
	}
	v.maxItems("run", len(m.Run), 64)
	v.maxLen("prompt", m.Prompt, 8000)
	validateParameters(&v, "inputs", m.Inputs)
	if len(m.Triggers) == 0 {
		v.add("triggers", "at least one trigger is required")
	}
	for i, t := range m.Triggers {
		v.oneOf(indexed("triggers", i), t, false, WorkflowTriggerSchedule, WorkflowTriggerManual)
	}
	v.maxItems("connectors", len(m.Connectors), MaxJobCalls)
	for i, c := range m.Connectors {
		if !connectorCall.MatchString(c) {
			v.add(indexed("connectors", i), "a call is named <connector>__<tool>")
		}
	}
	return v.err()
}
