package model

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"
)

// WorkflowEvent is one event a source delivers to an installed copy whose
// workflow has the event trigger: where it came from, the sender's id for
// it, when the sender says it happened, and its fields. Everything but
// Source is the sender's, untrusted input.
type WorkflowEvent struct {
	Source string
	ID     string
	At     time.Time
	Fields map[string]json.RawMessage
}

// EventSourceAddress is the source of an event delivered to a copy's
// signed web address.
const EventSourceAddress = "address"

// The bounds of an event, in characters: its id, and one field's value.
const (
	MaxEventID    = 200
	MaxEventValue = 8000
)

// Validate checks what the sender wrote that a run is shown: the id, one
// line of visible text.
func (e *WorkflowEvent) Validate() error {
	var v validator
	if e.Source == "" {
		v.add("source", "is required")
	}
	v.line("id", e.ID, MaxEventID, true)
	return v.err()
}

// Params are the values of the run e starts for the declared parameters
// fill names, each from e's field of the same name. Any other field is
// ignored, as is a name the job does not declare: an event never sets an
// input its trigger does not name. A field left out or null leaves its
// input to the job's default. A value is text, a number or true/false,
// written as text, of its input's type, visible text (line breaks and tabs
// allowed) of at most MaxEventValue characters. nil when it sets none.
func (e WorkflowEvent) Params(declared []JobParameter, fill []string) (map[string]string, error) {
	var v validator
	var out map[string]string
	for _, p := range declared {
		raw, ok := e.Fields[p.Name]
		if !ok || !slices.Contains(fill, p.Name) {
			continue
		}
		f := "fields." + p.Name
		var val any
		if err := json.Unmarshal(raw, &val); err != nil {
			v.add(f, "does not parse")
			continue
		}
		var text string
		switch x := val.(type) {
		case nil:
			continue
		case string:
			text = x
		case bool:
			text = fmt.Sprint(x)
		case float64:
			text = strings.TrimSpace(string(raw))
		default:
			v.add(f, "must be text, a number or true/false")
			continue
		}
		switch {
		case p.Type == "integer" && !integerText.MatchString(text):
			v.add(f, "must be an integer")
		case p.Type == "number" && !numberText.MatchString(text):
			v.add(f, "must be a number")
		case p.Type == "boolean" && text != "true" && text != "false":
			v.add(f, "must be true or false")
		}
		v.maxLen(f, text, MaxEventValue)
		v.visible(f, text)
		if out == nil {
			out = map[string]string{}
		}
		out[p.Name] = text
	}
	if err := v.err(); err != nil {
		return nil, err
	}
	return out, nil
}
