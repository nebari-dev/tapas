package audit_test

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/nebari-dev/javo/internal/auth/token"
	"github.com/nebari-dev/javo/internal/gateway/apitest"
	"github.com/nebari-dev/javo/internal/gateway/gatewaytest"
	"github.com/nebari-dev/javo/internal/model"
	"github.com/nebari-dev/javo/internal/reasons"
	"github.com/nebari-dev/javo/internal/store"
	"github.com/nebari-dev/javo/internal/store/storetest"
)

const (
	eventsRoute = "/api/audit/events"
	adminRoute  = "/api/admin/audit"
)

var (
	ctx = context.Background()
	t0  = time.Date(2026, 12, 1, 8, 0, 0, 0, time.UTC)
)

type page struct {
	Items  []map[string]any `json:"items"`
	Next   string           `json:"next"`
	Source string           `json:"source"`
}

func (p page) ids() []string {
	ids := []string{}
	for _, it := range p.Items {
		ids = append(ids, it["id"].(string))
	}
	return ids
}

// fixture is a gateway with the page on or off, and a platform admin's
// browser session.
type fixture struct {
	*apitest.Fixture
	admin *http.Cookie
}

func newFixture(t *testing.T, on bool) fixture {
	t.Helper()
	f := apitest.New(t, apitest.Options{AuditPage: on, OIDCIssuer: apitest.TestIssuer})
	return fixture{f, f.Session(apitest.AdminID, "javo-admins")}
}

func (f fixture) append(events ...store.AuditEvent) {
	f.T.Helper()
	for _, e := range events {
		if err := f.Db.Audit().Append(ctx, e); err != nil {
			f.T.Fatal(err)
		}
	}
}

// person signs a person in with a provider, once, and answers their record.
func (f fixture) person(issuer, subject, username string, groups ...string) model.Person {
	f.T.Helper()
	p, err := f.People.Ensure(ctx, store.Claims{Issuer: issuer, Subject: subject, Username: username, Groups: groups})
	if err != nil {
		f.T.Fatal(err)
	}
	return p
}

// read asks for a page as the admin and wants it answered.
func (f fixture) read(query url.Values) page {
	f.T.Helper()
	w := f.Do(http.MethodGet, eventsRoute+"?"+query.Encode(), "", f.admin)
	if w.Code != http.StatusOK {
		f.T.Fatalf("%v: %d %s", query, w.Code, w.Body)
	}
	p := apitest.Decode[page](f.T, w)
	if p.Source != "tapas" || p.Items == nil {
		f.T.Fatalf("%v: source %q, items %v", query, p.Source, p.Items)
	}
	return p
}

func wantProblem(t *testing.T, w *httptest.ResponseRecorder, status int, code reasons.MessageCode) {
	t.Helper()
	wantProblemTitle(t, w, status, reasons.Msg(code))
}

func wantProblemTitle(t *testing.T, w *httptest.ResponseRecorder, status int, title string) {
	t.Helper()
	if w.Code != status {
		t.Fatalf("status %d %s, want %d", w.Code, w.Body, status)
	}
	if got := apitest.Decode[apitest.Problem](t, w).Title; got != title {
		t.Fatalf("title %q, want %q", got, title)
	}
}

