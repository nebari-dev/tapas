package audit

import (
	"encoding/json"
	"maps"
	"slices"
	"strings"
	"testing"
	"time"
)

// writtenKinds are the object kinds of the rows of each action, for the
// actions whose kind is not the first part of their name. A decided plan is
// about an app, a job or a connector.
var writtenKinds = map[string][]string{
	"ActionApplied": {"app", "job", "connector"}, "ActionRejected": {"app", "job", "connector"}, "ActionFailed": {"app", "job", "connector"},
	"agent_access.revoke": {"person"}, "agent_access.unblock": {"person"},
	"agents.policy.update": {"settings"}, "ai.models.reset": {"settings"}, "ai.models.update": {"settings"},
	"ai.settings.reset": {"settings"}, "ai.settings.update": {"settings"},
	"audit.export.disabled": {"settings"}, "audit.export.enabled": {"settings"},
	"audit.set_aside.discard": {"audit_event"}, "audit.set_aside.retry": {"audit_event"}, "audit.waiting.discard": {"audit_event"},
	"session.create": {"person"}, "session.delete": {"person"}, "session.delete_for": {"person"},
	"token.delete_for": {"person"}, "token.revoke_for_app": {"app"},
}

func kindsOf(action string) []string {
	if kinds := writtenKinds[action]; kinds != nil {
		return kinds
	}
	kind, _, _ := strings.Cut(action, ".")
	return []string{kind}
}

// allKinds is every object kind Tapas writes, and one it does not.
var allKinds = []string{"account", "app", "approval", "audit_event", "backup", "connector", "device", "file", "folder", "gap_report", "group", "home", "home_layout", "job", "person",
	"restore", "secret", "settings", "storage", "template", "token", "workflow", "unheard_of"}

var allVias = []string{"session", "token:t-1", "system", "trusted"}

// rowOf is a row of action as a person in the browser makes it.
func rowOf(action, kind string) Row {
	return Row{
		ID: "e-1", Action: action, At: time.Date(2026, 12, 16, 10, 30, 0, 0, time.FixedZone("", 3600)), Allowed: true, Via: "session",
		ActorSubject: "sub-actor", ObjectKind: kind, ObjectID: "o-1", ObjectSubject: "sub-object", OwnerSubject: "sub-owner",
	}
}

// n is a pointer to v, for Event's numbers.
func n(v int64) *int64 { return &v }

