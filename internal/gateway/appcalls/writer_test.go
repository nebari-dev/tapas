package appcalls_test

import (
	"context"
	"errors"
	"net/http"
	"testing"

	"github.com/nebari-dev/javo/internal/authz"
	"github.com/nebari-dev/javo/internal/connectors"
	"github.com/nebari-dev/javo/internal/gateway/appcalls"
	"github.com/nebari-dev/javo/internal/gateway/problem"
	"github.com/nebari-dev/javo/internal/model"
)

// as is a Writer over g's store acting as the person named name.
func (g *grantedApp) writerAs(name string) *appcalls.Writer {
	return &appcalls.Writer{
		DB:    g.db,
		User:  func(context.Context) authz.Principal { return authz.Principal{ID: name} },
		Actor: func(context.Context) model.Actor { return model.Actor{Person: name} },
	}
}

func status(t *testing.T, err error) int {
	t.Helper()
	var p *problem.Details
	if !errors.As(err, &p) {
		t.Fatalf("error %v is not a problem", err)
	}
	return p.Status
}

func TestWriterPlansTheCallersOwnApp(t *testing.T) {
	g := newGrantedApp(t)
	got, err := g.writerAs(g.app.Owner).PlanApp(ctx, "board")
	if err != nil {
		t.Fatal(err)
	}
	want := connectors.AppPlanned{ID: g.app.ID, Name: "board", DisplayName: "Board", Owner: g.app.Owner, OwnerEmail: "alice@example.com", RunsDigest: g.app.RunsDigest()}
	if got != want {
		t.Fatalf("planned %+v, want %+v", got, want)
	}
	if _, err := g.writerAs("bob-bbbbbbbb").PlanApp(ctx, "board"); status(t, err) != http.StatusNotFound {
		t.Fatalf("another person's app: %v", err)
	}
}

func TestWriterAppliesOnlyToTheAppPinned(t *testing.T) {
	g := newGrantedApp(t)
	w := g.writerAs(g.app.Owner)
	planned, err := w.PlanApp(ctx, "board")
	if err != nil {
		t.Fatal(err)
	}
	grant := *g.app.Connectors
	grant.Plan = "plan-2"
	if err := w.ApplyApp(ctx, "board", planned.Pin(), grant); err != nil {
		t.Fatal(err)
	}
	if app, _ := g.db.Apps().Get(ctx, g.app.ID); app.Connectors == nil || app.Connectors.Plan != "plan-2" {
		t.Fatalf("grant %+v", app.Connectors)
	}
	g.update(t, func(a *model.App) { a.Command = "python other.py" })
	grant.Plan = "plan-3"
	if err := w.ApplyApp(ctx, "board", planned.Pin(), grant); status(t, err) != http.StatusConflict {
		t.Fatalf("a changed app: %v", err)
	}
	if app, _ := g.db.Apps().Get(ctx, g.app.ID); app.Connectors.Plan != "plan-2" {
		t.Fatalf("grant written for a changed app: %+v", app.Connectors)
	}
}