// Whoever asks, and with whatever token, the route lets in exactly the
// callers GET /api/admin/audit lets in; and with the page off it answers
// every signed-in caller that the page is off.
func TestAuditEventsAdmitWhoTheAdminAuditLogAdmits(t *testing.T) {
	t.Parallel()
	coder := apitest.CodingAgentTemplate()
	agent := apitest.AgentTemplate()
	backup := gatewaytest.Template(model.BackupTemplate, "custom")
	backup.Spec.APIToken = true
	nightly := gatewaytest.Template("nightly", "custom")
	nightly.Spec.APIToken = true

	type caller struct {
		name  string
		code  int  // what GET /api/admin/audit answers
		allow bool // reads events
		// as makes the caller and answers how it asks for path.
		as func(t *testing.T, f fixture, carol model.Person) func(path string) *httptest.ResponseRecorder
	}
	session := func(groups ...string) func(*testing.T, fixture, model.Person) func(string) *httptest.ResponseRecorder {
		return func(_ *testing.T, f fixture, carol model.Person) func(string) *httptest.ResponseRecorder {
			c := f.Session(carol.Name, groups...)
			return func(path string) *httptest.ResponseRecorder { return f.Do(http.MethodGet, path, "", c) }
		}
	}
	bearer := func(f fixture, text string) func(string) *httptest.ResponseRecorder {
		return func(path string) *httptest.ResponseRecorder { return f.Bearer(http.MethodGet, path, "", text, nil) }
	}
	mint := func(t *testing.T, f fixture, tok token.Token) string {
		t.Helper()
		text, _, err := f.Tokens.Create(ctx, model.Actor{System: model.SystemController}, tok)
		if err != nil {
			t.Fatal(err)
		}
		return text
	}
	personal := func(scope token.Scope) func(*testing.T, fixture, model.Person) func(string) *httptest.ResponseRecorder {
		return func(t *testing.T, f fixture, carol model.Person) func(string) *httptest.ResponseRecorder {
			return bearer(f, mint(t, f, token.Token{Name: "laptop", Owner: carol.Name, Scope: scope}))
		}
	}
	app := func(tpl string, trusted bool) func(*testing.T, fixture, model.Person) func(string) *httptest.ResponseRecorder {
		return func(t *testing.T, f fixture, carol model.Person) func(string) *httptest.ResponseRecorder {
			a := gatewaytest.Workspace("lab", carol.Name, "Lab")
			a.Template = tpl
			gatewaytest.Seed(t, f.Db, []any{a})
			if trusted {
				w := f.Do(http.MethodPut, "/api/workspaces/lab/trust", `{"trusted":true,"hours":8}`, f.Session(carol.Name, "javo-admins"))
				if w.Code != http.StatusOK {
					t.Fatalf("trust: %d %s", w.Code, w.Body)
				}
			}
			return bearer(f, f.AppToken(f.GetWorkspace(carol.Name, "lab"), token.ScopeReadWrite))
		}
	}
	job := func(tpl *model.Template, scope token.Scope) func(*testing.T, fixture, model.Person) func(string) *httptest.ResponseRecorder {
		return func(t *testing.T, f fixture, carol model.Person) func(string) *httptest.ResponseRecorder {
			extras := store.JobExtras{}
			if scope == token.ScopeConnectors {
				extras.Connectors = &model.JobConnectors{
					Calls: []model.JobConnectorCall{{Tool: "fake__echo", ConnectorID: "c1", ConnectorURL: "https://fake.example.com", Mode: "read"}},
					Plan:  "p1", ApprovedBy: carol.Name, ApprovedAt: time.Now(), OwnerEmail: "carol@example.com",
				}
			}
			j, err := f.Db.Jobs().CreateWith(ctx, model.Actor{Person: carol.Name}, &model.Job{
				Namespace: gatewaytest.Namespace, Name: "run", Owner: carol.Name,
				Spec: model.JobSpec{DisplayName: "run", Template: tpl.Name, Engine: "command", Command: []string{"true"}},
			}, extras)
			if err != nil {
				t.Fatal(err)
			}
			return bearer(f, mint(t, f, token.Token{Name: "job run", Owner: carol.Name, Scope: scope, Job: j.ID}))
		}
	}
	for _, tc := range []caller{
		{"an admin's session", http.StatusOK, true, session("javo-admins")},
		{"a member's session", http.StatusForbidden, false, session()},
		{"an admin's admin token", http.StatusOK, true, personal(token.ScopeAdmin)},
		{"an admin's read-write token", http.StatusForbidden, false, personal(token.ScopeReadWrite)},
		{"an admin's propose token", http.StatusForbidden, false, personal(token.ScopePropose)},
		{"an admin's read token", http.StatusForbidden, false, personal(token.ScopeRead)},
		{"the token of an admin's app", http.StatusForbidden, false, app(agent.Name, false)},
		{"the token of an admin's coding agent", http.StatusForbidden, false, app(coder.Name, false)},
		{"the token of an admin's trusted agent", http.StatusForbidden, false, app(coder.Name, true)},
		{"the token of an admin's job", http.StatusForbidden, false, job(nightly, token.ScopeReadWrite)},
		{"the backup job's token", http.StatusForbidden, false, job(backup, token.ScopeReadWrite)},
		{
			"an admin token whose owner became a member", http.StatusForbidden, false,
			func(t *testing.T, f fixture, carol model.Person) func(string) *httptest.ResponseRecorder {
				ask := personal(token.ScopeAdmin)(t, f, carol)
				if err := f.People.Reconfirm(ctx, carol.Name, nil, nil); err != nil {
					t.Fatal(err)
				}
				return ask
			},
		},
		{
			"an admin token a day after its owner's groups were confirmed", http.StatusForbidden, false,
			func(t *testing.T, f fixture, carol model.Person) func(string) *httptest.ResponseRecorder {
				ask := personal(token.ScopeAdmin)(t, f, carol)
				f.lastLogin(carol.Name, time.Now().Add(-25*time.Hour))
				return ask
			},
		},
		{"nobody", http.StatusUnauthorized, false, func(_ *testing.T, f fixture, _ model.Person) func(string) *httptest.ResponseRecorder {
			return func(path string) *httptest.ResponseRecorder { return f.Do(http.MethodGet, path, "", nil) }
		}},
		{
			"an admin token whose owner the provider removed", http.StatusUnauthorized, false,
			func(t *testing.T, f fixture, carol model.Person) func(string) *httptest.ResponseRecorder {
				ask := personal(token.ScopeAdmin)(t, f, carol)
				if err := f.People.Revoked(ctx, carol.Name); err != nil {
					t.Fatal(err)
				}
				return ask
			},
		},
		{
			"a revoked admin token", http.StatusUnauthorized, false,
			func(t *testing.T, f fixture, carol model.Person) func(string) *httptest.ResponseRecorder {
				text, tok, err := f.Tokens.Create(ctx, model.Actor{Person: carol.Name}, token.Token{Name: "old", Owner: carol.Name, Scope: token.ScopeAdmin})
				if err != nil {
					t.Fatal(err)
				}
				if _, err := f.Tokens.Revoke(ctx, model.Actor{Person: carol.Name}, carol.Name, tok.ID); err != nil {
					t.Fatal(err)
				}
				return bearer(f, text)
			},
		},
		// Refused under /api/ before any route is reached.
		{"the connectors token of an admin's job", http.StatusForbidden, false, job(nightly, token.ScopeConnectors)},
	} {
		for _, on := range []bool{true, false} {
			name := "page on/" + tc.name
			if !on {
				name = "page off/" + tc.name
			}
			t.Run(name, func(t *testing.T) {
				t.Parallel()
				f := fixture{Fixture: apitest.New(t, apitest.Options{AuditPage: on, OIDCIssuer: apitest.TestIssuer}, coder, agent, backup, nightly)}
				ask := tc.as(t, f, f.person(apitest.TestIssuer, "sub-carol", "carol", "javo-admins"))
				admin := ask(adminRoute)
				if admin.Code != tc.code {
					t.Fatalf("%s: %d %s, want %d", adminRoute, admin.Code, admin.Body, tc.code)
				}
				reachesRoute := tc.code != http.StatusUnauthorized && !strings.HasPrefix(tc.name, "the connectors token")
				// A bad query is refused no differently, so it tells nothing.
				for _, query := range []string{"", "?scope=tapas", "?scope=platform", "?scope=other&limit=x&cursor=!&from=x"} {
					w := ask(eventsRoute + query)
					switch {
					case !reachesRoute:
						if w.Code != admin.Code || w.Body.String() != admin.Body.String() {
							t.Errorf("%q: %d %s, want the answer of %s: %d %s", query, w.Code, w.Body, adminRoute, admin.Code, admin.Body)
						}
					case !on:
						wantProblem(t, w, http.StatusNotFound, reasons.MsgAuditPageOff)
					case !tc.allow || query == "?scope=platform":
						wantProblem(t, w, http.StatusForbidden, reasons.MsgAuditNotAllowed)
					case strings.Contains(query, "other"):
						if w.Code != http.StatusUnprocessableEntity {
							t.Errorf("%q: %d %s, want 422", query, w.Code, w.Body)
						}
					default:
						if w.Code != http.StatusOK || apitest.Decode[page](t, w).Source != "tapas" {
							t.Errorf("%q: %d %s, want a page of source tapas", query, w.Code, w.Body)
						}
					}
				}
			})
		}
	}
}