// show is e for comparing: pointers as their values.
func show(t *testing.T, e Event) string {
	t.Helper()
	b, err := json.Marshal(e)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// What each action takes from its detail. Every action is here, also those
// that take nothing, so that a new one is a decision.
func TestTranslateEveryAction(t *testing.T) {
	t.Parallel()
	type want struct {
		detail       string
		action       string // when it is not the row's
		outcome      string
		operation    string
		count, bytes *int64
	}
	nothing := want{detail: `{"outcome":"ok","count":1,"bytes":2,"tool":"echo","tool_offered":true}`}
	tests := map[string]want{
		"ActionApplied":  {action: "plan.applied", detail: `{"plan":"p","source":"ui","summary":"Restart","tool":"send"}`},
		"ActionRejected": {action: "plan.rejected", detail: `{"plan":"p","source":"ui","summary":"Restart"}`},
		"ActionFailed":   {action: "plan.failed", detail: `{"plan":"p","source":"ui","error":"no such app"}`},

		"connector.call": {detail: `{"tool":"notion-search","tool_offered":true,"mode":"read","outcome":"ok","agent":"","client":"claude-code","policy":"allow","upstreamCalls":3,"ms":412}`,
			outcome: "ok", operation: "notion-search"},
		"connector.disconnect":     {detail: `{"revoke":"failed"}`, outcome: "revoke_failed"},
		"connector.refresh_failed": {detail: `{"reason":"invalid_grant"}`, outcome: "invalid_grant"},
		"connector.unshare":        {detail: `{"revoke":"ok"}`, outcome: "revoked"},

		"app.agent_use": {detail: `{"method":"POST","path":"/upload","status":201,"outcome":"ok"}`, outcome: "ok"},

		"file.create":        {detail: `{"bytes":0}`, bytes: n(0)},
		"file.delete":        {detail: `{"bytes":512}`, bytes: n(512)},
		"file.delete_folder": {},
		"file.read":          {detail: `{"bytes":512}`, bytes: n(512)},
		"file.save":          {detail: `{"bytes":512}`, bytes: n(512)},
		"file.upload":        {detail: `{"bytes":5368709120}`, bytes: n(5368709120)},

		"job.prune_runs":       {detail: `{"removed":7,"keep":20}`, count: n(7)},
		"restore.hold":         {detail: `{"apps":0}`, count: n(0)},
		"restore.release":      {detail: `{"apps":4,"mode":"start","perMinute":10}`, count: n(4)},
		"secret.delete_all":    {detail: `{"count":3}`, count: n(3)},
		"session.delete_for":   {detail: `{"sessions":2}`, count: n(2)},
		"token.delete_for":     {detail: `{"tokens":2}`, count: n(2)},
		"token.revoke_for_app": {detail: `{"tokens":1}`, count: n(1)},

		// The number of waiting events an operator discarded.
		"audit.waiting.discard": {detail: `{"count":12}`, count: n(12)},

		// A gid is no number of things, a size is no number of bytes the
		// action was about, and a backup counts homes and folders apart.
		"backup.run":   {detail: `{"homes":3,"folders":2}`},
		"group.create": {detail: `{"gid":30001}`},
		"home.resize":  {detail: `{"size":"50Gi"}`},
	}
	for _, a := range []string{
		"account.delete", "account.put", "agent_access.revoke", "agent_access.unblock", "agents.policy.update",
		"ai.models.reset", "ai.models.update", "ai.settings.reset", "ai.settings.update",
		"app.admin_open", "app.call.refuse", "app.call_consent.agree", "app.call_consent.withdraw", "app.connectors.grant", "app.create", "app.delete", "app.editors.set", "app.git_token_adopt", "app.git_token_remove", "app.git_token_set",
		"app.preview_hook_set", "app.purge", "app.repo.update", "app.set_env", "app.start_on_open", "app.stop_idle", "app.thumbnail_remove", "app.thumbnail_set",
		"app.token_revoked", "app.trust.expire", "app.trust.off", "app.trust.on", "app.update",
		"approval.approve", "approval.cancel", "approval.create", "approval.decline", "approval.expire",
		"audit.export.disabled", "audit.export.enabled", "audit.set_aside.discard", "audit.set_aside.retry",
		"connector.connect", "connector.create", "connector.delete", "connector.share", "connector.share_confirm", "connector.share_places", "connector.share_renew", "connector.update", "connector.use", "device.approve", "device.deny",
		"folder.create", "folder.delete",
		"gap_report.create", "gap_report.delete", "gap_report.delete_all", "gap_report.list_all", "gap_report.read",
		"home.adopt", "home.delete", "home.restore",
		"home_layout.reset", "home_layout.set",
		"job.cancel", "job.connectors.remove", "job.create", "job.delete", "job.event", "job.event_address.approve", "job.event_address.end_old_secrets", "job.event_address.remove", "job.event_address.rotate", "job.event_address.set", "job.purge",
		"job.notice.tell", "job.question.answer", "job.question.ask", "job.question.decline", "job.question.overdue",
		"job.review", "job.run", "job.set_env", "job.update",
		"job.workflow_version",
		"person.create", "person.notices.set", "secret.create", "secret.delete", "secret.set_note", "secret.set_value", "session.create", "session.delete",
		"slack_post.cancel", "slack_post.post",
		"storage.probe", "storage.retry", "storage.schedule", "template.delete", "template.put", "token.create", "token.revoke",
		"workflow.import", "workflow.publish", "workflow.withdraw",
	} {
		tests[a] = nothing
	}
	for _, a := range Actions() {
		if _, ok := tests[a]; !ok {
			t.Errorf("no case for action %s", a)
		}
	}
	if !slices.IsSorted(Actions()) || len(slices.Compact(Actions())) != len(tests) {
		t.Errorf("Actions() = %v, want the %d actions of this test, sorted", Actions(), len(tests))
	}
	for action, tt := range tests {
		t.Run(action, func(t *testing.T) {
			r := rowOf(action, kindsOf(action)[0])
			r.Detail = json.RawMessage(tt.detail)
			got := Translate(r)
			want := Event{
				Version: 1, ID: "e-1", Time: time.Date(2026, 12, 16, 9, 30, 0, 0, time.UTC), Action: action, Result: "allowed",
				Outcome: tt.outcome, Operation: tt.operation, Count: tt.count, Bytes: tt.bytes,
				ActorKind: "person", ActorSubject: "sub-actor", ViaKind: "session",
				ObjectKind: r.ObjectKind, ObjectID: got.ObjectID, ObjectOwner: "sub-owner",
			}
			if tt.action != "" {
				want.Action = tt.action
			}
			if g, w := show(t, got), show(t, want); g != w {
				t.Errorf("event\n got %s\nwant %s", g, w)
			}
		})
	}
}

// Each word a writer stores, and the word an event says it with: what is
// stored about a disconnect is how revoking the tokens went, so the event
// says that and not that the disconnect failed. The words are all of the
// table's, so one added there without a case fails too.
func TestTranslateEveryOutcome(t *testing.T) {
	t.Parallel()
	tests := map[string]struct {
		key   string
		words map[string]string // stored, exported
	}{
		"connector.call": {"outcome", map[string]string{
			"ok": "ok", "tool_error": "tool_error", "denied_token": "denied_token", "denied_authz": "denied_authz",
			"denied_policy": "denied_policy", "denied_grant": "denied_grant", "denied_not_connected": "denied_not_connected",
			"not_connected": "not_connected", "upstream_error": "upstream_error", "timeout": "timeout",
			"connector_changed": "connector_changed", "proposed": "proposed",
		}},
		"app.agent_use": {"outcome", map[string]string{"sent": "sent", "ok": "ok", "no_answer": "no_answer"}},
		"slack_post.post": {"outcome", map[string]string{
			"posted": "posted", "without_files": "without_files", "refused": "refused", "changed": "changed", "unconfirmed": "unconfirmed",
		}},
		"connector.disconnect": {"revoke", map[string]string{
			"ok": "revoked", "kept": "revoke_kept", "failed": "revoke_failed", "none": "revoke_unsupported", "skipped": "revoke_skipped",
		}},
		"connector.refresh_failed": {"reason", map[string]string{
			"invalid_grant": "invalid_grant", "no_refresh_token": "no_refresh_token", "client_rejected": "client_rejected",
		}},
		"connector.unshare": {"revoke", map[string]string{
			"ok": "revoked", "kept": "revoke_kept", "failed": "revoke_failed", "none": "revoke_unsupported", "skipped": "revoke_skipped",
		}},
	}
	for _, action := range Actions() {
		tt := tests[action]
		if got, want := Outcomes(action), slices.Sorted(maps.Keys(tt.words)); !slices.Equal(got, want) {
			t.Errorf("Outcomes(%s) = %q, want the words of this test, %q", action, got, want)
		}
		for stored, want := range tt.words {
			t.Run(action+" "+stored, func(t *testing.T) {
				r := rowOf(action, kindsOf(action)[0])
				r.Detail = json.RawMessage(`{"` + tt.key + `":"` + stored + `"}`)
				e := Translate(r)
				if e.Outcome != want {
					t.Errorf("outcome = %q, want %q", e.Outcome, want)
				}
				if err := e.Validate(); err != nil {
					t.Error(err)
				}
			})
		}
	}
}

// Every way an actor, a via and an object reach an event.
func TestTranslateWhoAndWhat(t *testing.T) {
	t.Parallel()
	base := func(kind string, change func(*Row)) Row {
		r := rowOf("app.create", kind)
		r.ObjectName = "a-name"
		if change != nil {
			change(&r)
		}
		return r
	}
	type who struct{ kind, component, subject, via, token string }
	person := who{kind: "person", subject: "sub-actor", via: "session"}
	tests := []struct {
		name string
		row  Row
		who  who
		id   string
	}{
		{"a person in the browser", base("app", nil), person, "o-1"},
		{"a local account is its people.id", base("app", func(r *Row) { r.ActorSubject = "0190-people-id" }),
			who{kind: "person", subject: "0190-people-id", via: "session"}, "o-1"},
		{"a person Tapas does not know", base("app", func(r *Row) { r.ActorSubject = "" }), who{kind: "person", via: "session"}, "o-1"},
		{"a person's token", base("app", func(r *Row) { r.Via = "token:t-1" }),
			who{kind: "person", subject: "sub-actor", via: "token", token: "t-1"}, "o-1"},
		{"a token whose id is no id", base("app", func(r *Row) { r.Via = "token:my laptop" }),
			who{kind: "person", subject: "sub-actor", via: "token"}, "o-1"},
		{"a system component", base("app", func(r *Row) { r.Via, r.System, r.ActorSubject = "system", "cli", "" }),
			who{kind: "system", component: "cli", via: "system"}, "o-1"},
		{"a system component whose name is none", base("app", func(r *Row) { r.Via, r.System, r.ActorSubject = "system", "The CLI", "" }),
			who{kind: "system", via: "system"}, "o-1"},
		{"a system name on a person's row is not exported", base("app", func(r *Row) { r.System = "cli" }), person, "o-1"},
		{"a trusted agent is its app's id", base("app", func(r *Row) { r.Via, r.ActorSubject = "trusted", "app-id" }),
			who{kind: "app", subject: "app-id", via: "trusted"}, "o-1"},

		{"a person is their subject", base("person", nil), person, "sub-object"},
		{"a person Tapas does not know is nothing", base("person", func(r *Row) { r.ObjectSubject = "" }), person, ""},
		{"an account is its people.id", base("account", func(r *Row) { r.ObjectSubject = "0190-people-id" }), person, "0190-people-id"},
		{"an account with no person yet is nothing", base("account", func(r *Row) { r.ObjectSubject = "" }), person, ""},
		{"a template is its name", base("template", nil), person, "a-name"},
		{"a group is its name", base("group", func(r *Row) { r.ObjectName = "/data/science" }), person, "/data/science"},
		{"a group whose name is off the pattern is nothing", base("group", func(r *Row) { r.ObjectName = "Data Science" }), person, ""},
		{"a connector is its short name", base("connector", nil), person, "a-name"},
		// The broker records the name an agent asked for when no connector has it.
		{"a connector nobody found is nothing", base("connector", func(r *Row) { r.ObjectID = "" }), person, ""},
		{"AI settings", base("settings", func(r *Row) { r.ObjectID, r.ObjectName = "", "ai" }), person, "ai"},
		{"AI models", base("settings", func(r *Row) { r.ObjectID, r.ObjectName = "", "ai-models" }), person, "ai-models"},
		{"the agents setting", base("settings", func(r *Row) { r.ObjectID, r.ObjectName = "", "agents" }), person, "agents"},
		{"the audit export setting", base("settings", func(r *Row) { r.ObjectID, r.ObjectName = "", "audit.export" }), person, "audit.export"},
		{"the storage setting", base("storage", func(r *Row) { r.ObjectID, r.ObjectName = "", "requests" }), person, "requests"},
		{"a setting that is none of Tapas's", base("settings", func(r *Row) { r.ObjectID = "" }), person, ""},
		{"an audit event is its id", base("audit_event", func(r *Row) { r.ObjectID = "0190-event-id" }), person, "0190-event-id"},
		{"an id that is no id", base("app", func(r *Row) { r.ObjectID = "my app" }), person, ""},
		{"an id that is too long", base("app", func(r *Row) { r.ObjectID = strings.Repeat("a", 129) }), person, ""},
	}
	for _, kind := range []string{"app", "audit_event", "backup", "device", "file", "folder", "home", "job", "restore", "secret", "token", "unheard_of"} {
		tests = append(tests, struct {
			name string
			row  Row
			who  who
			id   string
		}{"a " + kind + " with no id is nothing, also when it has a name", base(kind, func(r *Row) { r.ObjectID = "" }), person, ""})
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			e := Translate(tt.row)
			if got := (who{e.ActorKind, e.ActorComponent, e.ActorSubject, e.ViaKind, e.ViaTokenID}); got != tt.who {
				t.Errorf("who and how = %+v, want %+v", got, tt.who)
			}
			if e.ObjectID != tt.id {
				t.Errorf("object.id = %q, want %q", e.ObjectID, tt.id)
			}
			if err := e.Validate(); err != nil {
				t.Error(err)
			}
		})
	}
}

