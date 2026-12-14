package broker_test

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/nebari-dev/javo/internal/auth/token"
	"github.com/nebari-dev/javo/internal/authz"
	"github.com/nebari-dev/javo/internal/connectors"
	"github.com/nebari-dev/javo/internal/connectors/broker"
	"github.com/nebari-dev/javo/internal/connectors/connectorstest"
	"github.com/nebari-dev/javo/internal/connectors/policy"
	"github.com/nebari-dev/javo/internal/connectors/registry"
	"github.com/nebari-dev/javo/internal/reasons"
)

// aliceOnHome is alice in her browser, on a page of Tapas's own that reads
// her calendar: no token, no agent.
func aliceOnHome() connectors.Caller {
	return connectors.Caller{
		Principal: authz.Principal{ID: "alice", Groups: []string{"sales"}}, Roles: []authz.Role{authz.RoleMember},
		Client: broker.PageClient,
	}
}

// seenPolicy allows every call and keeps the input it was asked with.
type seenPolicy struct {
	effect policy.Effect
	seen   *policy.Input
}

func (p seenPolicy) Check(_ context.Context, in policy.Input) (policy.Decision, error) {
	*p.seen = in
	return policy.Decision{Effect: p.effect, Reason: "Calendars need a manager's say."}, nil
}

const dayArgs = `{"startTime":"2026-12-08T00:00:00","endTime":"2026-12-09T00:00:00"}`

// A person's page reads a read tool as the person, with no token: the
// policy is asked as for a read with no agent, and one row is audited
// naming the page as the client.
func TestAPageReadsAReadToolAsThePersonAndIsAudited(t *testing.T) {
	t.Parallel()
	var seen policy.Input
	cal := &calendar{events: []event{{id: "standup", start: "2026-12-08T09:00:00", end: "2026-12-08T09:15:00"}}}
	f := calendarFixtureWith(t, cal, options{policy: seenPolicy{effect: policy.Allow, seen: &seen}})
	r := f.b.Read(ctx, aliceOnHome(), "gcalendar__list_events", json.RawMessage(dayArgs))
	if r.Outcome != broker.ReadOK {
		t.Fatalf("outcome %q, result %+v", r.Outcome, r.Result)
	}
	if ids, _ := listed(t, r.Result); len(ids) != 1 || ids[0] != "standup" {
		t.Errorf("events %v", ids)
	}
	if seen.Phase != policy.PhaseRead || seen.Agent != (policy.Agent{}) || seen.Who.Person != "alice" || seen.Where.Tool != "list_events" {
		t.Errorf("policy input %+v", seen)
	}
	rows := callRows(t, f.db)
	if len(rows) != 1 || !rows[0].Allowed || rows[0].Actor != "alice" {
		t.Fatalf("rows %+v", rows)
	}
	var d struct{ Outcome, Client, Policy string }
	_ = json.Unmarshal(rows[0].Detail, &d)
	if d.Outcome != "ok" || d.Client != broker.PageClient || d.Policy != "allow" {
		t.Errorf("detail %s", rows[0].Detail)
	}
}

// A page reads only what the admin set to read: a write tool is answered
// as unknown and never reaches the connector.
func TestAPageCannotCallAWriteTool(t *testing.T) {
	t.Parallel()
	f := newFixture(t, options{})
	r := f.b.Read(ctx, aliceOnHome(), "fake__post", json.RawMessage(`{}`))
	if r.Outcome != broker.ReadUnavailable || len(f.fake.Calls()) != 0 {
		t.Fatalf("outcome %q, calls %v", r.Outcome, f.fake.Calls())
	}
}

// Nobody is there to approve a page's read, so require_approval refuses it
// as a deny does.
func TestAPageReadThePolicyWantsApprovedIsRefused(t *testing.T) {
	t.Parallel()
	for _, effect := range []policy.Effect{policy.Deny, policy.RequireApproval} {
		var seen policy.Input
		cal := &calendar{}
		f := calendarFixtureWith(t, cal, options{policy: seenPolicy{effect: effect, seen: &seen}})
		r := f.b.Read(ctx, aliceOnHome(), "gcalendar__list_events", json.RawMessage(dayArgs))
		if r.Outcome != broker.ReadDenied || cal.count() != 0 {
			t.Errorf("%s: outcome %q, calls %d", effect, r.Outcome, cal.count())
		}
		if rows := callRows(t, f.db); len(rows) != 1 || rows[0].Allowed {
			t.Errorf("%s: rows %+v", effect, rows)
		}
	}
}

func TestAPageReadOfAConnectorNotConnectedSaysSo(t *testing.T) {
	t.Parallel()
	f := calendarFixtureWith(t, &calendar{}, options{tokens: connectorstest.StaticToken("")})
	if r := f.b.Read(ctx, aliceOnHome(), "gcalendar__list_events", json.RawMessage(dayArgs)); r.Outcome != broker.ReadNotConnected {
		t.Fatalf("outcome %q", r.Outcome)
	}
}

