package jobs_test

import (
	"context"
	"testing"
	"time"

	"github.com/nebari-dev/javo/internal/connectors"
	jobsapi "github.com/nebari-dev/javo/internal/gateway/jobs"
	"github.com/nebari-dev/javo/internal/model"
	"github.com/nebari-dev/javo/internal/store"
	"github.com/nebari-dev/javo/internal/store/storetest"
)

// granted is a job with a grant over a fresh store: its owner, the
// connector its one listed call is on, and the job as stored.
type granted struct {
	db    *store.Store
	owner model.Person
	conn  store.Connector
	job   model.Job
}

var admin = model.Actor{Person: "admin"}

// newGranted stores alice (alice@example.com), a github connector whose
// search_issues tool is read, and a scheduled command job of alice's whose
// grant lists github__search_issues at read.
func newGranted(t *testing.T) granted {
	t.Helper()
	ctx := context.Background()
	db := storetest.New(t)
	owner, err := db.People(store.IDRange{First: 100000, Last: 199999}).Ensure(ctx, store.Claims{Issuer: "https://idp.example", Subject: "alice", Username: "alice", Email: "alice@example.com"})
	if err != nil {
		t.Fatalf("ensure alice: %v", err)
	}
	conn, err := db.Connectors().Create(ctx, admin, store.Connector{
		Slug: "github", Name: "GitHub", URL: "https://mcp.example/github", Enabled: true,
		OAuthRegistration: "static", OAuthClientID: "client-1",
		ToolModes: map[string]string{"search_issues": "read", "create_issue": "write"},
	}, func(string) ([]byte, error) { return nil, nil })
	if err != nil {
		t.Fatalf("create connector: %v", err)
	}
	stored := createGrantedJob(t, db, owner.Name, "alice@example.com", conn)
	return granted{db: db, owner: owner, conn: conn, job: stored}
}

// createGrantedJob stores a scheduled command job of owner named nightly
// whose grant lists conn's search_issues at read, with email as the
// owner's email at approval. owner need not have a people row.
func createGrantedJob(t *testing.T, db *store.Store, owner, email string, conn store.Connector) model.Job {
	t.Helper()
	job := &model.Job{
		Namespace: "javo-apps", Name: "nightly", Owner: owner,
		Spec: model.JobSpec{
			Template: "lab", Engine: "command", Command: []string{"python", "report.py"},
			Schedule: &model.JobSchedule{Cron: "0 6 * * *", TimeZone: "UTC"},
		},
	}
	stored, err := db.Jobs().CreateWith(context.Background(), model.Actor{Person: owner}, job, store.JobExtras{Connectors: &model.JobConnectors{
		Calls:      []model.JobConnectorCall{{Tool: "github__search_issues", ConnectorID: conn.ID, ConnectorURL: conn.URL, Mode: "read"}},
		Plan:       "plan-1",
		ApprovedBy: owner,
		ApprovedAt: time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC),
		OwnerEmail: email,
	}})
	if err != nil {
		t.Fatalf("create job: %v", err)
	}
	return stored
}

// update changes the job's spec with fn, as its owner.
func (g *granted) update(t *testing.T, fn func(*model.Job)) {
	t.Helper()
	j, err := g.db.Jobs().UpdateSpec(context.Background(), model.Actor{Person: g.owner.Name}, g.job.ID, g.job.Version,
		func(j *model.Job) error { fn(j); return nil })
	if err != nil {
		t.Fatalf("update job: %v", err)
	}
	g.job = j
}

// setMode sets the admin's mode of the connector's search_issues tool.
func (g *granted) setMode(t *testing.T, mode string) {
	t.Helper()
	c := g.conn
	c.ToolModes = map[string]string{"search_issues": mode, "create_issue": "write"}
	if _, err := g.db.Connectors().Update(context.Background(), admin, c, []string{"toolModes"}); err != nil {
		t.Fatalf("update connector: %v", err)
	}
}

