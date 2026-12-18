package audit

import (
	"bytes"
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"
)

// formatEvent is one entry of testdata/format-v1.json, the format's rules
// written for a machine. Other repositories run their own check over a
// copy of that file, so the names of the rules are a contract.
type formatEvent struct {
	Name  string `json:"name"`
	Valid bool   `json:"valid"`
	Rule  string `json:"rule"`
	Event Event  `json:"event"`
}

func formatEvents(t *testing.T) []formatEvent {
	t.Helper()
	raw, err := os.ReadFile("testdata/format-v1.json")
	if err != nil {
		t.Fatal(err)
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	var events []formatEvent
	if err := dec.Decode(&events); err != nil {
		// Not the error itself: it can hold a field's value.
		t.Fatalf("format-v1.json cannot be read near byte %d (%T)", dec.InputOffset(), err)
	}
	return events
}

func TestFormatEvents(t *testing.T) {
	seen := map[string]bool{}
	for _, tt := range formatEvents(t) {
		t.Run(tt.Name, func(t *testing.T) {
			if tt.Name == "" || seen[tt.Name] {
				t.Error("the event has no name, or one another event has")
			}
			seen[tt.Name] = true
			if tt.Valid != (tt.Rule == "") {
				t.Error("an event names a rule exactly when it is not valid")
			}
			if tt.Event.App != "" {
				t.Error("the event sets app, which only the collector sets")
			}
			want := ""
			if !tt.Valid {
				want = "audit: rule " + tt.Rule
			}
			got := ""
			if err := tt.Event.Validate(); err != nil {
				got = err.Error()
			}
			if got != want {
				t.Errorf("Validate() = %q, want %q", got, want)
			}
			// A checker that asks the rules in another order must
			// still give the file's answer.
			var broken []string
			for _, r := range rules {
				if r.broken(tt.Event) {
					broken = append(broken, r.name)
				}
			}
			if len(broken) > 1 {
				t.Errorf("the event breaks more than one rule: %v", broken)
			}
		})
	}
}

func TestEveryRuleHasAnEvent(t *testing.T) {
	inFile := map[string]bool{}
	for _, e := range formatEvents(t) {
		if e.Rule != "" {
			inFile[e.Rule] = true
		}
	}
	inCode := map[string]bool{}
	for _, r := range rules {
		if inCode[r.name] {
			t.Errorf("two rules are named %s", r.name)
		}
		inCode[r.name] = true
		if !inFile[r.name] {
			t.Errorf("no event in format-v1.json breaks rule %s", r.name)
		}
	}
	for name := range inFile {
		if !inCode[name] {
			t.Errorf("format-v1.json names rule %s, which Validate does not have", name)
		}
	}
}

// validEvent has every field a source can send.
func validEvent() Event {
	count, size := int64(2), int64(512)
	return Event{
		Version: Version, ID: "e1", Time: time.Date(2026, 12, 16, 9, 30, 0, 0, time.UTC),
		Action: "connector.call", Result: ResultAllowed, Outcome: "ok", Operation: "notion-search",
		Count: &count, Bytes: &size,
		ActorKind: "system", ActorComponent: "cli", ActorSubject: "s1",
		ViaKind: "token", ViaTokenID: "t1",
		ObjectKind: "connector", ObjectID: "o1", ObjectOwner: "s2",
		SourceIP: "192.0.2.10",
	}
}

func TestValidateNeverGivesAValue(t *testing.T) {
	const marker = "MARKER of a person"
	tests := []struct {
		name string
		set  func(*Event)
		rule string
	}{
		{"id", func(e *Event) { e.ID = marker }, "id.pattern"},
		{"action", func(e *Event) { e.Action = marker }, "action.pattern"},
		{"result", func(e *Event) { e.Result = marker }, "result.value"},
		{"outcome", func(e *Event) { e.Outcome = marker }, "outcome.pattern"},
		{"operation", func(e *Event) { e.Operation = marker }, "operation.pattern"},
		{"actor.kind", func(e *Event) { e.ActorKind = marker }, "actor.kind.value"},
		{"actor.component", func(e *Event) { e.ActorComponent = marker }, "actor.component.pattern"},
		{"actor.subject", func(e *Event) { e.ActorSubject = marker }, "actor.subject.pattern"},
		{"via.kind", func(e *Event) { e.ViaKind = marker }, "via.kind.value"},
		{"via.token_id", func(e *Event) { e.ViaTokenID = marker }, "via.token_id.pattern"},
		{"object.kind", func(e *Event) { e.ObjectKind = marker }, "object.kind.pattern"},
		{"object.id", func(e *Event) { e.ObjectID = marker }, "object.id.pattern"},
		{"object.owner_subject", func(e *Event) { e.ObjectOwner = marker }, "object.owner_subject.pattern"},
		{"source_ip", func(e *Event) { e.SourceIP = marker }, "source_ip.address"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			e := validEvent()
			if err := e.Validate(); err != nil {
				t.Fatalf("the event before the change: %v", err)
			}
			tt.set(&e)
			err := e.Validate()
			if err == nil {
				t.Fatal("Validate() accepted the event")
			}
			if strings.Contains(err.Error(), "MARKER") {
				t.Error("the error holds the field's value")
			}
			if err.Error() != "audit: rule "+tt.rule {
				t.Errorf("the error is not only the rule %s", tt.rule)
			}
		})
	}
}

