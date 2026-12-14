// Package personmodels is each person's model list in person mode: the ids
// the pack's key manager lists for them, stored in person_models. Reading a
// list never calls the key manager; a missing or old row is refreshed in the
// background.
package personmodels

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"sync"
	"time"

	"github.com/nebari-dev/javo/internal/gateway/agenttoken"
	agentmodel "github.com/nebari-dev/javo/internal/model"
	"github.com/nebari-dev/javo/internal/store"
	"github.com/nebari-dev/javo/internal/telemetry"
)

// RefreshAge is the age of a stored list after which For starts a refresh
// (user, 2026-12-10).
const RefreshAge = time.Hour

// RetryGap is how long after a failed refresh for a person For starts no
// other one for them, so a person with no usable token, or a key manager
// outage, costs at most one call, one log line and one count per gap rather
// than one per request. A successful Refresh ends the gap.
const RetryGap = time.Minute

// RefreshTimeout bounds one background refresh, so a key manager that never
// answers cannot hold a person's refresh in flight for good.
const RefreshTimeout = 30 * time.Second

// Lister lists the model ids the bearer's owner may use (packapi.Client).
type Lister interface {
	Models(ctx context.Context, bearer string) ([]string, error)
}

// Tokens issues a person's token for the key manager (agenttoken.Broker).
type Tokens interface {
	Token(ctx context.Context, r agenttoken.Request) (agenttoken.Issued, error)
	Status(ctx context.Context, person string) (agenttoken.Status, error) // to tell a block from an old sign-in
}

// Source answers each person's model list from person_models and refreshes
// it from the key manager. Use it as a pointer; its zero in-flight state is
// ready.
type Source struct {
	Rows   *store.PersonModels
	Pack   Lister
	Tokens Tokens
	// Service is the agentTokens service for the key manager: the one the
	// callers' requests (built by authn) name.
	Service string
	// MaxAge is the refresh age; zero means RefreshAge.
	MaxAge time.Duration
	Hidden []string         // ai.person.hiddenModels
	Now    func() time.Time // nil means time.Now
	// Failures counts failed refreshes; nil records nothing.
	Failures *telemetry.ModelListRefreshes

	mu      sync.Mutex
	running map[string]bool      // people with a background refresh in flight
	failed  map[string]time.Time // when each person's last refresh failed
	bg      sync.WaitGroup
}

// Refresh asks the key manager and stores the answer; callers run it in the
// background. It returns the list it stored, hidden ids included. A failure
// keeps the stored row, starts the person's RetryGap, and is logged as
// ai.model_list_refresh_failed and counted. A person who must sign in again
// or is blocked is a normal state, not a failure: it is logged at Debug and
// not counted, and still starts the gap.
func (s *Source) Refresh(ctx context.Context, r agenttoken.Request) ([]string, error) {
	list, err := s.refresh(ctx, r)
	s.mu.Lock()
	if err != nil {
		if s.failed == nil {
			s.failed = map[string]time.Time{}
		}
		s.failed[r.Person] = s.now()
	} else {
		delete(s.failed, r.Person)
	}
	s.mu.Unlock()
	switch {
	case errors.Is(err, agenttoken.ErrSignInAgain), errors.Is(err, agenttoken.ErrBlocked):
		slog.Debug("ai.model_list_refresh_failed", "user", r.Person, "err", err)
		return nil, err
	case err != nil:
		slog.Warn("ai.model_list_refresh_failed", "user", r.Person, "err", err)
		s.Failures.Failed(ctx)
		return nil, err
	}
	return list, nil
}

func (s *Source) refresh(ctx context.Context, r agenttoken.Request) ([]string, error) {
	issued, err := s.Tokens.Token(ctx, r)
	if err != nil {
		return nil, fmt.Errorf("token for the key manager: %w", err)
	}
	list, err := s.Pack.Models(ctx, issued.Token)
	if err != nil {
		return nil, fmt.Errorf("listing models: %w", err)
	}
	if err := s.Rows.Put(ctx, store.PersonModelList{Person: r.Person, Models: list, FetchedAt: s.now()}); err != nil {
		return nil, fmt.Errorf("storing the model list: %w", err)
	}
	return list, nil
}

// For answers the stored list without hidden ids (found false when there is
// none) and never calls the key manager; a missing or old row starts one
// background Refresh for r.
func (s *Source) For(ctx context.Context, r agenttoken.Request) (models []string, found bool, err error) {
	row, err := s.Rows.Get(ctx, r.Person)
	if errors.Is(err, store.ErrNotFound) {
		s.start(ctx, r)
		return nil, false, nil
	}
	if err != nil {
		return nil, false, fmt.Errorf("reading the model list: %w", err)
	}
	if s.now().Sub(row.FetchedAt) >= s.maxAge() {
		s.start(ctx, r)
	}
	return Visible(row.Models, s.Hidden), true, nil
}