func TestAuditInfoSaysWhetherThePageIsOn(t *testing.T) {
	t.Parallel()
	for name, on := range map[string]bool{"page on": true, "page off": false} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newFixture(t, on)
			w := f.Do(http.MethodGet, "/api/info", "", f.Session(apitest.AliceID))
			got := apitest.Decode[map[string]any](t, w)
			if v, ok := got["audit"].(bool); !ok || v != on {
				t.Errorf("info = %v, want audit %v", got, on)
			}
		})
	}
}

func (f fixture) lastLogin(name string, at time.Time) {
	f.T.Helper()
	storetest.Exec(f.T, f.Db, "UPDATE people SET last_login_at = ? WHERE name = ?", at.UnixMilli(), name)
}

// Every form the actor and via of a row take, and what is never shown.
func TestAuditEventItemsShowTheRow(t *testing.T) {
	t.Parallel()
	f := newFixture(t, true)
	const secret = "MARKER"
	alice := f.person(apitest.TestIssuer, "sub-alice", "alice")
	local := f.person(model.LocalIssuer, "dora", "dora")
	app := gatewaytest.Workspace("lab", alice.Name, "Lab")
	gatewaytest.Seed(t, f.Db, []any{app})
	appID := f.GetWorkspace(alice.Name, "lab").ID
	who := func(a model.Actor) store.AuditEvent {
		actor, via := store.ActorStrings(a)
		return store.AuditEvent{Actor: actor, Via: via, Action: "app.create", ObjectKind: "app", ObjectID: "a1", ObjectName: "lab", Allowed: true}
	}
	with := func(e store.AuditEvent, change func(*store.AuditEvent)) store.AuditEvent { change(&e); return e }
	type m = map[string]any
	object := m{"kind": "app", "id": "a1", "name": "lab"}
	aliceActor := m{"kind": "person", "name": alice.Name, "subject": "sub-alice"}
	for i, tc := range []struct {
		name  string
		event store.AuditEvent
		want  m
	}{
		{"a person in the browser", who(model.Actor{Person: alice.Name}),
			m{"result": "allowed", "actor": aliceActor, "via": m{"kind": "session"}, "object": object}},
		{"a person's token", who(model.Actor{Person: alice.Name, Token: "tok1"}),
			m{"result": "allowed", "actor": aliceActor, "via": m{"kind": "token", "tokenId": "tok1"}, "object": object}},
		{"a coding agent that is not trusted", who(model.Actor{Person: alice.Name, Token: "tok1", Agent: "pi"}),
			m{"result": "allowed", "actor": aliceActor, "via": m{"kind": "token", "tokenId": "tok1"}, "object": object}},
		{"a trusted agent", who(model.Actor{Person: alice.Name, Token: "tok1", App: "pi-1234"}),
			m{"result": "allowed", "actor": m{"kind": "app", "name": "pi-1234"}, "via": m{"kind": "trusted"}, "object": object}},
		{"the controller", who(model.Actor{System: model.SystemController}),
			m{"result": "allowed", "actor": m{"kind": "system", "component": "controller"}, "via": m{"kind": "system"}, "object": object}},
		{"the gateway", who(model.Actor{System: model.SystemGateway}),
			m{"result": "allowed", "actor": m{"kind": "system", "component": "gateway"}, "via": m{"kind": "system"}, "object": object}},
		{"the command line", who(model.Actor{System: model.SystemCLI}),
			m{"result": "allowed", "actor": m{"kind": "system", "component": "cli"}, "via": m{"kind": "system"}, "object": object}},
		{"a system name without the prefix", who(model.Actor{System: "test"}),
			m{"result": "allowed", "actor": m{"kind": "system", "component": "test"}, "via": m{"kind": "system"}, "object": object}},
		{"a local account has its id as subject, never its username", who(model.Actor{Person: local.Name}),
			m{"result": "allowed", "actor": m{"kind": "person", "name": local.Name, "subject": local.ID}, "via": m{"kind": "session"}, "object": object}},
		{"a person Tapas does not know", who(model.Actor{Person: "gone-00000000"}),
			m{"result": "allowed", "actor": m{"kind": "person", "name": "gone-00000000"}, "via": m{"kind": "session"}, "object": object}},
		{"a via no writer uses", with(who(model.Actor{Person: alice.Name}), func(e *store.AuditEvent) { e.Via = "carrier pigeon" }),
			m{"result": "allowed", "actor": aliceActor, "via": m{}, "object": object}},
		{"a refusal with detail", with(who(model.Actor{Person: alice.Name}), func(e *store.AuditEvent) {
			e.Allowed, e.Detail = false, []byte(`{"error":"`+secret+`"}`)
		}), m{"result": "refused", "actor": aliceActor, "via": m{"kind": "session"}, "object": object}},
		{"someone else's object", with(who(model.Actor{Person: alice.Name}), func(e *store.AuditEvent) { e.ObjectOwner = local.Name }),
			m{"result": "allowed", "actor": aliceActor, "via": m{"kind": "session"},
				"object": m{"kind": "app", "id": "a1", "name": "lab", "ownerName": local.Name, "ownerSubject": local.ID}}},
		{"a row with an id and no name gets the name there is now", with(who(model.Actor{Person: alice.Name}), func(e *store.AuditEvent) {
			e.ObjectID, e.ObjectName = appID, ""
		}), m{"result": "allowed", "actor": aliceActor, "via": m{"kind": "session"}, "object": m{"kind": "app", "id": appID, "name": "lab"}}},
		{"an old file row with a path", with(who(model.Actor{Person: alice.Name}), func(e *store.AuditEvent) {
			e.Action, e.ObjectKind, e.ObjectID, e.ObjectName, e.ObjectOwner = "file.read", "file", "", "private/"+secret+".md", alice.Name
		}), m{"action": "file.read", "result": "allowed", "actor": aliceActor, "via": m{"kind": "session"},
			"object": m{"kind": "file", "ownerName": alice.Name, "ownerSubject": "sub-alice"}}},
		{"a file a trusted agent read has no person as its owner", with(who(model.Actor{Person: alice.Name, App: "pi-1234"}), func(e *store.AuditEvent) {
			e.Action, e.ObjectKind, e.ObjectID, e.ObjectName, e.ObjectOwner = "file.read", "file", "", "", e.Actor
		}), m{"action": "file.read", "result": "allowed", "actor": m{"kind": "app", "name": "pi-1234"}, "via": m{"kind": "trusted"},
			"object": m{"kind": "file"}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e, want := tc.event, tc.want
			e.ID, e.At = fmt.Sprintf("e%02d", i), t0.Add(time.Duration(i)*time.Second)
			f.append(e)
			w := f.Do(http.MethodGet, eventsRoute+"?limit=1&to="+url.QueryEscape(e.At.Add(time.Second).Format(time.RFC3339)), "", f.admin)
			if w.Code != http.StatusOK {
				t.Fatalf("%d %s", w.Code, w.Body)
			}
			if strings.Contains(w.Body.String(), secret) {
				t.Errorf("the answer holds the marker: %s", w.Body)
			}
			want["id"], want["at"], want["app"] = e.ID, e.At.Format(time.RFC3339), "tapas"
			if want["action"] == nil {
				want["action"] = e.Action
			}
			if got := apitest.Decode[page](t, w).Items; len(got) != 1 || !reflect.DeepEqual(got[0], want) {
				t.Errorf("items = %v\nwant [%v]", got, want)
			}
		})
	}
}

