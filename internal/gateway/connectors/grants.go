package connectors

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/nebari-dev/javo/internal/authz"
	"github.com/nebari-dev/javo/internal/connectors"
	"github.com/nebari-dev/javo/internal/connectors/vault"
	"github.com/nebari-dev/javo/internal/gateway/problem"
	"github.com/nebari-dev/javo/internal/model"
	"github.com/nebari-dev/javo/internal/reasons"
	"github.com/nebari-dev/javo/internal/store"
)

// The bounds of a job's grant.
const (
	MaxGrantConnectors = 8
	MaxGrantTools      = 32
)

// StatusNotConnected is a granted connector's status when its job's owner
// has no connection to it.
const StatusNotConnected = "not_connected"

// GrantedConnector is one connector of a job's grant as the job page shows
// it, with its owner's connection to it.
type GrantedConnector struct {
	Connector string   `json:"connector" doc:"The connector's short name"`
	Name      string   `json:"name" doc:"Its display name; the short name once the connector is gone"`
	Tools     []string `json:"tools" doc:"The tools the job's runs may call, sorted"`
	Status    string   `json:"status" enum:"active,needs_reauth,not_connected" doc:"The job owner's connection to it: needs_reauth and not_connected fail the runs that call it; connect at /settings/connections"`
}

// CheckGrant checks the grant p asks a job of theirs to get (field
// "connectors"): at most MaxGrantConnectors connectors, each once, with
// one to MaxGrantTools tools, each a tool the admin set to read, of an
// enabled connector p may use. A connector p may not use answers as one
// that does not exist. It returns the grant with each connector's tools
// sorted, once each, and the connectors sorted. With connectors off, any
// non-empty grant is refused (409).
func (a *API) CheckGrant(ctx context.Context, p authz.Principal, in []model.JobConnectorGrant) ([]model.JobConnectorGrant, error) {
	if len(in) == 0 {
		return nil, nil
	}
	if a.Registry == nil {
		return nil, off()
	}
	if len(in) > MaxGrantConnectors || slices.ContainsFunc(in, func(g model.JobConnectorGrant) bool { return len(g.Tools) > MaxGrantTools }) {
		return nil, problem.FieldError("connectors", reasons.MsgJobGrantTooMany)
	}
	var errs []problem.Field
	bad := func(field string, code reasons.MessageCode, args ...any) {
		errs = append(errs, problem.Field{Name: field, Msg: reasons.Msg(code, args...)})
	}
	seen := map[string]bool{}
	out := make([]model.JobConnectorGrant, 0, len(in))
	for i, g := range in {
		at := fmt.Sprintf("connectors[%d]", i)
		if seen[g.Connector] {
			bad(at+".connector", reasons.MsgJobGrantRepeated, g.Connector)
			continue
		}
		seen[g.Connector] = true
		conn, err := a.Registry.BySlug(ctx, g.Connector)
		switch {
		case errors.Is(err, store.ErrNotFound):
			bad(at+".connector", reasons.MsgConnectorNotFound)
			continue
		case err != nil:
			return nil, problem.Internal("read a connector", err)
		case !a.mayUse(p, conn):
			bad(at+".connector", reasons.MsgConnectorNotFound)
			continue
		}
		if len(g.Tools) == 0 {
			bad(at+".tools", reasons.MsgJobGrantNoTools, g.Connector)
			continue
		}
		for j, t := range g.Tools {
			if connectors.ModeOf(conn.ToolModes, t) != connectors.ToolRead {
				bad(fmt.Sprintf("%s.tools[%d]", at, j), reasons.MsgJobGrantToolNotRead, t, g.Connector)
			}
		}
		tools := slices.Clone(g.Tools)
		slices.Sort(tools)
		out = append(out, model.JobConnectorGrant{Connector: g.Connector, Tools: slices.Compact(tools)})
	}
	if len(errs) > 0 {
		return nil, problem.Fields(errs...)
	}
	slices.SortFunc(out, func(x, y model.JobConnectorGrant) int { return strings.Compare(x.Connector, y.Connector) })
	return out, nil
}

// GrantView is grant as the job page shows it, with owner's connection to
// each connector: as GET /api/connectors says (MyConnector.Status), else
// not_connected, also while connectors are off.
func (a *API) GrantView(ctx context.Context, owner string, grant []model.JobConnectorGrant) ([]GrantedConnector, error) {
	out := make([]GrantedConnector, 0, len(grant))
	if len(grant) == 0 {
		return out, nil
	}
	var mine []vault.Connection
	if a.Vault != nil {
		var err error
		if mine, err = a.Vault.ForSubject(ctx, owner); err != nil {
			return nil, problem.Internal("list connections", err)
		}
	}
	for _, g := range grant {
		v := GrantedConnector{Connector: g.Connector, Name: g.Connector, Tools: slices.Clone(g.Tools), Status: StatusNotConnected}
		if a.Registry != nil {
			conn, err := a.Registry.BySlug(ctx, g.Connector)
			switch {
			case err == nil:
				v.Name = conn.Name
				if c, ok := find(mine, conn.ID); ok {
					v.Status = c.Status
				}
			case !errors.Is(err, store.ErrNotFound):
				return nil, problem.Internal("read a connector", err)
			}
		}
		out = append(out, v)
	}
	return out, nil
}
