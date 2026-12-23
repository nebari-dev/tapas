//go:build !local

package wiring

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/nebari-dev/javo/internal/config"
	"github.com/nebari-dev/javo/internal/connectors/policy"
	"github.com/nebari-dev/javo/internal/secrets"
	"github.com/nebari-dev/javo/internal/store/storetest"
)

// With connectors on, calls are decided by the rules in the configured
// directory, loaded by the time the parts are built.
func TestConnectorCallsAreCheckedAgainstTheConfiguredRules(t *testing.T) {
	db := storetest.New(t)
	key, err := secrets.NewKey()
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	rules := "package tapas.rules.all\n\n# METADATA\n# title: Off\n# description: Connectors are off today.\ndeny contains rego.metadata.rule() if true\n"
	if err := os.WriteFile(filepath.Join(dir, "all.rego"), []byte(rules), 0o600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	on := config.ConnectorsCfg{Enabled: true, Policy: config.ConnectorPolicyCfg{RulesDir: dir}}
	p, err := Connectors(ctx, on, db, key, true, "", "Acme")
	if err != nil || p.Policy == nil {
		t.Fatalf("parts %+v, %v", p, err)
	}
	d := policy.Evaluate(ctx, p.Policy, policy.Input{Where: policy.Where{Connector: "slack", Tool: "post"}})
	if d.Effect != policy.Deny || d.Reason != "Connectors are off today." {
		t.Fatalf("decision %+v", d)
	}
}

// With connectors on, a job's calls are decided by the built-in job rule
// templates; with them off there is nothing to decide.
func TestJobCallsAreDecidedByTheBuiltInTemplates(t *testing.T) {
	db := storetest.New(t)
	key, err := secrets.NewKey()
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	off, err := Connectors(ctx, config.ConnectorsCfg{}, db, key, true, "", "Acme")
	if err != nil || off.JobPolicy != nil {
		t.Fatalf("connectors off: job policy %v, %v", off.JobPolicy, err)
	}
	on := config.ConnectorsCfg{Enabled: true, Policy: config.ConnectorPolicyCfg{RulesDir: t.TempDir()}}
	p, err := Connectors(ctx, on, db, key, true, "", "Acme")
	if err != nil || p.JobPolicy == nil {
		t.Fatalf("parts %+v, %v", p, err)
	}
	uses := []policy.JobRuleUse{{Template: policy.TemplateMaxCallsPerRun, Params: json.RawMessage(`{"tool":"github__list_commits","n":2}`)}}
	for _, tc := range []struct {
		name  string
		calls int
		want  policy.Effect
	}{
		{"under the cap", 1, policy.Allow},
		{"at the cap", 2, policy.Deny},
	} {
		t.Run(tc.name, func(t *testing.T) {
			in := policy.Input{
				Checkpoint: policy.CheckpointToolCall, Phase: policy.PhaseRead,
				Where: policy.Where{Connector: "github", Tool: "list_commits", Mode: "read"},
				What:  policy.What{Arguments: json.RawMessage(`{}`)},
				Grant: &policy.Grant{Plan: "p-1", By: "alice"},
				Job:   &policy.Job{Name: "digest", ID: "j-1"},
				Run:   &policy.Run{ID: "r-1", Trigger: "schedule", Calls: tc.calls},
			}
			if d := policy.EvaluateJob(ctx, p.JobPolicy, uses, in); d.Effect != tc.want {
				t.Errorf("decision %+v, want %s", d, tc.want)
			}
		})
	}
}
