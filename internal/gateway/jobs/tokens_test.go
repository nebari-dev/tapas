package jobs_test

import (
	"context"
	"testing"

	"github.com/nebari-dev/javo/internal/auth/token"
	jobsapi "github.com/nebari-dev/javo/internal/gateway/jobs"
	"github.com/nebari-dev/javo/internal/model"
	"github.com/nebari-dev/javo/internal/store"
)

func TestJobTokenWantedForConnectorsWhileTheJobHasAGrant(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	for _, tc := range []struct {
		name   string
		change func(*testing.T, *granted) (id string)
		want   bool
	}{
		{"with a grant", func(_ *testing.T, g *granted) string { return g.job.ID }, true},
		{"with a void grant", func(t *testing.T, g *granted) string {
			g.setMode(t, "off")
			g.update(t, func(j *model.Job) { j.Spec.Command = []string{"python", "other.py"} })
			return g.job.ID
		}, true},
		{"after its grant is dropped", func(t *testing.T, g *granted) string {
			if _, err := g.db.Jobs().DropConnectors(ctx, model.Actor{Person: g.owner.Name}, g.job.ID, g.job.Version); err != nil {
				t.Fatal(err)
			}
			return g.job.ID
		}, false},
		{"for a workflow job without a grant", func(t *testing.T, g *granted) string {
			if _, err := g.db.Jobs().DropConnectors(ctx, model.Actor{Person: g.owner.Name}, g.job.ID, g.job.Version); err != nil {
				t.Fatal(err)
			}
			j, err := g.db.Jobs().Get(ctx, g.job.ID)
			if err != nil {
				t.Fatal(err)
			}
			g.job = j
			g.update(t, func(j *model.Job) {
				j.Spec.Engine, j.Spec.Kernel, j.Spec.Source, j.Spec.Command = model.EngineWorkflow, "", model.JobSource{Path: "Workflows/talk/v1"}, []string{"run"}
			})
			return g.job.ID
		}, true},
		{"after the job is deleted", func(t *testing.T, g *granted) string {
			if err := g.db.Jobs().MarkDeleted(ctx, model.Actor{Person: g.owner.Name}, g.job.ID); err != nil {
				t.Fatal(err)
			}
			return g.job.ID
		}, false},
		{"for a new job of the same name", func(t *testing.T, g *granted) string {
			owner := model.Actor{Person: g.owner.Name}
			if err := g.db.Jobs().MarkDeleted(ctx, owner, g.job.ID); err != nil {
				t.Fatal(err)
			}
			if err := g.db.Jobs().Purge(ctx, owner, g.job.ID); err != nil {
				t.Fatal(err)
			}
			again := g.job
			again.ID, again.Version = "", 0
			fresh, err := g.db.Jobs().CreateWith(ctx, owner, &again, store.JobExtras{Connectors: g.job.Connectors})
			if err != nil {
				t.Fatal(err)
			}
			if fresh.ID == g.job.ID {
				t.Fatalf("the new job has the old one's id %s", fresh.ID)
			}
			return g.job.ID
		}, false},
		{"for no such job", func(*testing.T, *granted) string { return "no-such-job" }, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			g := newGranted(t)
			id := tc.change(t, &g)
			_, got, err := jobsapi.JobTokenWanted(g.db)(ctx, id, token.ScopeConnectors)
			if err != nil || got != tc.want {
				t.Errorf("wanted = %v, %v; want %v", got, err, tc.want)
			}
		})
	}
}

// The job's template gives no token of scope connectors (there is no such
// template in the store), so a connectors token is wanted for the grant
// alone, and a token of another scope is still answered by the template.
func TestJobTokenWantedForConnectorsIgnoresTheTemplate(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	g := newGranted(t)
	for _, tc := range []struct {
		scope token.Scope
		want  bool
	}{
		{token.ScopeConnectors, true},
		{token.ScopeRead, false},
		{token.ScopeReadWrite, false},
	} {
		tpl, got, err := jobsapi.JobTokenWanted(g.db)(ctx, g.job.ID, tc.scope)
		if err != nil || got != tc.want || tpl != g.job.Spec.Template {
			t.Errorf("%s: wanted = %q, %v, %v; want %q, %v", tc.scope, tpl, got, err, g.job.Spec.Template, tc.want)
		}
	}
}
