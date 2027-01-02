//go:build local

package gateway

import (
	"net/http"

	"github.com/danielgtaylor/huma/v2"

	"github.com/nebari-dev/javo/internal/actions"
	"github.com/nebari-dev/javo/internal/buildinfo"
	"github.com/nebari-dev/javo/internal/config"
	"github.com/nebari-dev/javo/internal/executor"
	"github.com/nebari-dev/javo/internal/gateway/appcalls"
	"github.com/nebari-dev/javo/internal/gateway/authn"
	"github.com/nebari-dev/javo/internal/gateway/calendar"
	"github.com/nebari-dev/javo/internal/gateway/frames"
	"github.com/nebari-dev/javo/internal/gateway/jobs"
	"github.com/nebari-dev/javo/internal/gateway/ratelimit"
	"github.com/nebari-dev/javo/internal/store"
)

// mountMCP is the agent endpoint of a binary built with the tag local:
// none. `javo local` never turns MCP on, so the protocol's library (about
// 1 MB) is not carried, and the server refuses a config that turns it on
// before a gateway is built. Like a gateway built without a store, one
// built with it anyway does not start.
func mountMCP(*http.ServeMux, *huma.OpenAPI, []actions.Info, *authn.Authenticator, Config, connectorBroker) {
	panic(buildinfo.LeftOut("the MCP endpoint (mcp.enabled)"))
}

// connectorBroker is nothing: a binary built with the tag local reaches no
// connector.
type connectorBroker = *struct{}

func newConnectorBroker(Config) connectorBroker { return nil }

func connectorActions(connectorBroker, config.Roles, serviceTokens) []actions.Action { return nil }

// calendarReader is none: no connector is reached, so the calendar route
// answers state off.
func calendarReader(connectorBroker) calendar.Reader { return nil }

// framesReader is none: Frames is refused before start in this binary, so
// Knowledge's Frames routes answer state off.
func framesReader(connectorBroker, bool) frames.Reader { return nil }

// jobActions are none: a job's connector calls need the broker, which a
// binary built with the tag local leaves out.
func jobActions(connectorBroker, config.Roles, *jobs.API, bool, bool, *ratelimit.Buckets) []actions.Action {
	return nil
}

// appActions are none: an app's connector calls need the broker, which a
// binary built with the tag local leaves out.
func appActions(connectorBroker, config.Roles, *store.Store, bool, *ratelimit.Buckets) []actions.Action {
	return nil
}

// appCallsHandler refuses every app's call: they need the broker, which a
// binary built with the tag local leaves out.
func appCallsHandler(Config, connectorBroker) http.Handler { return http.NotFoundHandler() }

// registerAppCallConsents adds the consent routes switched off, so the API
// document is the same in every build: each answers that app calls are off.
func registerAppCallConsents(api huma.API, _ Config, _ connectorBroker) {
	(&appcalls.ConsentAPI{}).Register(api)
}

// runsOnKubernetes is false: a binary built with the tag local runs no job
// on Kubernetes.
func runsOnKubernetes(executor.Executor) bool { return false }
