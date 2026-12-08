// Package runspec is the JSON a run carries in env JAVO_RUN. The controller and
// gateway write it, the runner executes it and status reads its parameters
// back, so all three share this one definition.
package runspec

import "time"

// Param is one typed input; Value is text that must parse as Type.
type Param struct{ Name, Type, Value string }

// Spec is the JSON in env JAVO_RUN, rendered by the controller or gateway.
type Spec struct {
	Definition  string
	Engine      string
	Source      string // relative to home
	Kernel      string
	Command     []string
	Params      []Param
	CellTimeout time.Duration
	KeepRuns    int
	// Agent is the headless agent run of engine agent, nil for the others.
	Agent *Agent `json:",omitempty"`
}

// Agent is what the agent engine's run is asked, where, and with which
// skills (model.JobAgent without its token cap, which the gateway keeps).
type Agent struct {
	Prompt string
	Folder string   // relative to home; empty is home
	Skills []string // relative to home
}