// A listing narrowed around a restricted event names the windows left out,
// so the page can show the day as incomplete.
func TestAPageReadNamesTheWindowsWithheld(t *testing.T) {
	t.Parallel()
	cal := &calendar{events: []event{
		{id: "standup", start: "2026-12-08T09:00:00", end: "2026-12-08T09:15:00"},
		{id: "secret", start: "2026-12-08T13:00:00", end: "2026-12-08T13:20:00", restricted: true},
	}}
	f := calendarFixture(t, cal)
	r := f.b.Read(ctx, aliceOnHome(), "gcalendar__list_events", json.RawMessage(dayArgs))
	if r.Outcome != broker.ReadOK || len(r.Withheld) == 0 || len(r.Unasked) != 0 {
		t.Fatalf("outcome %q, withheld %v, unasked %v", r.Outcome, r.Withheld, r.Unasked)
	}
	// Windows that touch are joined, so the one left out covers the event
	// and is short, not the whole day.
	from, to := time.Date(2026, 12, 8, 13, 0, 0, 0, time.UTC), time.Date(2026, 12, 8, 13, 20, 0, 0, time.UTC)
	if w := r.Withheld[0]; len(r.Withheld) != 1 || w.Start.After(from) || w.End.Before(to) || w.End.Sub(w.Start) > time.Hour {
		t.Errorf("withheld %v, want one short window around 13:00 to 13:20", r.Withheld)
	}
}

// A token's caller is not a page: an agent reads through /mcp.
func TestAPageReadWithATokenIsRefused(t *testing.T) {
	t.Parallel()
	f := calendarFixture(t, &calendar{})
	c := aliceOnHome()
	c.Token = token.Token{ID: "t-1", Owner: "alice"}
	if r := f.b.Read(ctx, c, "gcalendar__list_events", json.RawMessage(dayArgs)); r.Outcome != broker.ReadUnavailable {
		t.Fatalf("outcome %q", r.Outcome)
	}
}

// CatalogConnectors are the enabled connectors made from one catalogue
// entry that the person may use, by short name.
func TestCatalogConnectorsAreThePersonsOwnOfThatEntry(t *testing.T) {
	t.Parallel()
	f := calendarFixture(t, &calendar{})
	for _, in := range []registry.Input{
		{CatalogID: "google-calendar", Slug: "acal", Name: "Another calendar", URL: f.fake.URL, Enabled: true, AllowedGroups: []string{"sales"}},
		{CatalogID: "google-calendar", Slug: "offcal", Name: "Off", URL: f.fake.URL, Enabled: false, AllowedGroups: []string{"sales"}},
		{CatalogID: "google-calendar", Slug: "supportcal", Name: "Support's", URL: f.fake.URL, Enabled: true, AllowedGroups: []string{"support"}},
	} {
		if _, err := f.reg.Create(ctx, admin, in); err != nil {
			t.Fatal(err)
		}
	}
	got, err := f.b.CatalogConnectors(ctx, aliceOnHome(), "google-calendar")
	if err != nil {
		t.Fatal(err)
	}
	var slugs []string
	for _, c := range got {
		slugs = append(slugs, c.Slug)
	}
	if len(slugs) != 2 || slugs[0] != "acal" || slugs[1] != "gcalendar" {
		t.Errorf("connectors %v", slugs)
	}
}

// brokenPolicy cannot answer, as when the policy engine is down.
type brokenPolicy struct{}

func (brokenPolicy) Check(context.Context, policy.Input) (policy.Decision, error) {
	return policy.Decision{}, errors.New("opa timed out")
}

// A policy that cannot answer still refuses the read (it fails closed), but
// that is Tapas failing, not the policy's decision: the page says to try
// again, not that it may not read the calendar.
func TestAPageReadThePolicyCouldNotCheckFails(t *testing.T) {
	t.Parallel()
	cal := &calendar{}
	f := calendarFixtureWith(t, cal, options{policy: brokenPolicy{}})
	if r := f.b.Read(ctx, aliceOnHome(), "gcalendar__list_events", json.RawMessage(dayArgs)); r.Outcome != broker.ReadFailed || cal.count() != 0 {
		t.Fatalf("outcome %q, calls %d", r.Outcome, cal.count())
	}
}

// When the read's audit row cannot be written, the events are withheld and
// the read fails, as an agent's call does.
func TestAPageReadThatCannotBeAuditedFails(t *testing.T) {
	t.Parallel()
	cal := &calendar{events: []event{{id: "secret-standup", start: "2026-12-08T09:00:00", end: "2026-12-08T09:15:00"}}}
	f := calendarFixtureWith(t, cal, options{audit: brokenAudit{}})
	r := f.b.Read(ctx, aliceOnHome(), "gcalendar__list_events", json.RawMessage(dayArgs))
	if r.Outcome != broker.ReadFailed || cal.count() != 1 {
		t.Fatalf("outcome %q, calls %d", r.Outcome, cal.count())
	}
	b, _ := json.Marshal(r.Result)
	if !r.Result.IsError || !strings.Contains(string(b), reasons.Msg(reasons.MsgServerError)) || strings.Contains(string(b), "secret-standup") {
		t.Fatalf("result %s", b)
	}
}