func TestAuditEventFilters(t *testing.T) {
	t.Parallel()
	f := newFixture(t, true)
	alice := f.person(apitest.TestIssuer, "sub-alice", "alice")
	local := f.person(model.LocalIssuer, "dora", "dora")
	other := f.person("https://elsewhere.example.com", "sub-else", "else")
	row := func(i int, actor, via, action, kind, id string, allowed bool) store.AuditEvent {
		return store.AuditEvent{ID: fmt.Sprintf("e%d", i), At: t0.Add(time.Duration(i) * time.Second), Actor: actor, Via: via,
			Action: action, ObjectKind: kind, ObjectID: id, Allowed: allowed}
	}
	f.append(
		row(1, alice.Name, "session", "app.create", "app", "a1", true),
		row(2, alice.Name, "token:tok1", "connector.call", "connector", "c1", false),
		row(3, local.Name, "session", "app.create", "app", "a2", true),
		row(4, "system:cli", "system", "app.delete", "app", "a1", true),
		row(5, other.Name, "session", "app.create", "job", "a1", true),
	)
	// People signing in wrote rows of their own, later than these.
	window := "from=2026-12-01T08:00:00Z&to=2026-12-01T08:01:00Z&"
	all := []string{"e5", "e4", "e3", "e2", "e1"}
	for _, tc := range []struct {
		name, query string
		want        []string
	}{
		{"none", "", all},
		{"empty values are no filter", "scope=&app=&action=&person=&subject=&objectKind=&objectId=&result=&cursor=", all},
		{"scope tapas", "scope=tapas", all},
		{"app tapas", "app=tapas", all},
		{"another app", "app=keycloak", []string{}},
		{"action", "action=app.create", []string{"e5", "e3", "e1"}},
		{"person", "person=" + alice.Name, []string{"e2", "e1"}},
		{"a person with no events", "person=nobody-00000000", []string{}},
		{"subject", "subject=sub-alice", []string{"e2", "e1"}},
		{"a local account's id as subject", "subject=" + local.ID, []string{"e3"}},
		{"a local account's username is no subject", "subject=dora", []string{}},
		{"the id of a person who is no local account is no subject", "subject=" + alice.ID, []string{}},
		{"an unknown subject", "subject=sub-nobody", []string{}},
		{"person and their subject", "person=" + alice.Name + "&subject=sub-alice", []string{"e2", "e1"}},
		{"person and someone else's subject", "person=" + alice.Name + "&subject=" + local.ID, []string{}},
		{"object kind", "objectKind=job", []string{"e5"}},
		{"object id", "objectId=a1", []string{"e5", "e4", "e1"}},
		{"allowed", "result=allowed", []string{"e5", "e4", "e3", "e1"}},
		{"refused", "result=refused", []string{"e2"}},
		{"several", "action=app.create&objectKind=app&objectId=a1&person=" + alice.Name, []string{"e1"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			q, err := url.ParseQuery(window + tc.query)
			if err != nil {
				t.Fatal(err)
			}
			if got := f.read(q); !slices.Equal(got.ids(), tc.want) || got.Next != "" {
				t.Errorf("ids %v next %q, want %v and none", got.ids(), got.Next, tc.want)
			}
		})
	}
	for _, tc := range []struct {
		name, from, to string
		want           []string
	}{
		{"from is inclusive and to exclusive", "2026-12-01T08:00:02Z", "2026-12-01T08:00:04Z", []string{"e3", "e2"}},
		{"another time zone", "2026-12-01T10:00:02+02:00", "2026-12-01T10:00:04+02:00", []string{"e3", "e2"}},
		{"from is to", "2026-12-01T08:00:02Z", "2026-12-01T08:00:02Z", []string{}},
		{"to before every event", "", "0001-01-01T00:00:00Z", []string{}},
		{"both before 1970", "1968-01-01T00:00:00Z", "1969-06-01T00:00:00Z", []string{}},
		{"from before every event", "0001-01-01T00:00:00Z", "2026-12-01T08:00:03Z", []string{"e2", "e1"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := f.read(url.Values{"from": {tc.from}, "to": {tc.to}}); !slices.Equal(got.ids(), tc.want) {
				t.Errorf("ids %v, want %v", got.ids(), tc.want)
			}
		})
	}
}