// A detail is read and never trusted: what is missing, of another type or
// not one of the writer's words is left out.
func TestTranslateReadsOnlyWhatItKnows(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name, action, detail string
		want                 Event // only outcome, operation, count and bytes are compared
	}{
		{"an offered tool", "connector.call", `{"tool":"Notion.search_v2-a","tool_offered":true}`, Event{Operation: "Notion.search_v2-a"}},
		{"a tool that is not offered", "connector.call", `{"tool":"jane","outcome":"denied_authz"}`, Event{Outcome: "denied_authz"}},
		{"tool_offered false", "connector.call", `{"tool":"jane","tool_offered":false}`, Event{}},
		{"tool_offered is no boolean", "connector.call", `{"tool":"jane","tool_offered":"true"}`, Event{}},
		{"tool_offered is a number", "connector.call", `{"tool":"jane","tool_offered":1}`, Event{}},
		{"tool_offered in another case", "connector.call", `{"tool":"jane","Tool_Offered":true}`, Event{}},
		{"an offered tool off the pattern", "connector.call", `{"tool":"a tool","tool_offered":true}`, Event{}},
		{"an offered tool that is too long", "connector.call", `{"tool":"` + strings.Repeat("a", 129) + `","tool_offered":true}`, Event{}},
		{"an offered tool that is no text", "connector.call", `{"tool":{"a":1},"tool_offered":true}`, Event{}},
		{"another action names no operation", "connector.connect", `{"tool":"echo","tool_offered":true}`, Event{}},
		{"a key with no name", "app.create", `{"":"jane","tool_offered":true}`, Event{}},
		{"a number at a key with no name", "app.create", `{"":5}`, Event{}},
		{"a removed person's connections", "connector.disconnect", `{"connections":3}`, Event{Count: n(3)}},
		{"an outcome that is not the broker's", "connector.call", `{"outcome":"jane.doe"}`, Event{}},
		{"the word an event has is none a row has", "connector.disconnect", `{"revoke":"revoke_failed"}`, Event{}},
		{"another action's outcome", "connector.refresh_failed", `{"reason":"ok"}`, Event{}},
		{"an outcome that is no text", "connector.call", `{"outcome":["ok"]}`, Event{}},
		{"an action that is not known", "app.unheard_of", `{"outcome":"ok","tool":"echo","tool_offered":true,"count":1,"bytes":2}`, Event{}},
		{"a negative number", "file.read", `{"bytes":-1}`, Event{}},
		{"a fraction", "file.read", `{"bytes":1.5}`, Event{}},
		{"an exponent", "file.read", `{"bytes":1e3}`, Event{}},
		{"the largest number", "file.read", `{"bytes":9223372036854775807}`, Event{Bytes: n(9223372036854775807)}},
		{"a number too large", "file.read", `{"bytes":9223372036854775808}`, Event{}},
		{"a number as text", "file.read", `{"bytes":"12"}`, Event{}},
		{"null values", "connector.call", `{"outcome":null,"tool":null,"tool_offered":null}`, Event{}},
		{"a null number", "file.read", `{"bytes":null}`, Event{}},
		{"spaces around", "file.read", " { \"bytes\" : 12 } \n", Event{Bytes: n(12)}},
		{"null", "file.read", `null`, Event{}},
		{"an array", "file.read", `[{"bytes":1}]`, Event{}},
		{"a text", "file.read", `"bytes"`, Event{}},
		{"no detail", "file.read", ``, Event{}},
		{"an empty object", "file.read", `{}`, Event{}},
		{"cut short", "file.read", `{"bytes":12`, Event{}},
		{"two values", "file.read", `{"bytes":12}{"bytes":13}`, Event{}},
		{"not JSON", "file.read", "\x00\xff", Event{}},
		{"nested without end", "file.read", strings.Repeat(`{"bytes":`, 20000), Event{}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			r := rowOf(tt.action, kindsOf(tt.action)[0])
			r.Detail = json.RawMessage(tt.detail)
			e := Translate(r)
			got := show(t, Event{Outcome: e.Outcome, Operation: e.Operation, Count: e.Count, Bytes: e.Bytes})
			if want := show(t, tt.want); got != want {
				t.Errorf("\n got %s\nwant %s", got, want)
			}
			if err := e.Validate(); err != nil {
				t.Error(err)
			}
		})
	}
}

