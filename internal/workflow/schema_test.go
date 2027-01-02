package workflow_test

import (
	"bytes"
	"encoding/json"
	"os"
	"reflect"
	"slices"
	"sort"
	"strings"
	"testing"

	"github.com/google/jsonschema-go/jsonschema"

	"github.com/nebari-dev/javo/internal/model"
	"github.com/nebari-dev/javo/internal/workflow"
)

// The schema the API serves is the one in the repository's docs.
func TestSchemaIsTheDocsCopy(t *testing.T) {
	docs, err := os.ReadFile("../../docs/schemas/workflow.schema.json")
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(docs, workflow.Schema()) {
		t.Fatal("docs/schemas/workflow.schema.json differs from internal/workflow/workflow.schema.json: copy one over the other")
	}
}

// Every field workflow.yaml has is in the schema, with a description, and
// the schema has no field the format lacks: a field added to
// model.WorkflowSpec fails here until it is documented.
func TestSchemaHasEveryField(t *testing.T) {
	var doc map[string]any
	if err := json.Unmarshal(workflow.Schema(), &doc); err != nil {
		t.Fatal(err)
	}
	defs, _ := doc["$defs"].(map[string]any)
	resolve := func(s map[string]any) map[string]any {
		for {
			if items, ok := s["items"].(map[string]any); ok {
				s = items
				continue
			}
			ref, ok := s["$ref"].(string)
			if !ok {
				return s
			}
			s, _ = defs[strings.TrimPrefix(ref, "#/$defs/")].(map[string]any)
		}
	}
	var check func(at string, s map[string]any, typ reflect.Type)
	check = func(at string, s map[string]any, typ reflect.Type) {
		for typ.Kind() == reflect.Slice {
			typ = typ.Elem()
		}
		if typ.Kind() != reflect.Struct {
			return
		}
		props, _ := s["properties"].(map[string]any)
		var want, got []string
		for i := range typ.NumField() {
			f := typ.Field(i)
			name, _, _ := strings.Cut(f.Tag.Get("json"), ",")
			want = append(want, name)
			p, ok := props[name].(map[string]any)
			if !ok {
				continue
			}
			if d, _ := p["description"].(string); d == "" {
				t.Errorf("%s%s has no description", at, name)
			}
			if f.Type != reflect.TypeOf(json.RawMessage{}) {
				check(at+name+".", resolve(p), f.Type)
			}
		}
		for k := range props {
			got = append(got, k)
		}
		sort.Strings(want)
		sort.Strings(got)
		if !slices.Equal(want, got) {
			t.Errorf("%s: schema properties %v, workflow.yaml's fields %v", strings.TrimSuffix(at, "."), got, want)
		}
		if s["additionalProperties"] != false {
			t.Errorf("%s: additionalProperties is not false: a misspelt key would pass", strings.TrimSuffix(at, "."))
		}
	}
	check("", doc, reflect.TypeOf(model.WorkflowSpec{}))
}

// The schema lists the trigger kinds the code accepts: a kind added to
// model.WorkflowTriggerKinds fails here until the schema has it.
func TestSchemaHasEveryTriggerKind(t *testing.T) {
	var doc struct {
		Defs struct {
			Trigger struct {
				Properties struct {
					Kind struct {
						Enum []string `json:"enum"`
					} `json:"kind"`
				} `json:"properties"`
			} `json:"trigger"`
		} `json:"$defs"`
	}
	if err := json.Unmarshal(workflow.Schema(), &doc); err != nil {
		t.Fatal(err)
	}
	got := slices.Sorted(slices.Values(doc.Defs.Trigger.Properties.Kind.Enum))
	want := slices.Sorted(slices.Values(model.WorkflowTriggerKinds()))
	if !slices.Equal(got, want) {
		t.Fatalf("schema trigger kinds %v, the code accepts %v", got, want)
	}
}

// The schema accepts and refuses the same triggers the code does, for every
// kind the code accepts.
func TestSchemaAgreesOnTriggers(t *testing.T) {
	var s jsonschema.Schema
	if err := json.Unmarshal(workflow.Schema(), &s); err != nil {
		t.Fatal(err)
	}
	rs, err := s.Resolve(nil)
	if err != nil {
		t.Fatal(err)
	}
	var triggers []string
	for _, kind := range append(model.WorkflowTriggerKinds(), "unknown") {
		triggers = append(triggers,
			"{kind: "+kind+"}",
			"{kind: "+kind+", cron: \"0 7 * * 1-5\", timeZone: Europe/London}",
			"{kind: "+kind+", cron: \"0 7 * * 1-5\"}",
			"{kind: "+kind+", timeZone: Europe/London}",
			"{kind: "+kind+", inputs: [title]}",
			"{kind: "+kind+", inputs: [title, title]}",
			"{kind: "+kind+", inputs: []}",
		)
	}
	for _, trigger := range triggers {
		yml := "task: run\ntriggers: [" + trigger + "]\ninputs: [{name: title, type: string}]\n"
		_, codeErr := model.ParseWorkflowSpec([]byte(yml))
		j, err := model.YAMLToJSON([]byte(yml))
		if err != nil {
			t.Fatal(err)
		}
		var instance any
		if err := json.Unmarshal(j, &instance); err != nil {
			t.Fatal(err)
		}
		schemaErr := rs.Validate(instance)
		if (codeErr == nil) != (schemaErr == nil) {
			t.Errorf("%s: the code says %v, the schema says %v", trigger, codeErr, schemaErr)
		}
	}
}