// Paging from the newest reaches the oldest, with none skipped or repeated,
// also where a page ends among events of one millisecond.
func TestAuditEventPagesReachTheOldest(t *testing.T) {
	t.Parallel()
	f := newFixture(t, true)
	const n = 450
	want := make([]string, n)
	for i := range n { // i counts from the newest
		second := n - i
		for _, first := range []int{47, 147, 198} { // five events from here share a millisecond
			if i >= first && i < first+5 {
				second = n - first
			}
		}
		at := t0.Add(time.Duration(second) * time.Second)
		want[i] = fmt.Sprintf("e%03d", n-i)
		f.append(store.AuditEvent{ID: want[i], At: at, Actor: "alice", Via: "session", Action: []string{"app.create", "app.stop"}[i%2], ObjectKind: "app"})
	}
	every := func(int) bool { return true }
	for _, tc := range []struct {
		name  string
		query url.Values
		first int
		match func(i int) bool
	}{
		{"the default is 50", url.Values{}, 50, every},
		{"200 a page", url.Values{"limit": {"200"}}, 200, every},
		{"1 a page with a filter", url.Values{"limit": {"1"}, "to": {t0.Add(9 * time.Second).Format(time.RFC3339)}}, 1, func(i int) bool { return n-i < 9 }},
		{"pages that end exactly at the oldest", url.Values{"limit": {"150"}}, 150, every},
		{"a filter", url.Values{"limit": {"50"}, "action": {"app.stop"}}, 50, func(i int) bool { return i%2 == 1 }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var ids, wanted []string
			for i, id := range want {
				if tc.match(i) {
					wanted = append(wanted, id)
				}
			}
			// Rows the fixture's own start wrote are newer than these.
			q := url.Values{"to": {t0.Add(time.Hour).Format(time.RFC3339)}}
			for k, v := range tc.query {
				q[k] = v
			}
			for range 1000 {
				p := f.read(q)
				if len(ids) == 0 && len(p.Items) != tc.first {
					t.Fatalf("the first page has %d items, want %d", len(p.Items), tc.first)
				}
				if len(p.Items) == 0 {
					t.Fatal("next led to an empty page")
				}
				ids = append(ids, p.ids()...)
				if p.Next == "" {
					break
				}
				q.Set("cursor", p.Next)
			}
			if !slices.Equal(ids, wanted) {
				t.Errorf("paging returned %d ids %v\nwant %d ids %v", len(ids), ids, len(wanted), wanted)
			}
		})
	}
}

