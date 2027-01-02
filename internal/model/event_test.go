package model_test

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/nebari-dev/javo/internal/model"
)

func eventOf(t *testing.T, body string) model.WorkflowEvent {
	t.Helper()
	var fields map[string]json.RawMessage
	if err := json.Unmarshal([]byte(body), &fields); err != nil {
		t.Fatal(err)
	}
	return model.WorkflowEvent{Source: model.EventSourceAddress, ID: "ev-1", At: time.Unix(1700000000, 0), Fields: fields}
}

var declared = []model.JobParameter{
	{Name: "title", Type: "string"}, {Name: "count", Type: "integer", Default: "1"},
	{Name: "urgent", Type: "boolean", Default: "false"}, {Name: "team", Type: "string", Default: "core"},
}

// An event fills only the inputs its trigger names, from its fields of the
// same name: every other field is ignored, so an event never sets an input
// the installer owns, nor one the job does not declare.
func TestAnEventFillsOnlyTheInputsItsTriggerNames(t *testing.T) {
	ev := eventOf(t, `{"title": "Disk full", "count": 3, "urgent": true, "team": "intruders", "extra": {"x": 1}, "PATH": "/tmp"}`)
	got, err := ev.Params(declared, []string{"title", "count", "urgent", "missing"})
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{"title": "Disk full", "count": "3", "urgent": "true"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("Params = %v, want %v", got, want)
	}
}

// A field left out or null leaves its input to the job's default.
func TestAnEventWithoutAFieldLeavesItsDefault(t *testing.T) {
	got, err := eventOf(t, `{"title": null}`).Params(declared, []string{"title", "count"})
	if err != nil || len(got) != 0 {
		t.Errorf("Params = %v, %v; want nothing set", got, err)
	}
}

func TestAnEventsValuesAreCheckedAgainstTheirInputs(t *testing.T) {
	for name, body := range map[string]string{
		"an object":            `{"title": {"a": 1}}`,
		"a list":               `{"title": ["a"]}`,
		"text for an integer":  `{"count": "three"}`,
		"a fraction":           `{"count": 1.5}`,
		"text for a boolean":   `{"urgent": "yes"}`,
		"a hidden override":    `{"title": "ok \u202egnp.exe"}`,
		"a control character":  `{"title": "bell\u0007"}`,
		"a value that is long": `{"title": "` + strings.Repeat("a", model.MaxEventValue+1) + `"}`,
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := eventOf(t, body).Params(declared, []string{"title", "count", "urgent"}); err == nil {
				t.Error("taken")
			}
		})
	}
	if got, err := eventOf(t, `{"title": "line one\nline two\ttab"}`).Params(declared, []string{"title"}); err != nil || got["title"] != "line one\nline two\ttab" {
		t.Errorf("line breaks and tabs: %v, %v", got, err)
	}
}

func TestAnEventIDIsOneLineOfVisibleText(t *testing.T) {
	ok := eventOf(t, `{}`)
	if err := ok.Validate(); err != nil {
		t.Fatalf("a good event: %v", err)
	}
	for name, id := range map[string]string{
		"no id": "", "two lines": "a\nb", "hidden text": "a\u2066b", "too long": strings.Repeat("i", model.MaxEventID+1),
	} {
		ev := ok
		ev.ID = id
		if err := ev.Validate(); err == nil {
			t.Errorf("%s: taken", name)
		}
	}
}
