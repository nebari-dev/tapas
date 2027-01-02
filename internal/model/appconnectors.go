package model

import (
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"slices"
	"time"
)

// AppConnectors is an app's approved list of connector calls (#551): the
// calls the app may make as the person using it, each with that person's own
// connection, and the job rule template uses that limit them. Its owner
// approves it as a plan (the app-connectors action); the store sets
// RunsDigest from the app as it writes it. Unlike a job's grant, a write
// tool may have no rule: each of its calls then asks the person using the
// app to approve it, as a coding agent's write does.
type AppConnectors struct {
	Calls     []JobConnectorCall `json:"calls"`
	Rules     []JobRuleUse       `json:"rules,omitempty"`
	Described []JobRule          `json:"described,omitempty"` // each use's title and description, as Tapas worded them at approval
	Plan      string             `json:"plan"`                // stored id of the approved plan
	// ApprovedBy is the owner who approved it, by identity name: a new
	// owner voids it.
	ApprovedBy string    `json:"approvedBy"`
	ApprovedAt time.Time `json:"approvedAt"`
	// ProposedBy and ProposedByName are the coding agent app that proposed
	// the plan, as for a job's grant; both "" when a person proposed it.
	ProposedBy     string `json:"proposedBy,omitempty"`
	ProposedByName string `json:"proposedByName,omitempty"`
	OwnerEmail     string `json:"ownerEmail,omitempty"` // the owner's verified email at approval
	RunsDigest     string `json:"runsDigest"`           // App.RunsDigest() when approved
	// Until is when the approval ends, nil for none.
	Until *time.Time `json:"until,omitempty"`
}

// Validate checks the grant's shape as the store writes it: one to
// MaxJobCalls calls, each tool once with mode "read" or "write", at most
// MaxJobRuleUses rule uses, each naming a listed tool, one set of words per
// use, an end after the approval, and the approval's fields set together.
func (c *AppConnectors) Validate() error {
	var v validator
	if len(c.Calls) == 0 {
		v.add("connectors.calls", "at least one call is required")
	}
	v.maxItems("connectors.calls", len(c.Calls), MaxJobCalls)
	v.maxItems("connectors.rules", len(c.Rules), MaxJobRuleUses)
	seen := map[string]bool{}
	for i, call := range c.Calls {
		v.oneOf(indexed("connectors.calls", i)+".mode", call.Mode, false, "read", "write")
		if seen[call.Tool] {
			v.add(indexed("connectors.calls", i)+".tool", fmt.Sprintf("tool %q is listed more than once", call.Tool))
		}
		seen[call.Tool] = true
	}
	for i, r := range c.Rules {
		f := indexed("connectors.rules", i) + ".params"
		var p struct {
			Tool *string `json:"tool"`
		}
		if err := json.Unmarshal(r.Params, &p); err != nil || p.Tool == nil {
			v.add(f, "params must be an object with a string tool")
			continue
		}
		if !seen[*p.Tool] {
			v.add(f, fmt.Sprintf("tool %q names no call of the grant", *p.Tool))
		}
	}
	if len(c.Described) != len(c.Rules) {
		v.add("connectors.described", "described must have one entry per rule use")
	}
	if c.Until != nil && !c.Until.After(c.ApprovedAt) {
		v.add("connectors.until", "until must be after approvedAt")
	}
	set := []bool{c.Plan != "", c.ApprovedBy != "", !c.ApprovedAt.IsZero(), c.RunsDigest != ""}
	if slices.Contains(set, true) && slices.Contains(set, false) {
		v.add("connectors.plan", "plan, approvedBy, approvedAt and runsDigest are set together")
	}
	return v.err()
}

// appRunsDigest is what an app runs, as its connector grant covers it.
type appRunsDigest struct {
	Template    string       `json:"template"`
	File        string       `json:"file"`
	Command     string       `json:"command"`
	Image       string       `json:"image"`
	Source      *Source      `json:"source"`
	Environment *Environment `json:"environment"`
	Env         []EnvVar     `json:"env"`
	// FixedFiles is left out where there is none, so that the digest of
	// every other app stays as it was approved.
	FixedFiles string `json:"fixedFiles,omitempty"`
}

// RunsDigest is the hex SHA-256 of what the app runs: its template, file,
// command, image, source (address, branch, folder and build), environment,
// variables (sorted by name) and, for an app made in a Slack channel, the
// fixed copy of its files that others open (App.FixedFiles). A change of any
// voids its connector grant, as a job's RunsDigest does. As for a job, the
// files in the owner's home are not covered: the owner may change them
// without a new approval.
func (a *App) RunsDigest() string {
	d := appRunsDigest{
		Template: a.Template, File: a.File, Command: a.Command, Image: a.Image,
		Environment: a.Environment, Env: noneIfEmpty(slices.Clone(a.Env)),
		FixedFiles: a.FixedFiles,
	}
	if s := a.Source; s != nil {
		// Only where the code comes from and how it is built: previews and
		// whether it is managed are not what runs.
		d.Source = &Source{URL: s.URL, Ref: s.Ref, Path: s.Path, Build: s.Build}
	}
	slices.SortStableFunc(d.Env, func(a, b EnvVar) int { return cmp.Compare(a.Name, b.Name) })
	b, err := json.Marshal(d)
	if err != nil {
		// Strings, slices of plain structs and pointers to them always marshal.
		panic(fmt.Errorf("marshal app runs digest: %w", err))
	}
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}
