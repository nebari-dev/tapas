package policy

import (
	"context"
	"errors"
)

// RuleSet is the rules a checker has loaded, as a platform admin reads
// them in Settings > Connectors. Nothing in it changes a decision.
type RuleSet struct {
	// Revision names the loaded files; "" when none have loaded, and then
	// every call is denied.
	Revision string
	Files    []RuleFile
	Rules    []Rule
	// Failed is a newer version of the files that did not load, so the
	// rules above still decide; nil when the files on disk are the ones
	// loaded.
	Failed *LoadFailure
}

// RuleFile is one loaded file of rules.
type RuleFile struct {
	Name   string
	Source string
}

// LoadFailure is a version of the rules that did not load, and why.
type LoadFailure struct {
	Revision string
	Error    string
}

// Rule is one deny or require_approval rule.
type Rule struct {
	// ID is where the rule is, file:line, unique within a rule set.
	ID      string
	Package string
	Effect  Effect
	// Title and Description are the rule's METADATA.
	Title       string
	Description string
	File        string
	Line        int
	// Connectors and Tools are the connectors and tools the rule is about,
	// empty for any. Both are read off the rule's checks, so a rule whose
	// checks say it another way shows as any.
	Connectors []string
	Tools      []string
	// Conditions are the rule's checks in order: the rule applies when
	// every one holds. Taken from METADATA custom.when when the rule has
	// it, else from the rule's body.
	Conditions []Condition
	// Source is the rule's Rego, METADATA included.
	Source string
}

// Condition is one check of a rule. Text is it in words, "" when it could
// not be put in words; Rego is the line of the rule it came from, "" for
// a condition written in custom.when. Kind is what the check is about,
// Negated whether it holds when that is not so, and Values what it
// compares with, so a page can lay the check out; all three are left
// empty when Text is.
type Condition struct {
	Text    string
	Rego    string
	Kind    ConditionKind
	Negated bool
	Values  []string
}

// ConditionKind is what a check is about.
type ConditionKind string

const (
	KindConnector ConditionKind = "connector"
	KindTool      ConditionKind = "tool"
	KindMode      ConditionKind = "mode"
	KindPerson    ConditionKind = "person"
	KindGroup     ConditionKind = "group"
	KindAgent     ConditionKind = "agent"
	KindApproval  ConditionKind = "approval"
	KindPhase     ConditionKind = "phase"
)

// Describer is a checker that can say what rules it has loaded.
type Describer interface {
	Checker
	Rules() RuleSet
}

// CheckState is how one check of a rule went for one call.
type CheckState string

const (
	CheckHeld    CheckState = "held"    // it holds
	CheckFailed  CheckState = "failed"  // it does not: the rule does not apply
	CheckSkipped CheckState = "skipped" // an earlier check failed, so it was not reached
	CheckUnknown CheckState = "unknown" // it could not be checked on its own
)

// Trace is how a rule's checks went for one call. Checks are in the order
// of the rule's Conditions; nil when those came from custom.when, which
// says nothing a call can be checked against. Held is whether every check
// held, so the rule fired.
type Trace struct {
	Held   bool
	Checks []CheckState
}

// Tracer can say how each check of one of its rules goes for a call.
type Tracer interface {
	Trace(ctx context.Context, in Input, ruleID string) (Trace, error)
}

// ErrNoRule is a trace of a rule the loaded rules do not have.
var ErrNoRule = errors.New("no such rule in the loaded rules")
