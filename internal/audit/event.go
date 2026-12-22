// Package audit holds the audit event format that Nebari applications
// share, described in site/src/content/docs/reference/audit-events.md.
package audit

import (
	"errors"
	"net/netip"
	"regexp"
	"slices"
	"time"
)

// Version is the format's version, and the value of the reserved field
// that marks an audit line.
const Version = 1

// The values of Event.Result.
const (
	ResultAllowed = "allowed"
	ResultRefused = "refused"
)

// Event is one audit event. An empty text field and a nil number are
// absent. No field is free text, and none may hold anything personal
// beyond a subject ID and, for a sign-in, the IP address.
type Event struct {
	Version        int       `json:"audit_version"`
	ID             string    `json:"id"`
	Time           time.Time `json:"time"`
	App            string    `json:"app,omitempty"` // set by the audit collector; empty in what a source sends
	Action         string    `json:"action"`
	Result         string    `json:"result"` // ResultAllowed or ResultRefused
	Outcome        string    `json:"outcome,omitempty"`
	Operation      string    `json:"operation,omitempty"` // what was called inside the action: a connector call's tool
	Count          *int64    `json:"count,omitempty"`
	Bytes          *int64    `json:"bytes,omitempty"`
	ActorKind      string    `json:"actor.kind"`                // person, system or app
	ActorComponent string    `json:"actor.component,omitempty"` // the system component, only for kind system
	ActorSubject   string    `json:"actor.subject,omitempty"`
	ViaKind        string    `json:"via.kind"` // session, token, system or trusted
	ViaTokenID     string    `json:"via.token_id,omitempty"`
	ObjectKind     string    `json:"object.kind"`
	ObjectID       string    `json:"object.id,omitempty"`
	ObjectOwner    string    `json:"object.owner_subject,omitempty"`
	SourceIP       string    `json:"source_ip,omitempty"`
}

// A rule is one check of the format. Its name is a contract: the test
// events name it, and the audit collector counts what it drops by it.
type rule struct {
	name   string
	broken func(Event) bool
}

// Without the m flag, $ is the end of the text and not a place before a
// last newline, as it is in some other engines.
var (
	word      = regexp.MustCompile(`^[a-z0-9_.]{1,64}$`)
	operation = regexp.MustCompile(`^[A-Za-z0-9_.-]{1,128}$`) // what MCP allows in a tool's name
	ident     = regexp.MustCompile(`^[A-Za-z0-9._:/-]{1,128}$`)
)

// rules are the format's rules in the order of its fields. A change here
// changes testdata/format-v1.json and the reference page first.
var rules = []rule{
	{"audit_version.value", func(e Event) bool { return e.Version != Version }},
	{"id.pattern", func(e Event) bool { return !ident.MatchString(e.ID) }},
	// OTLP counts nanoseconds from 1970 and reads zero as no time.
	{"time.required", func(e Event) bool { return !e.Time.After(time.Unix(0, 0)) }},
	{"action.pattern", func(e Event) bool { return !word.MatchString(e.Action) }},
	{"result.value", func(e Event) bool { return e.Result != ResultAllowed && e.Result != ResultRefused }},
	{"outcome.pattern", func(e Event) bool { return e.Outcome != "" && !word.MatchString(e.Outcome) }},
	{"operation.pattern", func(e Event) bool { return e.Operation != "" && !operation.MatchString(e.Operation) }},
	{"count.range", func(e Event) bool { return e.Count != nil && *e.Count < 0 }},
	{"bytes.range", func(e Event) bool { return e.Bytes != nil && *e.Bytes < 0 }},
	{"actor.kind.value", func(e Event) bool { return !slices.Contains([]string{"person", "system", "app"}, e.ActorKind) }},
	{"actor.component.system_only", func(e Event) bool { return e.ActorComponent != "" && e.ActorKind != "system" }},
	{"actor.component.pattern", func(e Event) bool { return e.ActorComponent != "" && !word.MatchString(e.ActorComponent) }},
	{"actor.subject.pattern", func(e Event) bool { return e.ActorSubject != "" && !ident.MatchString(e.ActorSubject) }},
	{"via.kind.value", func(e Event) bool {
		return !slices.Contains([]string{"session", "token", "system", "trusted"}, e.ViaKind)
	}},
	{"via.token_id.pattern", func(e Event) bool { return e.ViaTokenID != "" && !ident.MatchString(e.ViaTokenID) }},
	{"object.kind.pattern", func(e Event) bool { return !word.MatchString(e.ObjectKind) }},
	{"object.id.pattern", func(e Event) bool { return e.ObjectID != "" && !ident.MatchString(e.ObjectID) }},
	{"object.owner_subject.pattern", func(e Event) bool { return e.ObjectOwner != "" && !ident.MatchString(e.ObjectOwner) }},
	{"source_ip.address", func(e Event) bool { return e.SourceIP != "" && !isAddress(e.SourceIP) }},
}

// isAddress says whether s is an IPv4 or IPv6 address. One with a zone is
// not: what follows the % is free text.
func isAddress(s string) bool {
	addr, err := netip.ParseAddr(s)
	return err == nil && addr.Zone() == ""
}

// Validate reports the first rule of the format that the event breaks, as
// "audit: rule <name>". The error never holds a field's value.
func (e Event) Validate() error {
	for _, r := range rules {
		if r.broken(e) {
			return errors.New("audit: rule " + r.name)
		}
	}
	return nil
}