// Not parallel: it captures the default logger.
func TestAuditEventsRefuseABadQueryWithoutRepeatingIt(t *testing.T) {
	var logs bytes.Buffer
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
	t.Cleanup(func() { slog.SetDefault(old) })
	f := newFixture(t, true)
	const marker = "MARKER"
	b64 := func(s string) string { return base64.RawURLEncoding.EncodeToString([]byte(s)) }
	type bad struct {
		name  string
		query url.Values
		code  reasons.MessageCode
	}
	cases := []bad{
		{"from after to", url.Values{"from": {"2026-12-02T00:00:00Z"}, "to": {"2026-12-01T00:00:00Z"}}, reasons.MsgAuditRangeInvalid},
		{"from after to, both before 1970", url.Values{"from": {"1969-06-01T00:00:00Z"}, "to": {"1968-01-01T00:00:00Z"}}, reasons.MsgAuditRangeInvalid},
		{"from is no time", url.Values{"from": {marker}}, reasons.MsgInvalidRequest},
		{"to is no time", url.Values{"to": {marker}}, reasons.MsgInvalidRequest},
		{"limit 0", url.Values{"limit": {"0"}}, reasons.MsgInvalidRequest},
		{"limit 201", url.Values{"limit": {"201"}}, reasons.MsgInvalidRequest},
		{"limit is no number", url.Values{"limit": {marker}}, reasons.MsgInvalidRequest},
		{"result", url.Values{"result": {marker}}, reasons.MsgInvalidRequest},
		{"scope", url.Values{"scope": {marker}}, reasons.MsgInvalidRequest},
	}
	for name, c := range map[string]string{
		"not base64":             marker + "!",
		"standard base64":        base64.StdEncoding.EncodeToString([]byte("1.????>>>>")),
		"padded":                 b64("1.e1") + "==",
		"a newline inside":       b64("1.e1")[:3] + "\n" + b64("1.e1")[3:],
		"loose trailing bits":    b64("1.e1")[:5] + "R",
		"empty parts":            b64("."),
		"no id":                  b64("1764576000000."),
		"no separator":           b64("1764576000000"),
		"no time":                b64(".e1"),
		"a time that is no time": b64(marker + ".e1"),
		"a signed time":          b64("+1.e1"),
		"a negative time":        b64("-1.e1"),
		"leading zeros":          b64("01.e1"),
		"a time past year 9999":  b64("253402300800000.e1"),
		"a time past int64":      b64("99999999999999999999.e1"),
		"trailing data":          b64("1.e1\n" + marker),
		"a NUL in the id":        b64("1.e1\x00"),
		"bad UTF-8 in the id":    b64("1.\xff"),
		"an endless id":          b64("1." + strings.Repeat("e", 129)),
	} {
		cases = append(cases, bad{"cursor: " + name, url.Values{"cursor": {c}}, reasons.MsgAuditCursorInvalid})
	}
	for _, filter := range []string{"app", "action", "person", "subject", "objectKind", "objectId"} {
		for name, v := range map[string]string{
			"a quote": marker + `"`, "a backtick": marker + "`", "a brace": marker + "{", "a pipe": marker + "|", "a newline": marker + "\n",
			"a space": marker + " ", "a NUL": marker + "\x00", "bad UTF-8": marker + "\xff", "too long": strings.Repeat("a", 129),
		} {
			cases = append(cases, bad{filter + " with " + name, url.Values{filter: {v}}, reasons.MsgAuditFilterInvalid})
		}
	}
	cases = append(cases,
		bad{"person that names a system actor", url.Values{"person": {"system:cli"}}, reasons.MsgAuditFilterInvalid},
		bad{"a bad filter beside another app", url.Values{"app": {"keycloak"}, "action": {"{"}}, reasons.MsgAuditFilterInvalid},
		bad{"a bad cursor beside an unknown subject", url.Values{"subject": {"sub-nobody"}, "cursor": {"!"}}, reasons.MsgAuditCursorInvalid},
	)
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			logs.Reset()
			w := f.Do(http.MethodGet, eventsRoute+"?"+tc.query.Encode(), "", f.admin)
			if w.Code != http.StatusUnprocessableEntity {
				t.Fatalf("%d %s, want 422", w.Code, w.Body)
			}
			want := reasons.Msg(tc.code)
			if tc.code == reasons.MsgAuditFilterInvalid {
				name, _, _ := strings.Cut(tc.name, " ")
				if name == "a" {
					name = "action"
				}
				want = reasons.Msg(tc.code, name)
			}
			if got := apitest.Decode[apitest.Problem](t, w).Title; got != want {
				t.Errorf("title %q, want %q", got, want)
			}
			if strings.Contains(w.Body.String()+logs.String(), marker) {
				t.Errorf("the value is repeated\nanswer: %s\nlogs: %s", w.Body, logs.String())
			}
		})
	}
}

