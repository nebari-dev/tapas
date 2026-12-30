package store_test

import (
	"errors"
	"testing"
	"time"

	"github.com/nebari-dev/javo/internal/model"
	"github.com/nebari-dev/javo/internal/store"
	"github.com/nebari-dev/javo/internal/store/storetest"
)

func appGrant() model.AppConnectors {
	return model.AppConnectors{
		Calls: []model.JobConnectorCall{{Tool: "github__list_issues", ConnectorID: "c1", ConnectorURL: "https://gh.example/mcp", Mode: "read"}},
		Plan:  "plan-1", ApprovedBy: "alice", ApprovedAt: time.Date(2026, 12, 8, 9, 0, 0, 0, time.UTC), RunsDigest: "set by the store",
	}
}

func TestGrantAppConnectorsStoresTheGrantWithTheAppsDigest(t *testing.T) {
	t.Parallel()
	s := storetest.New(t)
	app := createApp(t, s, "alice", "board")
	got, err := s.Apps().GrantConnectors(ctx, alice, app.ID, app.Version, appGrant())
	if err != nil {
		t.Fatal(err)
	}
	if got.Connectors == nil || got.Connectors.Plan != "plan-1" || got.Connectors.RunsDigest != app.RunsDigest() {
		t.Fatalf("grant = %+v, want plan-1 with digest %s", got.Connectors, app.RunsDigest())
	}
	if got.Version != app.Version+1 {
		t.Errorf("version = %d, want %d", got.Version, app.Version+1)
	}
	read, err := s.Apps().Get(ctx, app.ID)
	if err != nil || read.Connectors == nil || read.Connectors.Calls[0].Tool != "github__list_issues" {
		t.Fatalf("read back %+v, %v", read.Connectors, err)
	}
	events, _ := s.Audit().List(ctx, 1)
	if len(events) != 1 || events[0].Action != "app.connectors.grant" || events[0].ObjectID != app.ID {
		t.Fatalf("audit = %+v, want app.connectors.grant", events)
	}

	if _, err := s.Apps().GrantConnectors(ctx, alice, app.ID, app.Version, appGrant()); !errors.Is(err, store.ErrConflict) {
		t.Errorf("a stale version: %v, want ErrConflict", err)
	}
	bad := appGrant()
	bad.Calls = nil
	if _, err := s.Apps().GrantConnectors(ctx, alice, app.ID, got.Version, bad); err == nil {
		t.Error("a grant with no calls was stored")
	}
}

func TestOtherAppWritesKeepTheStoredGrant(t *testing.T) {
	t.Parallel()
	s := storetest.New(t)
	app := createApp(t, s, "alice", "board")
	granted, err := s.Apps().GrantConnectors(ctx, alice, app.ID, app.Version, appGrant())
	if err != nil {
		t.Fatal(err)
	}
	other := appGrant()
	other.Plan = "forged"
	updated, err := s.Apps().UpdateSpec(ctx, alice, app.ID, granted.Version, func(a *model.App) error {
		a.Command = "python other.py"
		a.Connectors = &other
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if updated.Connectors == nil || updated.Connectors.Plan != "plan-1" {
		t.Fatalf("UpdateSpec wrote the grant: %+v", updated.Connectors)
	}
	if _, err := s.Apps().UpdateSpec(ctx, alice, app.ID, updated.Version, func(a *model.App) error {
		a.Connectors = nil
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if read, _ := s.Apps().Get(ctx, app.ID); read.Connectors == nil {
		t.Fatal("UpdateSpec dropped the grant")
	}

	in := newApp("alice", "copy")
	in.Connectors = &other
	created, err := s.Apps().Create(ctx, alice, in)
	if err != nil {
		t.Fatal(err)
	}
	if created.Connectors != nil {
		t.Fatalf("Create stored a grant: %+v", created.Connectors)
	}
}
