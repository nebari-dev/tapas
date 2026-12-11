package apps

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/nebari-dev/javo/internal/ai/provider"
	"github.com/nebari-dev/javo/internal/gateway/authn"
	"github.com/nebari-dev/javo/internal/gateway/problem"
	"github.com/nebari-dev/javo/internal/reasons"
)

// AILimit is the caller's AI spend this calendar month (UTC) and the limit
// that applies to them, from the LLM serving pack (spec T14).
type AILimit struct {
	Enabled bool `json:"enabled" doc:"Whether spend limits apply: false in shared mode, with AI off, or with limits off in the LLM serving pack, and then nothing else is set"`
	// Set only when Enabled.
	Over     *bool      `json:"over,omitempty" doc:"Whether this month's spend has reached the limit; a limit of 0 is reached at once"`
	Spent    string     `json:"spent,omitempty" doc:"This month's spend in US dollars, a decimal string"`
	Limit    string     `json:"limit,omitempty" doc:"The limit in US dollars, a decimal string; left out when there is none"`
	Source   string     `json:"source,omitempty" enum:"person,group,default,none" doc:"Where the limit comes from: set for you, for one of your groups, the default, or none"`
	ResetsAt *time.Time `json:"resetsAt,omitempty" doc:"When this month's spend starts again from zero (the first of next month, UTC)"`
}

type aiLimitOutput struct{ Body AILimit }

func (s *Workspaces) registerLimit(api huma.API) {
	huma.Register(api, huma.Operation{
		OperationID: "getAILimit", Method: http.MethodGet, Path: "/api/ai/limit",
		Summary:     "Your AI spend this month and your limit",
		Description: "Read from the LLM serving pack with your own sign-in when AI runs as each person, and kept a few seconds. Otherwise enabled is false.",
		Tags:        []string{"ai"},
		Errors:      []int{http.StatusUnauthorized, http.StatusForbidden, http.StatusServiceUnavailable},
	}, func(ctx context.Context, _ *struct{}) (*aiLimitOutput, error) {
		if s.cfg.Limit == nil {
			return &aiLimitOutput{}, nil
		}
		l, on, err := s.cfg.Limit(ctx)
		switch {
		case errors.Is(err, authn.ErrNoModelCaller):
			return nil, problem.New(http.StatusForbidden, reasons.Msg(reasons.MsgAILimitNoCaller))
		case errors.Is(err, provider.ErrAccessBlocked):
			return nil, problem.New(http.StatusForbidden, reasons.Msg(reasons.MsgAIAccessBlocked))
		case errors.Is(err, provider.ErrAccessOff):
			// Not 401: that would sign the person out of Tapas.
			return nil, problem.New(http.StatusForbidden, reasons.Msg(reasons.MsgAIAccessOff))
		case err != nil:
			// The error carries no token (packapi, the broker).
			slog.WarnContext(ctx, "ai.limit_unavailable", "user", authn.User(ctx).ID, "err", err)
			return nil, problem.New(http.StatusServiceUnavailable, reasons.Msg(reasons.MsgAILimitUnavailable))
		case !on:
			return &aiLimitOutput{}, nil
		}
		resets := l.ResetsAt
		return &aiLimitOutput{Body: AILimit{
			Enabled: true, Over: &l.Over, Spent: l.Spent, Limit: l.Limit, Source: l.Source, ResetsAt: &resets,
		}}, nil
	})
}