// The answer of the route that was there before is the same with the page
// on and off.
func TestAuditPageLeavesTheAdminAuditLogAsItWas(t *testing.T) {
	t.Parallel()
	for name, on := range map[string]bool{"page on": true, "page off": false} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newFixture(t, on)
			f.append(store.AuditEvent{ID: "e1", At: time.Now().Add(time.Hour).UTC().Truncate(time.Second), Actor: "alice", Via: "token:tok1", Action: "app.create", ObjectKind: "app",
				ObjectName: "lab", ObjectID: "a1", ObjectNamespace: "ns", ObjectOwner: "alice", Allowed: true, Detail: json.RawMessage(`{"k":1}`)})
			w := f.Do(http.MethodGet, adminRoute+"?limit=1", "", f.admin)
			got := apitest.Decode[page](t, w).Items
			if len(got) != 1 {
				t.Fatalf("%d %s", w.Code, w.Body)
			}
			delete(got[0], "at")
			want := map[string]any{"id": "e1", "actor": "alice", "via": "token:tok1", "action": "app.create", "objectKind": "app",
				"objectName": "lab", "objectId": "a1", "objectNamespace": "ns", "objectOwner": "alice", "allowed": true, "detail": map[string]any{"k": 1.0}}
			if !reflect.DeepEqual(got[0], want) {
				t.Errorf("item %v, want %v", got[0], want)
			}
		})
	}
}

// What a row's detail gives an item: how it ended, the tool of a connector
// call, and a number. The rest of the detail is never shown, nor the name
// of a tool the connector does not offer.
func TestAuditEventItemsShowWhatTheFormatTakesFromADetail(t *testing.T) {
	t.Parallel()
	f := newFixture(t, true)
	keys := []string{"outcome", "operation", "count", "bytes"}
	for i, tc := range []struct {
		name, action, kind, detail string
		want                       map[string]any
	}{
		{"a call of an offered tool", "connector.call", "connector",
			`{"tool":"notion-search","tool_offered":true,"mode":"read","outcome":"ok","client":"MARKER","policy":"allow","ms":412}`,
			map[string]any{"outcome": "ok", "operation": "notion-search"}},
		{"a call of a name the connector does not offer", "connector.call", "connector",
			`{"tool":"MARKER","mode":"write","outcome":"denied_authz","client":"claude-code","policy":"","ms":4}`,
			map[string]any{"outcome": "denied_authz"}},
		{"a call from before rows said whether a tool is offered", "connector.call", "connector",
			`{"tool":"MARKER","mode":"read","outcome":"ok"}`, map[string]any{"outcome": "ok"}},
		{"a file", "file.read", "file", `{"bytes":512}`, map[string]any{"bytes": 512.0}},
		{"an empty file", "file.save", "file", `{"bytes":0}`, map[string]any{"bytes": 0.0}},
		{"a number of things", "secret.delete_all", "secret", `{"count":3}`, map[string]any{"count": 3.0}},
		{"a failed plan", "ActionFailed", "app", `{"error":"MARKER","summary":"MARKER"}`, map[string]any{}},
		{"an action with nothing more to say", "app.create", "app", `{"outcome":"ok","count":1}`, map[string]any{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			at := t0.Add(time.Duration(i) * time.Second)
			f.append(store.AuditEvent{ID: fmt.Sprintf("d%d", i), At: at, Actor: "alice", Via: "session", Action: tc.action,
				ObjectKind: tc.kind, Allowed: true, Detail: json.RawMessage(tc.detail)})
			items := f.read(url.Values{"limit": {"1"}, "to": {at.Add(time.Second).Format(time.RFC3339)}}).Items
			if len(items) != 1 {
				t.Fatalf("items %v, want one", items)
			}
			got := map[string]any{}
			for _, k := range keys {
				if v, ok := items[0][k]; ok {
					got[k] = v
				}
			}
			if !reflect.DeepEqual(got, tc.want) {
				t.Errorf("got %v, want %v", got, tc.want)
			}
			if strings.Contains(fmt.Sprint(items[0]), "MARKER") {
				t.Errorf("the item shows the rest of the detail: %v", items[0])
			}
		})
	}
}

// A decided plan has the format's name for its action, in an item and in
// the filter; its row, and what GET /api/admin/audit answers, keep the name
// it was stored with, which the filter refuses.
func TestAuditEventsFilterByTheActionOfADecidedPlan(t *testing.T) {
	t.Parallel()
	f := newFixture(t, true)
	plans := []struct{ stored, name string }{
		{"ActionApplied", "plan.applied"}, {"ActionRejected", "plan.rejected"}, {"ActionFailed", "plan.failed"},
	}
	for _, p := range plans {
		f.append(store.AuditEvent{ID: "row-" + p.stored, At: t0, Actor: "alice", Via: "session", Action: p.stored, ObjectKind: "plan", Allowed: true})
	}
	for _, p := range plans {
		t.Run(p.name, func(t *testing.T) {
			got := f.read(url.Values{"action": {p.name}})
			if !slices.Equal(got.ids(), []string{"row-" + p.stored}) || got.Items[0]["action"] != p.name {
				t.Errorf("items %v, want the row of %s, named %s", got.Items, p.stored, p.name)
			}
			wantProblemTitle(t, f.Do(http.MethodGet, eventsRoute+"?action="+p.stored, "", f.admin),
				http.StatusUnprocessableEntity, reasons.Msg(reasons.MsgAuditFilterInvalid, "action"))
		})
	}
	stored := []string{}
	for _, it := range apitest.Decode[page](t, f.Do(http.MethodGet, adminRoute+"?limit=1000", "", f.admin)).Items {
		if it["objectKind"] == "plan" {
			stored = append(stored, it["action"].(string))
		}
	}
	slices.Sort(stored)
	if want := []string{"ActionApplied", "ActionFailed", "ActionRejected"}; !slices.Equal(stored, want) {
		t.Errorf("the admin audit log has %v, want %v", stored, want)
	}
}