// The sets are written out here, apart from the patterns in event.go, so
// that a pattern that becomes too wide or too narrow fails.
func TestEveryASCIICharacterOfATextField(t *testing.T) {
	const (
		word  = "abcdefghijklmnopqrstuvwxyz0123456789_."
		upper = "ABCDEFGHIJKLMNOPQRSTUVWXYZ"
		tool  = upper + word + "-"
		ident = upper + word + ":/-"
	)
	tests := []struct {
		rule    string
		allowed string
		set     func(*Event, string)
	}{
		{"id.pattern", ident, func(e *Event, v string) { e.ID = v }},
		{"action.pattern", word, func(e *Event, v string) { e.Action = v }},
		{"outcome.pattern", word, func(e *Event, v string) { e.Outcome = v }},
		{"operation.pattern", tool, func(e *Event, v string) { e.Operation = v }},
		{"actor.component.pattern", word, func(e *Event, v string) { e.ActorComponent = v }},
		{"actor.subject.pattern", ident, func(e *Event, v string) { e.ActorSubject = v }},
		{"via.token_id.pattern", ident, func(e *Event, v string) { e.ViaTokenID = v }},
		{"object.kind.pattern", word, func(e *Event, v string) { e.ObjectKind = v }},
		{"object.id.pattern", ident, func(e *Event, v string) { e.ObjectID = v }},
		{"object.owner_subject.pattern", ident, func(e *Event, v string) { e.ObjectOwner = v }},
	}
	for _, tt := range tests {
		t.Run(tt.rule, func(t *testing.T) {
			for c := range 128 {
				char := string(rune(c))
				want := "audit: rule " + tt.rule
				if strings.Contains(tt.allowed, char) {
					want = ""
				}
				for _, value := range []string{char, char + "1", "1" + char, "1" + char + "1"} {
					e := validEvent()
					tt.set(&e, value)
					got := ""
					if err := e.Validate(); err != nil {
						got = err.Error()
					}
					if got != want {
						t.Errorf("with character %U: Validate() = %q, want %q", c, got, want)
						break
					}
				}
			}
		})
	}
}

// A time before 1970 has no OTLP form, so it can be no event of the file.
func TestValidateRefusesATimeBefore1970(t *testing.T) {
	e := validEvent()
	e.Time = time.Date(1969, 12, 31, 23, 59, 59, 0, time.UTC)
	if err := e.Validate(); err == nil || err.Error() != "audit: rule time.required" {
		t.Errorf("Validate() = %v, want rule time.required", err)
	}
}

func TestEventJSON(t *testing.T) {
	full := validEvent()
	full.App = "tapas"
	zero := int64(0)
	tests := []struct {
		name  string
		event Event
		want  string
	}{
		{"every field", full, `{"audit_version":1,"id":"e1","time":"2026-12-16T09:30:00Z","app":"tapas",` +
			`"action":"connector.call","result":"allowed","outcome":"ok","operation":"notion-search","count":2,"bytes":512,` +
			`"actor.kind":"system","actor.component":"cli","actor.subject":"s1","via.kind":"token","via.token_id":"t1",` +
			`"object.kind":"connector","object.id":"o1","object.owner_subject":"s2","source_ip":"192.0.2.10"}`},
		{"a count of zero is kept and absent fields are left out",
			Event{Version: Version, ID: "e1", Time: full.Time, Action: "a", Result: ResultRefused, Count: &zero,
				ActorKind: "person", ViaKind: "session", ObjectKind: "app"},
			`{"audit_version":1,"id":"e1","time":"2026-12-16T09:30:00Z","action":"a","result":"refused","count":0,` +
				`"actor.kind":"person","via.kind":"session","object.kind":"app"}`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := json.Marshal(tt.event)
			if err != nil {
				t.Fatal(err)
			}
			if string(got) != tt.want {
				t.Error("the JSON is not the expected one (its values are not shown)")
			}
		})
	}
}