// Whatever a row of a known action holds, its event can be sent, unless the
// row's own id, time or via cannot be used.
func TestTranslateMakesValidEvents(t *testing.T) {
	t.Parallel()
	bad := "A name, with spaces \x00 and é"
	for _, action := range Actions() {
		for _, kind := range kindsOf(action) {
			for _, via := range []string{"session", "token:", "token:" + bad, "system", "trusted"} {
				for _, text := range []string{"", bad, strings.Repeat("a", 200)} {
					for _, detail := range []string{``, `null`, `[]`, `{"outcome":"` + strings.Repeat("a", 200) + `","bytes":-1,"tool":"a b","tool_offered":true}`} {
						r := Row{ID: "e-1", Action: action, At: time.Unix(1, 0), Via: via, ActorSubject: text, System: text,
							ObjectKind: kind, ObjectID: text, ObjectName: text, ObjectSubject: text, OwnerSubject: text, Detail: json.RawMessage(detail)}
						if err := Translate(r).Validate(); err != nil {
							t.Errorf("%s of a %s by %q: %v", action, kind, via, err)
						}
					}
				}
			}
		}
	}
	for _, tt := range []struct {
		name   string
		change func(*Row)
		rule   string
	}{
		{"no id", func(r *Row) { r.ID = "" }, "id.pattern"},
		{"an id off the pattern", func(r *Row) { r.ID = "jane doe" }, "id.pattern"},
		{"no time", func(r *Row) { r.At = time.Time{} }, "time.required"},
		{"no via", func(r *Row) { r.Via = "" }, "via.kind.value"},
		{"a via no writer uses", func(r *Row) { r.Via = "carrier pigeon" }, "via.kind.value"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			r := rowOf("app.create", "app")
			tt.change(&r)
			e := Translate(r)
			if err := e.Validate(); err == nil || err.Error() != "audit: rule "+tt.rule {
				t.Errorf("Validate() = %v, want rule %s", err, tt.rule)
			}
			if strings.Contains(show(t, e), "jane") || strings.Contains(show(t, e), "pigeon") {
				t.Error("the event holds the value that was refused")
			}
		})
	}
}