// start runs Refresh for r in the background, on a context detached from the
// request, unless one is already in flight for the person or their last one
// failed less than RetryGap ago.
func (s *Source) start(ctx context.Context, r agenttoken.Request) {
	s.mu.Lock()
	at, failed := s.failed[r.Person]
	if s.running[r.Person] || failed && s.now().Sub(at) < RetryGap {
		s.mu.Unlock()
		return
	}
	if s.running == nil {
		s.running = map[string]bool{}
	}
	s.running[r.Person] = true
	s.bg.Add(1)
	s.mu.Unlock()

	go func() {
		defer s.bg.Done()
		defer func() {
			s.mu.Lock()
			delete(s.running, r.Person)
			s.mu.Unlock()
		}()
		ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), RefreshTimeout)
		defer cancel()
		_, _ = s.Refresh(ctx, r) // logged and counted there
	}()
}

func (s *Source) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

func (s *Source) maxAge() time.Duration {
	if s.MaxAge > 0 {
		return s.MaxAge
	}
	return RefreshAge
}

// Visible returns list without the ids in hidden, in order. Ids are matched
// exactly.
func Visible(list, hidden []string) []string {
	out := make([]string, 0, len(list))
	for _, m := range list {
		if !slices.Contains(hidden, m) {
			out = append(out, m)
		}
	}
	return out
}

// Allowed is the one rule for a person's models and their default model,
// from what is stored for them: found and stored as Source.For or
// store.PersonModels answers them, platform the platform default and hidden
// ai.person.hiddenModels. Hidden ids are left out in every case. With a
// stored row, models is its visible ids in order (empty, not nil, when none
// is visible) and model the platform default when it is one of them, else
// the first (Q21), or "" when there is none. With no row, models is the
// platform default alone and model it, unless it is empty or hidden: then
// no model and an empty list (Q61). An empty model means no allowed model:
// a caller sends no model call. Every consumer of a person's model list
// uses this rule.
func Allowed(platform string, stored []string, found bool, hidden []string) (models []string, model string) {
	if !found {
		if platform == "" || slices.Contains(hidden, platform) {
			return []string{}, ""
		}
		return []string{platform}, platform
	}
	models = Visible(stored, hidden)
	if len(models) == 0 {
		return models, ""
	}
	model, _ = Default(platform, models)
	return models, model
}

// Ordered is Allowed with the default model first: the list a status route,
// chat's model check and an agent pod offer, and the model they default to.
func Ordered(platform string, stored []string, found bool, hidden []string) (models []string, model string) {
	models, model = Allowed(platform, stored, found, hidden)
	if model != "" {
		_, models = Default(model, models)
	}
	return models, model
}

// PodModels is the owner's models and default for an agent app's pod
// (workspace.Reconciler.PersonModels): Ordered over their stored row in
// rows, without hidden, and the coding agents' model in force (agent, read
// at each call, aisettings.AgentModelOf). While that is "" (the agent
// switch off) every owner has no model, so the pod is in mode login, as
// GET /api/ai/agent answers. It only reads the store; the gateway keeps
// the list fresh.
func PodModels(rows *store.PersonModels, hidden []string, agent func(ctx context.Context) (string, error)) func(ctx context.Context, owner string) ([]string, string, error) {
	return func(ctx context.Context, owner string) ([]string, string, error) {
		def, err := agent(ctx)
		if err != nil {
			return nil, "", err
		}
		if def == "" {
			return []string{}, "", nil
		}
		var stored []string
		row, err := rows.Get(ctx, owner)
		found := err == nil
		switch {
		case errors.Is(err, store.ErrNotFound):
		case err != nil:
			return nil, "", err
		default:
			stored = row.Models
		}
		models, model := Ordered(def, stored, found, hidden)
		return models, model, nil
	}
}

// Default is the default-model step of Allowed for a non-empty visible
// list: the platform default when list has it, else list's first id; with
// no list, the platform default alone. ordered is the list with that model
// first, each id once. It cannot tell an empty stored list from no row, so
// a consumer calls Allowed, never Default on its own.
func Default(platform string, list []string) (model string, ordered []string) {
	model = platform
	if len(list) > 0 && !slices.Contains(list, platform) {
		model = list[0]
	}
	return model, agentmodel.AgentModels(model, list)
}