func TestGrantVoidSaysWhyTheGrantNoLongerHolds(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name   string
		change func(*testing.T, *granted)
		want   string
	}{
		{"unchanged", func(*testing.T, *granted) {}, ""},
		{"command changed", func(t *testing.T, g *granted) {
			g.update(t, func(j *model.Job) { j.Spec.Command = []string{"python", "other.py"} })
		}, connectors.VoidJobChanged},
		{"cron changed", func(t *testing.T, g *granted) {
			g.update(t, func(j *model.Job) { j.Spec.Schedule.Cron = "0 7 * * *" })
		}, connectors.VoidJobChanged},
		{"time zone changed", func(t *testing.T, g *granted) {
			g.update(t, func(j *model.Job) { j.Spec.Schedule.TimeZone = "Europe/Paris" })
		}, connectors.VoidJobChanged},
		{"paused and resumed", func(t *testing.T, g *granted) {
			g.update(t, func(j *model.Job) { j.Spec.Schedule.Paused = true })
			g.update(t, func(j *model.Job) { j.Spec.Schedule.Paused = false })
		}, ""},
		{"paused", func(t *testing.T, g *granted) {
			g.update(t, func(j *model.Job) { j.Spec.Schedule.Paused = true })
		}, ""},
		{"a listed tool's admin mode changed", func(t *testing.T, g *granted) { g.setMode(t, "write") }, connectors.VoidToolMode},
		{"a listed tool set to off", func(t *testing.T, g *granted) { g.setMode(t, "off") }, connectors.VoidToolMode},
		{"a listed tool's connector deleted", func(t *testing.T, g *granted) {
			if err := g.db.Connectors().Delete(context.Background(), admin, g.conn.ID); err != nil {
				t.Fatal(err)
			}
		}, connectors.VoidToolMode},
		{"a listed tool's connector moved to another address", func(t *testing.T, g *granted) {
			c := g.conn
			c.URL = "https://mcp.example/github-v2"
			if _, err := g.db.Connectors().Move(context.Background(), admin, c, []string{"url"}); err != nil {
				t.Fatal(err)
			}
		}, connectors.VoidToolMode},
		{"another tool's mode changed", func(t *testing.T, g *granted) {
			c := g.conn
			c.ToolModes = map[string]string{"search_issues": "read", "create_issue": "off"}
			if _, err := g.db.Connectors().Update(context.Background(), admin, c, []string{"toolModes"}); err != nil {
				t.Fatal(err)
			}
		}, ""},
		{"owner's email changed", func(t *testing.T, g *granted) {
			if _, err := g.db.People(store.IDRange{First: 100000, Last: 199999}).Ensure(context.Background(), store.Claims{
				Issuer: "https://idp.example", Subject: "alice", Username: "alice", Email: "alice@elsewhere.example",
			}); err != nil {
				t.Fatal(err)
			}
		}, connectors.VoidOwnerEmail},
		{"job changed wins over a mode change", func(t *testing.T, g *granted) {
			g.setMode(t, "off")
			g.update(t, func(j *model.Job) { j.Spec.Command = []string{"python", "other.py"} })
		}, connectors.VoidJobChanged},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			g := newGranted(t)
			tc.change(t, &g)
			job, err := g.db.Jobs().Get(context.Background(), g.job.ID)
			if err != nil {
				t.Fatal(err)
			}
			got, err := jobsapi.GrantVoid(context.Background(), g.db, &job, time.Now())
			if err != nil || got != tc.want {
				t.Errorf("GrantVoid = %q, %v; want %q", got, err, tc.want)
			}
		})
	}
}

// A job with no grant has nothing to void. An owner with no people row has
// no email: the grant is void when one was stored at approval, and holds
// when none was.
func TestGrantVoidOfNoGrantOrAnOwnerWithNoRow(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		job  func(*testing.T, granted) model.Job
		want string
	}{
		{"a job with no grant", func(_ *testing.T, g granted) model.Job {
			job := g.job
			job.Connectors = nil
			return job
		}, ""},
		{"an owner with no row and an email stored", func(t *testing.T, g granted) model.Job {
			return createGrantedJob(t, g.db, "nobody", "nobody@example.com", g.conn)
		}, connectors.VoidOwnerEmail},
		{"an owner with no row and no email stored", func(t *testing.T, g granted) model.Job {
			return createGrantedJob(t, g.db, "nobody", "", g.conn)
		}, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			g := newGranted(t)
			job := tc.job(t, g)
			if got, err := jobsapi.GrantVoid(context.Background(), g.db, &job, time.Now()); err != nil || got != tc.want {
				t.Errorf("GrantVoid = %q, %v; want %q", got, err, tc.want)
			}
		})
	}
}

// The built-in Frames connector is no stored connector, so a grant listing
// one of its tools, read or write, would be void from birth (Q82): that is
// why the job-connectors action refuses Frames tools at proposal.
func TestGrantVoidOfACallOnTheBuiltInFramesConnector(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		call model.JobConnectorCall
	}{
		{"a Frames read", model.JobConnectorCall{Tool: "frames__list_frames", ConnectorID: "builtin-frames", ConnectorURL: "https://frames.example/mcp", Mode: "read"}},
		{"a Frames write", model.JobConnectorCall{Tool: "frames__create_frame", ConnectorID: "builtin-frames", ConnectorURL: "https://frames.example/mcp", Mode: "write"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			g := newGranted(t)
			job := g.job
			c := *job.Connectors
			c.Calls = []model.JobConnectorCall{tc.call}
			job.Connectors = &c
			if got, err := jobsapi.GrantVoid(context.Background(), g.db, &job, time.Now()); err != nil || got != connectors.VoidToolMode {
				t.Errorf("GrantVoid = %q, %v; want %q", got, err, connectors.VoidToolMode)
			}
		})
	}
}

// A grant with an end date ends then: from that moment GrantVoid says so,
// before it, and for a grant without one, it holds.
func TestAGrantEndsOnItsEndDate(t *testing.T) {
	t.Parallel()
	g := newGranted(t)
	end := time.Date(2027, 1, 31, 23, 59, 0, 0, time.UTC)
	job := g.job
	for _, tc := range []struct {
		until *time.Time
		now   time.Time
		want  string
	}{
		{&end, end.Add(-time.Second), ""},
		{&end, end, connectors.VoidEnded},
		{&end, end.Add(24 * time.Hour), connectors.VoidEnded},
		{nil, end.Add(24 * time.Hour), ""},
	} {
		job.Connectors.Until = tc.until
		if got, err := jobsapi.GrantVoid(context.Background(), g.db, &job, tc.now); err != nil || got != tc.want {
			t.Errorf("until %v at %v: %q, %v; want %q", tc.until, tc.now, got, err, tc.want)
		}
	}
}