// textKeys are the keys of every detail Tapas writes whose value is text or
// a list or map of it: names people chose, an agent's text, an error.
var textKeys = []string{"agent", "calls", "changed", "claim", "client", "connectors", "error", "fields", "group", "job", "jobPolicy",
	"jobPolicyRules", "mode", "outcome", "plain", "plan", "policy", "policyRevision", "policyRules", "reason", "revoke", "run",
	"secret", "secrets", "size", "snapshot", "snapshotTime", "source", "summary", "tool", "until",
	// The numbers and the mark, as text.
	"allowTrusted", "apps", "bytes", "connections", "count", "folders", "gid", "homes", "keep", "ms", "perMinute", "removed",
	"sessions", "tokens", "tool_offered", "upstreamCalls"}

// Journey 12: nothing a person or an agent wrote reaches an event. The
// markers match every pattern of the format, so only Translate's own rules
// keep them out, never Validate's. The names the spec lets out are those of
// templates, groups and connectors (Deviations), which an admin chose.
func TestNoMarkerReachesAnEvent(t *testing.T) {
	t.Parallel()
	const marker = "marker"
	details := map[string]json.RawMessage{}
	texts, lists, objects := map[string]any{}, map[string]any{}, map[string]any{}
	for _, k := range textKeys {
		v := marker + "." + strings.ToLower(k)
		texts[k], lists[k], objects[k] = v, []string{v}, map[string]string{v: v}
	}
	for name, d := range map[string]map[string]any{"texts": texts, "lists": lists, "maps": objects} {
		b, err := json.Marshal(d)
		if err != nil {
			t.Fatal(err)
		}
		details[name] = b
	}
	details["a tool that is not offered"] = json.RawMessage(`{"tool":"marker.tool","mode":"write","outcome":"denied_authz"}`)
	details["a text alone"] = json.RawMessage(`"marker.text"`)

	for _, action := range append(Actions(), "app.unheard_of") {
		for _, kind := range allKinds {
			for _, via := range allVias {
				for name, detail := range details {
					for _, id := range []string{"", "o-1"} {
						r := Row{ID: "e-1", Action: action, At: time.Unix(1, 0), Via: via, ActorSubject: "sub-1", System: marker + ".actor",
							ObjectKind: kind, ObjectID: id, ObjectName: marker + ".object", ObjectSubject: "sub-2", OwnerSubject: "sub-3", Detail: detail}
						if via == "system" {
							r.System = "cli" // a component is a word of the code
						}
						e := Translate(r)
						if err := e.Validate(); err != nil {
							t.Fatalf("%s: %v", action, err)
						}
						if named := kind == "template" || kind == "group" || kind == "connector" && id != ""; named {
							if e.ObjectID != r.ObjectName {
								t.Fatalf("%s: the %s is %q, want its name", action, kind, e.ObjectID)
							}
							e.ObjectID = ""
						}
						if got := show(t, e); strings.Contains(got, marker) {
							t.Fatalf("%s of a %s by %s, detail %s: the event holds a marker: %s", action, kind, via, name, got)
						}
					}
				}
			}
		}
	}
}

