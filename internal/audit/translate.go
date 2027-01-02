package audit

import (
	"encoding/json"
	"maps"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Row is one Tapas audit row as it is when it is sent, with its
// identifiers resolved by the store at that moment.
type Row struct {
	ID, Action           string // Action as it is stored
	At                   time.Time
	Allowed              bool
	Via                  string // as store.ActorStrings writes it
	ActorSubject         string // the person's subject, people.id for a local account, or the trusted app's ID
	System               string // the component, for a system actor, without "system:"
	ObjectKind, ObjectID string
	ObjectName           string // exported only for the kinds objectID names
	ObjectSubject        string // for kind person, resolved as ActorSubject is; for kind account, the people.id of that local account, or empty
	OwnerSubject         string
	Detail               json.RawMessage // never copied: read only as its action's mapping says
}

// A mapping is what one action's rows put in an event besides who, how and
// what it was done to. Its texts are keys of the row's detail; an empty one
// is nothing.
type mapping struct {
	// name is the action's name in the format, when it is not the stored one.
	name string
	// outcome is exported only when its value is one of outcomes: words
	// Tapas's own code writes, never text a person, an agent or a connector
	// supplied. Each stored word has the one an event says it with, which
	// must be true of the action: how it ended.
	outcome  string
	outcomes map[string]string
	// count is how many things, and bytes how many bytes, the action was
	// about.
	count, bytes string
	// operation is exported only when the detail's tool_offered is true: an
	// agent can ask for any name.
	operation string
}

// actions are the actions Tapas writes, as they are stored. An action that
// is written and not here still translates, without what a mapping adds;
// storetest fails the test that wrote it.
var actions = map[string]mapping{
	"ActionApplied":  {name: "plan.applied"},
	"ActionFailed":   {name: "plan.failed"},
	"ActionRejected": {name: "plan.rejected"},

	"account.delete": {},
	"account.put":    {},

	"agent_access.revoke":  {},
	"agent_access.unblock": {},
	"agents.policy.update": {},

	"ai.models.reset":    {},
	"ai.models.update":   {},
	"ai.settings.reset":  {},
	"ai.settings.update": {},

	"app.admin_open": {},
	// An agent's request to an app of its person's (proxy.ServeAgent): a row
	// when it is sent and one when it ended; the method, path and status stay
	// in the row.
	"app.agent_use":             {outcome: "outcome", outcomes: same("sent", "ok", "no_answer")},
	"app.call.refuse":           {}, // nothing is exported from its detail until decided safe
	"app.call_consent.agree":    {}, // nothing is exported from its detail until decided safe
	"app.call_consent.withdraw": {},
	"app.connectors.grant":      {}, // nothing is exported from its detail until decided safe
	"app.create":                {},
	"app.delete":                {},
	"app.editors.set":           {}, // nothing is exported from its detail until decided safe
	"app.git_token_adopt":       {},
	"app.git_token_remove":      {},
	"app.git_token_set":         {},
	"app.preview_hook_set":      {},
	"app.purge":                 {},
	"app.repo.update":           {}, // nothing is exported from its detail until decided safe
	"app.set_env":               {},
	"app.start_on_open":         {},
	"app.stop_idle":             {},
	"app.thumbnail_remove":      {},
	"app.thumbnail_set":         {},
	"app.token_revoked":         {},
	"app.trust.expire":          {},
	"app.trust.off":             {},
	"app.trust.on":              {},
	"app.update":                {},

	"approval.approve": {},
	"approval.cancel":  {},
	"approval.create":  {},
	"approval.decline": {},
	"approval.expire":  {},

	// The switch of export (store.AuditExport.Switch), about the setting
	// audit.export.
	"audit.export.disabled": {},
	"audit.export.enabled":  {},
	// An operator's answer to the events export set aside or left waiting
	// (store.AuditExport.Retry, Discard and DiscardWaitingBefore), about
	// the event by its ID, or about how many waiting events were discarded.
	"audit.set_aside.discard": {},
	"audit.set_aside.retry":   {},
	"audit.waiting.discard":   {count: "count"},

	"backup.run": {},

	// The broker's outcomes (internal/connectors/broker, record.go and
	// grant.go); a test there keeps the two lists the same.
	"connector.call": {operation: "tool", outcome: "outcome", outcomes: same(
		"ok", "tool_error", "denied_token", "denied_authz", "denied_policy", "denied_grant", "denied_not_connected",
		"not_connected", "upstream_error", "timeout", "connector_changed", "proposed",
	)},
	"connector.connect": {},
	"connector.create":  {},
	"connector.delete":  {},
	// How revoking the person's tokens at the connector went (vault.revoke);
	// the connection is gone either way, so the words say what they are
	// about. kept is an access left because revoking it would have ended
	// another connection of the same account, none a server that cannot
	// revoke, skipped one that was not asked. Only a removed person's row has a number of connections.
	"connector.disconnect": {outcome: "revoke", outcomes: map[string]string{
		"ok": "revoked", "kept": "revoke_kept", "failed": "revoke_failed", "none": "revoke_unsupported", "skipped": "revoke_skipped",
	}, count: "connections"},
	// Why the refresh failed and the person must connect again
	// (vault.needsReauth). Tests there keep both lists the same.
	"connector.refresh_failed": {outcome: "reason", outcomes: same("invalid_grant", "no_refresh_token", "client_rejected")},
	// A connector's shared connection made, confirmed, given another
	// credential or other places, and removed (store.SharedConnections), with
	// how revoking it went as for a disconnect; a person's choice of one for
	// their calls.
	"connector.share":         {},
	"connector.share_confirm": {},
	"connector.share_places":  {},
	"connector.share_renew":   {},
	"connector.unshare": {outcome: "revoke", outcomes: map[string]string{
		"ok": "revoked", "kept": "revoke_kept", "failed": "revoke_failed", "none": "revoke_unsupported", "skipped": "revoke_skipped",
	}},
	"connector.update": {},
	"connector.use":    {},

	"device.approve": {},
	"device.deny":    {},

	"file.create": {bytes: "bytes"},
	"file.delete": {bytes: "bytes"},
	// A folder's size is not counted.
	"file.delete_folder": {},
	"file.read":          {bytes: "bytes"},
	"file.save":          {bytes: "bytes"},
	"file.upload":        {bytes: "bytes"},

	"folder.create": {},
	"folder.delete": {},
	"group.create":  {},

	"home.adopt":   {},
	"home.delete":  {},
	"home.resize":  {},
	"home.restore": {},

	"home_layout.reset": {}, // nothing is exported from its detail until decided safe
	"home_layout.set":   {}, // nothing is exported from its detail until decided safe

	"job.cancel":                        {},
	"job.connectors.remove":             {},
	"job.create":                        {},
	"job.delete":                        {},
	"job.event":                         {}, // an event started a run of an installed copy: its detail holds the sender's id, nothing exported
	"job.event_address.approve":         {},
	"job.event_address.end_old_secrets": {},
	"job.event_address.remove":          {},
	"job.event_address.rotate":          {},
	"job.event_address.set":             {},
	"job.prune_runs":                    {count: "removed"},
	"job.purge":                         {},
	// A workflow run's question to a person, and how it ended. Their
	// details name the person asked: nothing is exported from them until
	// decided safe.
	"job.notice.tell":      {}, // a workflow run told a person something: its detail names them, nothing exported
	"job.question.answer":  {},
	"job.question.ask":     {},
	"job.question.decline": {},
	"job.question.overdue": {},
	"job.review":           {}, // nothing is exported from its detail until decided safe
	"job.run":              {},
	"job.set_env":          {},
	"job.update":           {},
	"job.workflow_version": {}, // nothing is exported from its detail until decided safe

	"person.create":      {},
	"person.notices.set": {}, // nothing is exported from its detail until decided safe

	"restore.hold":    {count: "apps"},
	"restore.release": {count: "apps"},

	"secret.create":     {},
	"secret.delete":     {},
	"secret.delete_all": {count: "count"},
	"secret.set_note":   {},
	"secret.set_value":  {},

	"session.create":     {},
	"session.delete":     {},
	"session.delete_for": {count: "sessions"},

	// A post in a Slack channel (slackbot): what became of a person's press.
	// The channel and the files' names stay in the row.
	"slack_post.cancel": {},
	"slack_post.post":   {outcome: "outcome", outcomes: same("posted", "without_files", "refused", "changed", "unconfirmed")},

	"storage.probe":    {},
	"storage.retry":    {},
	"storage.schedule": {},

	"template.delete": {},
	"template.put":    {},

	"token.create":         {},
	"token.delete_for":     {count: "tokens"},
	"token.revoke":         {},
	"token.revoke_for_app": {count: "tokens"},

	"workflow.import":       {}, // nothing is exported from its detail until decided safe
	"workflow.publish":      {}, // nothing is exported from its detail until decided safe
	"workflow.withdraw":     {}, // nothing is exported from its detail until decided safe
	"gap_report.create":     {},
	"gap_report.delete":     {},
	"gap_report.delete_all": {},
	"gap_report.list_all":   {},
	"gap_report.read":       {},
}

// same is words that an event says as they are stored.
func same(words ...string) map[string]string {
	m := make(map[string]string, len(words))
	for _, w := range words {
		m[w] = w
	}
	return m
}

// Actions are the actions Tapas writes, as they are stored, sorted.
func Actions() []string { return slices.Sorted(maps.Keys(actions)) }

// Outcomes are the outcome words of a stored action's rows, as they are
// stored, sorted; none for an action that has no outcome.
func Outcomes(action string) []string { return slices.Sorted(maps.Keys(actions[action].outcomes)) }

// ActionName is the format's name of a stored action.
func ActionName(stored string) string {
	if n := actions[stored].name; n != "" {
		return n
	}
	return stored
}

// StoredAction is the action whose rows have this name in the format:
// ActionName the other way.
func StoredAction(name string) string {
	for stored, m := range actions {
		if m.name != "" && m.name == name {
			return stored
		}
	}
	return name
}

// KindName is the format's name of a stored object kind. Rows of gap reports
// were written with a hyphen, which the format refuses, up to Tapas 0.5.51.
func KindName(stored string) string {
	if stored == "gap-report" {
		return "gap_report"
	}
	return stored
}

// settings are the names of Tapas's own settings, which are constants of
// its code, by object kind.
var settings = map[string][]string{
	"settings": {"agents", "ai", "ai-models", "audit.export"},
	"storage":  {"requests"},
}

// Translate is the event of a row. The event leaves Tapas for a store that
// is never corrected, so a value that is not known to be safe, or that is
// off its field's pattern, is left out and never cut short. The event of a
// row of a known action passes Validate, unless the row's own id, time or
// via cannot be used.
func Translate(r Row) Event {
	m := actions[r.Action]
	d := fields(r.Detail)
	e := Event{
		Version: Version, ID: clean(ident, r.ID), Time: r.At.UTC(), Action: clean(word, ActionName(r.Action)), Result: ResultRefused,
		Outcome: m.outcomes[d.text(m.outcome)], Count: d.number(m.count), Bytes: d.number(m.bytes),
		ActorKind: "person", ActorSubject: clean(ident, r.ActorSubject),
		ObjectKind: clean(word, KindName(r.ObjectKind)), ObjectID: objectID(r), ObjectOwner: clean(ident, r.OwnerSubject),
	}
	if r.Allowed {
		e.Result = ResultAllowed
	}
	if string(d["tool_offered"]) == "true" {
		e.Operation = clean(operation, d.text(m.operation))
	}
	if id, ok := strings.CutPrefix(r.Via, "token:"); ok {
		e.ViaKind, e.ViaTokenID = "token", clean(ident, id)
		return e
	}
	switch r.Via {
	case "session":
		e.ViaKind = "session"
	case "system":
		e.ViaKind, e.ActorKind, e.ActorSubject, e.ActorComponent = "system", "system", "", clean(word, r.System)
	case "trusted":
		e.ViaKind, e.ActorKind = "trusted", "app"
	}
	return e
}

// objectID says what a row was done to. A name is exported only for a kind
// whose names an admin or Tapas's code chose; every other name can be a
// person's, or their words.
func objectID(r Row) string {
	switch r.ObjectKind {
	case "person", "account":
		return clean(ident, r.ObjectSubject)
	case "template", "group":
		return clean(ident, r.ObjectName)
	case "connector":
		// Without an ID no connector was found, and the name is what the
		// caller asked for: an agent can ask for any text.
		if r.ObjectID == "" {
			return ""
		}
		return clean(ident, r.ObjectName)
	case "settings", "storage":
		if slices.Contains(settings[r.ObjectKind], r.ObjectName) {
			return r.ObjectName
		}
		return ""
	}
	return clean(ident, r.ObjectID)
}

// clean is s, or empty when it does not match its field's pattern.
func clean(pattern *regexp.Regexp, s string) string {
	if !pattern.MatchString(s) {
		return ""
	}
	return s
}

// detail is a row's detail by key, as it was written. Keys are matched
// exactly, which decoding into a struct does not do.
type detail map[string]json.RawMessage

// fields reads a detail; one that is no JSON object has no fields. A key
// that is empty is no field either: it is how a mapping says it takes none.
func fields(raw json.RawMessage) detail {
	var d detail
	if json.Unmarshal(raw, &d) != nil {
		return nil
	}
	delete(d, "")
	return d
}

// text is the text at key, empty when there is none.
func (d detail) text(key string) string {
	var s string
	if json.Unmarshal(d[key], &s) != nil {
		return ""
	}
	return s
}

// number is the whole number at key that is not negative, nil when there is
// none.
func (d detail) number(key string) *int64 {
	n, err := strconv.ParseInt(string(d[key]), 10, 64)
	if err != nil || n < 0 {
		return nil
	}
	return &n
}
