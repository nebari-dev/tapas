package gateway

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"time"

	"github.com/nebari-dev/javo/internal/ai/agentproxy"
	"github.com/nebari-dev/javo/internal/auth/token"
	"github.com/nebari-dev/javo/internal/connectors"
	"github.com/nebari-dev/javo/internal/gateway/authn"
	"github.com/nebari-dev/javo/internal/jobs/engines/agent"
	"github.com/nebari-dev/javo/internal/store"
)

// agentModelCaller is who may use the agent model endpoint: a coding-agent
// app's own token whose template gives it the model, or the connectors
// token of an agent job (engine agent, spec.agent set) whose run named by
// the Tapas-Job-Run header is going now, held to that run's token cap.
func agentModelCaller(db *store.Store) func(*http.Request) (agentproxy.Caller, bool) {
	return func(r *http.Request) (agentproxy.Caller, bool) {
		ctx := r.Context()
		if authn.ViaAgentModelToken(ctx) {
			return agentproxy.Caller{Person: authn.User(ctx).ID}, true
		}
		tok, ok := authn.APIToken(ctx)
		if !ok || !(connectors.Caller{Token: tok}).JobCaller() {
			return agentproxy.Caller{}, false
		}
		run, ok := agentJobRun(ctx, db, tok, r.Header.Get(connectors.JobRunHeader))
		if !ok {
			return agentproxy.Caller{}, false
		}
		return agentproxy.Caller{Person: tok.Owner, Run: run}, true
	}
}

// agentJobRun is the run named by handle of tok's job, while the job is
// its owner's agent job and the run is going.
func agentJobRun(ctx context.Context, db *store.Store, tok token.Token, handle string) (*agentproxy.Run, bool) {
	job, run, err := db.Jobs().LiveRun(ctx, tok.Job, handle)
	if err != nil {
		if !errors.Is(err, store.ErrNotFound) {
			slog.Error("read a job's model call", "job", tok.Job, "err", err)
		}
		return nil, false
	}
	if job.Owner != tok.Owner || job.Spec.Agent == nil || job.Spec.Engine != agent.ID {
		return nil, false
	}
	return &agentproxy.Run{ID: run.ID, MaxTokens: job.Spec.Agent.TokenCap()}, true
}

// runModelUsage is agentproxy.Usage over the store.
type runModelUsage struct {
	db  *store.Store
	now func() time.Time
}

func (u runModelUsage) Used(ctx context.Context, runID string) (int64, error) {
	got, err := u.db.Jobs().RunModelUsage(ctx, runID)
	return got.Tokens() + got.Reserved, err
}

func (u runModelUsage) Reserve(ctx context.Context, runID string, amount, max int64) (bool, error) {
	return u.db.Jobs().ReserveModelTokens(ctx, runID, amount, max, u.now())
}

func (u runModelUsage) Settle(ctx context.Context, runID string, amount, in, out int64) error {
	return u.db.Jobs().SettleModelUsage(ctx, runID, amount, in, out, u.now())
}