// A gap report's rows had a kind the format refuses, and those rows wait.
func TestTranslateNamesTheKindOfAnOldGapReport(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct{ stored, name string }{
		{"gap-report", "gap_report"}, {"gap_report", "gap_report"}, {"app", "app"}, {"un-heard", ""}, {"", ""},
	} {
		t.Run(tt.stored, func(t *testing.T) {
			if got := Translate(Row{Action: "gap_report.create", ObjectKind: tt.stored}).ObjectKind; got != tt.name {
				t.Errorf("kind = %q, want %q", got, tt.name)
			}
		})
	}
}

// One table names the actions of a decided plan, both ways.
func TestActionNames(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct{ stored, name string }{
		{"ActionApplied", "plan.applied"}, {"ActionRejected", "plan.rejected"}, {"ActionFailed", "plan.failed"},
		{"app.create", "app.create"}, {"unheard.of", "unheard.of"}, {"", ""},
	} {
		t.Run(tt.stored, func(t *testing.T) {
			if got := ActionName(tt.stored); got != tt.name {
				t.Errorf("ActionName = %q, want %q", got, tt.name)
			}
			if got := StoredAction(tt.name); got != tt.stored {
				t.Errorf("StoredAction = %q, want %q", got, tt.stored)
			}
		})
	}
	names := map[string]string{}
	for _, a := range Actions() {
		name := ActionName(a)
		if other, taken := names[name]; taken {
			t.Errorf("%s and %s are both %s", other, a, name)
		}
		names[name] = a
		if !word.MatchString(name) {
			t.Errorf("the name of %s is off the format's pattern", a)
		}
	}
}
