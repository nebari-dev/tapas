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