// A query huma would read in part must not answer as if a filter in it had
// not been given; and it is refused only to someone who may read the events.
func TestAuditEventsRefuseAQueryThatCannotBeReadWhole(t *testing.T) {
	t.Parallel()
	const marker = "MARKER"
	queries := map[string]string{
		"a semicolon":            "person=" + marker + ";action=app.create",
		"a semicolon at the end": "person=" + marker + ";",
		"a broken name":          "perso%6=" + marker,
		"a broken unknown name":  "%zz=" + marker,
		"a name with no value":   "action=app.create&person",
		"scope broken":           "scope=%zz",
		"scope repeated":         "scope=tapas&scope=platform",
		"repeated, encoded once": "person=" + marker + "&%70erson=alice",
	}
	for name, good := range map[string]string{
		"app": "tapas", "action": "app.create", "person": marker, "subject": marker, "objectKind": "app", "objectId": marker,
		"result": "allowed", "from": "2026-12-01T08:00:00Z", "to": "2026-12-01T08:00:00Z", "limit": "5",
		"cursor": base64.RawURLEncoding.EncodeToString([]byte("1.e1")),
	} {
		queries[name+" broken"] = name + "=%zz"
		queries[name+" broken at its end"] = name + "=" + good + "%"
		queries[name+" repeated"] = name + "=" + good + "&limit=5&" + name + "=" + good
		queries[name+" repeated, first empty"] = name + "=&" + name + "=" + good
	}
	on, off := newFixture(t, true), newFixture(t, false)
	member := on.Session(apitest.AliceID)
	for name, query := range queries {
		t.Run(name, func(t *testing.T) {
			w := on.Do(http.MethodGet, eventsRoute+"?"+query, "", on.admin)
			wantProblem(t, w, http.StatusUnprocessableEntity, reasons.MsgAuditQueryInvalid)
			if strings.Contains(w.Body.String(), marker) {
				t.Errorf("the value is repeated: %s", w.Body)
			}
			wantProblem(t, on.Do(http.MethodGet, eventsRoute+"?"+query, "", member), http.StatusForbidden, reasons.MsgAuditNotAllowed)
			wantProblem(t, off.Do(http.MethodGet, eventsRoute+"?"+query, "", off.admin), http.StatusNotFound, reasons.MsgAuditPageOff)
		})
	}
}

// "This person did nothing" is never the answer to a failed lookup.
func TestAuditEventsFailWhenTheSubjectCannotBeLookedUp(t *testing.T) {
	t.Parallel()
	f := newFixture(t, true)
	f.person(apitest.TestIssuer, "sub-alice", "alice")
	f.People.FailBySubject.Store(true)
	wantProblem(t, f.Do(http.MethodGet, eventsRoute+"?subject=sub-alice", "", f.admin), http.StatusInternalServerError, reasons.MsgServerError)
}

// A subject is shown only with the issuer the subject filter searches: a
// short one of another issuer could be somebody else's here.
func TestAuditEventSubjectsAreOfTheConfiguredIssuer(t *testing.T) {
	t.Parallel()
	const elsewhere = "https://elsewhere.example.com"
	for _, tc := range []struct {
		name   string
		issuer string // the person's
		linked string // the issuer of a second subject, "" for none
		want   any
	}{
		{"of the configured issuer", apitest.TestIssuer, "", "1001"},
		{"of another issuer", elsewhere, "", nil},
		{"of another issuer, linked to the configured one", elsewhere, apitest.TestIssuer, "linked"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := newFixture(t, true)
			p := f.person(tc.issuer, "1001", "erin")
			if tc.linked != "" {
				storetest.Exec(t, f.Db, "INSERT INTO person_subjects (person_id, issuer, subject) VALUES (?, ?, ?)", p.ID, tc.linked, "linked")
			}
			f.append(store.AuditEvent{ID: "e1", At: t0, Actor: p.Name, Via: "session", Action: "app.create", ObjectKind: "app", ObjectOwner: p.Name, Allowed: true})
			it := f.read(url.Values{"to": {t0.Add(time.Second).Format(time.RFC3339)}}).Items[0]
			actor, owner := it["actor"].(map[string]any)["subject"], it["object"].(map[string]any)["ownerSubject"]
			if actor != tc.want || owner != tc.want {
				t.Errorf("subject %v, ownerSubject %v, want %v", actor, owner, tc.want)
			}
		})
	}
}
