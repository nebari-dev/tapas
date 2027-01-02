package jobs

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/nebari-dev/javo/internal/connectors"
	"github.com/nebari-dev/javo/internal/model"
	"github.com/nebari-dev/javo/internal/store"
)

// GrantVoid is why job's grant no longer holds (connectors.VoidEnded,
// VoidJobChanged, VoidToolMode or VoidOwnerEmail), or "" while it holds or
// the job has none. It is void at now when its end date (Until) is now or
// earlier, when what the job runs differs from what was approved
// (Job.RunsDigest), when the admin's current mode of a listed tool differs
// from the approved one (off, a deleted connector, a connector moved to
// another address than the pinned one and a name that is no connector's
// tool included, Q39), or when the owner's current email
// differs from the one copied into the grant (Q47; an owner with no row
// has none). The checks are made in that order and the first that holds
// is the answer. Everything is read from db; nothing is written.
func GrantVoid(ctx context.Context, db *store.Store, job *model.Job, now time.Time) (string, error) {
	c := job.Connectors
	if c == nil {
		return "", nil
	}
	if c.Until != nil && !now.Before(*c.Until) {
		return connectors.VoidEnded, nil
	}
	if job.RunsDigest() != c.RunsDigest {
		return connectors.VoidJobChanged, nil
	}
	for _, call := range c.Calls {
		changed, err := ToolModeChanged(ctx, db, call)
		if err != nil {
			return "", err
		}
		if changed {
			return connectors.VoidToolMode, nil
		}
	}
	email := ""
	owner, err := db.People(store.IDRange{}).ByName(ctx, job.Owner)
	switch {
	case err == nil:
		email = owner.Email
	case !errors.Is(err, store.ErrNotFound):
		return "", fmt.Errorf("grant of job %s: read owner %s: %w", job.ID, job.Owner, err)
	}
	if email != c.OwnerEmail {
		return connectors.VoidOwnerEmail, nil
	}
	return "", nil
}

// ToolModeChanged reports whether the admin's current mode of call's tool
// is not the approved one: its connector, by the pinned id, is gone or no
// longer at the pinned address, or the tool's mode on it differs.
func ToolModeChanged(ctx context.Context, db *store.Store, call model.JobConnectorCall) (bool, error) {
	_, tool, ok := connectors.SplitTool(call.Tool)
	if !ok {
		return true, nil
	}
	id, _ := connectors.SplitPin(call.ConnectorID)
	conn, err := db.Connectors().Get(ctx, id)
	switch {
	case errors.Is(err, store.ErrNotFound):
		return true, nil
	case err != nil:
		return false, fmt.Errorf("grant: read connector %s: %w", id, err)
	case conn.URL != call.ConnectorURL:
		return true, nil
	}
	modes := make(map[string]connectors.ToolMode, len(conn.ToolModes))
	for k, v := range conn.ToolModes {
		modes[k] = connectors.ToolMode(v)
	}
	return string(connectors.ModeOf(modes, tool)) != call.Mode, nil
}
