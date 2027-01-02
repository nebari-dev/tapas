package opa

import (
	"encoding/json"
	"reflect"
	"slices"
	"testing"

	"github.com/nebari-dev/javo/internal/connectors/policy"
)

// full is a policy.Input with every field set, nested ones too.
var full = policy.Input{
	Checkpoint: policy.CheckpointToolCall, Phase: policy.PhaseApply,
	Who:        policy.Who{Person: "alice", Email: "alice@example.com", Groups: []string{"recruiting"}},
	Agent:      policy.Agent{Name: "helper", App: "helper-1", Token: "t-1"},
	Where:      policy.Where{Connector: "slack", Tool: "post", Mode: "write"},
	Connection: &policy.Connection{ID: "sc-1", Name: "Sales", Account: "sales@example.com"},
	What:       policy.What{Arguments: json.RawMessage(`{"text":"hi"}`)},
	Findings:   []policy.Finding{{Detector: "ssn", Path: "what.arguments.text"}},
	Approval:   &policy.Approval{Plan: "p-1", By: "alice"},
	Grant:      &policy.Grant{Plan: "p-1", By: "alice"},
	Job:        &policy.Job{Name: "digest", ID: "j-1"},
	Run:        &policy.Run{ID: "r-1", Trigger: "schedule", Calls: 1},
	App:        &policy.App{ID: "a-1", Name: "board", Owner: "bob", Plan: "p-2"},
}

// inputSchema, which rules are checked against, has exactly the fields of
// policy.Input as the rules receive it: a field on one side only would
// refuse good rules, or let a rule read a field that never comes.
func TestTheInputSchemaMatchesTheInput(t *testing.T) {
	if !allSet(reflect.ValueOf(full)) {
		t.Fatal("full leaves a field of policy.Input unset: set it")
	}
	raw, err := json.Marshal(full)
	if err != nil {
		t.Fatal(err)
	}
	var doc any
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	var schema map[string]any
	if err := json.Unmarshal([]byte(inputSchema), &schema); err != nil {
		t.Fatal(err)
	}
	got, want := schemaPaths(schema, ""), docPaths(doc, "")
	if !slices.Equal(got, want) {
		t.Fatalf("schema fields\n %v\ninput fields\n %v", got, want)
	}
}

// allSet reports whether every field of v, a struct, and of the structs
// it holds is set.
func allSet(v reflect.Value) bool {
	switch v.Kind() {
	case reflect.Pointer:
		return !v.IsNil() && allSet(v.Elem())
	case reflect.Struct:
		for i := range v.NumField() {
			if !allSet(v.Field(i)) {
				return false
			}
		}
		return true
	case reflect.Slice:
		return v.Len() > 0 && (v.Type().Elem().Kind() != reflect.Struct || allSet(v.Index(0)))
	}
	return !v.IsZero()
}

// schemaPaths are the dotted paths of the properties schema declares, not
// below what.arguments (free); an array's items count as its path.
func schemaPaths(schema map[string]any, at string) []string {
	var out []string
	props, _ := schema["properties"].(map[string]any)
	for name, sub := range props {
		p := at + name
		out = append(out, p)
		s, _ := sub.(map[string]any)
		if items, ok := s["items"].(map[string]any); ok {
			s = items
		}
		if p != "what.arguments" {
			out = append(out, schemaPaths(s, p+".")...)
		}
	}
	slices.Sort(out)
	return out
}

// docPaths are the dotted paths of doc's object keys, in the same way.
func docPaths(doc any, at string) []string {
	var out []string
	switch d := doc.(type) {
	case map[string]any:
		for name, sub := range d {
			p := at + name
			out = append(out, p)
			if p != "what.arguments" {
				out = append(out, docPaths(sub, p+".")...)
			}
		}
	case []any:
		if len(d) > 0 {
			out = append(out, docPaths(d[0], at)...)
		}
	}
	slices.Sort(out)
	return out
}
