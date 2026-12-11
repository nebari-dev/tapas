package gateway

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/nebari-dev/javo/internal/ai/provider"
	"github.com/nebari-dev/javo/internal/gateway/agenttoken"
	"github.com/nebari-dev/javo/internal/gateway/authn"
	"github.com/nebari-dev/javo/internal/gateway/personmodels"
)

// The usage tag headers a person-mode model call carries (spec P1, T7).
const (
	headerUsageSurface  = "x-llm-usage-surface"
	headerUsageAgent    = "x-llm-usage-agent"
	headerUsageInstance = "x-llm-usage-instance"
)

// surfacePlatform is authn.ModelRequest's surface for a person's own
// session or personal token: the calling feature names itself.
const surfacePlatform = "platform"

// errNoAllowedModel is a person whose stored model list has no id they may
// use (every id hidden, or none listed): a platform feature has no model to
// send, so the call is refused before it leaves Tapas.
var errNoAllowedModel = errors.New("no model is allowed for this person")

// errNotRequestsPerson is Models asked for a person other than the
// request's own.
var errNotRequestsPerson = errors.New("model list: not the request's person")

// modelCredentials is the credential source in person mode (spec T9): the
// person's token for the model service from the agent token broker, the
// call's usage tags, and the person's model from their stored list. It is
// ai.Service.Credentials (For) and agentproxy.Proxy.Credentials and Models
// (ForAgent, Models). It never puts the token in an error, and logs only
// a failed read of a person's agent access (refusal).
type modelCredentials struct {
	Tokens  personmodels.Tokens
	Service string
	// Source is the person's model list, for Credential.Model and Models.
	// The spec names it Models; that is the method's name here.
	Source  *personmodels.Source
	Default string // the platform default model
}

// For is the credential for a platform feature's call (ai.Credentials):
// the tags authn.ModelRequest gives the caller, with feature as the agent
// tag when the surface is platform (left out, as authn.TagValue says, when
// the usage collector would drop it). A person with no allowed model is
// refused, so the call never goes out with a model they may not use.
func (m modelCredentials) For(ctx context.Context, feature string) (provider.Credential, error) {
	r, tags, err := authn.ModelRequest(ctx, m.Service)
	if err != nil {
		return provider.Credential{}, fmt.Errorf("model credentials: %w", err)
	}
	if tags.Surface == surfacePlatform {
		tags.Agent = authn.TagValue(feature)
	}
	cred, err := m.credential(ctx, r, tags)
	if err != nil {
		return provider.Credential{}, err
	}
	if cred.Model == "" {
		return provider.Credential{}, fmt.Errorf("model credentials: %w", errNoAllowedModel)
	}
	return cred, nil
}

// ForAgent is the credential for a coding agent's or chat's call through
// the model proxy (Proxy.Credentials), tagged from the verified token. For
// a person with no allowed model (personmodels.Allowed) its Model is empty
// and Models is empty (not nil), so the proxy refuses every model.
func (m modelCredentials) ForAgent(ctx context.Context) (provider.Credential, error) {
	r, tags, err := authn.ModelRequest(ctx, m.Service)
	if err != nil {
		return provider.Credential{}, fmt.Errorf("model credentials: %w", err)
	}
	return m.credential(ctx, r, tags)
}

// Models is the request's person's model list for the proxy
// (Proxy.Models), by personmodels.Allowed: their stored list without hidden
// ids, the one platform default when none is stored and it is not hidden,
// and an empty list otherwise. It never calls the key manager. person must
// be the request's own person (errNotRequestsPerson). It asks the broker
// first, as credential does, so a person whose access is off or blocked
// gets that answer (the same errors as ForAgent) and starts no model list
// refresh.
func (m modelCredentials) Models(ctx context.Context, person string) ([]string, error) {
	r, _, err := authn.ModelRequest(ctx, m.Service)
	if err != nil {
		return nil, fmt.Errorf("model list: %w", err)
	}
	if r.Person != person {
		return nil, errNotRequestsPerson
	}
	if issued, err := m.Tokens.Token(ctx, r); err != nil {
		return nil, m.refusal(ctx, r.Person, err)
	} else if issued.Token == "" {
		return nil, fmt.Errorf("model list: the broker issued an empty token: %w", provider.ErrUnavailable)
	}
	list, found, err := m.Source.For(ctx, r)
	if err != nil {
		return nil, fmt.Errorf("model list: %w", err)
	}
	models, _ := personmodels.Allowed(m.Default, list, found, m.Source.Hidden)
	return models, nil
}

// credential asks the broker for r's token first, so a person who must
// sign in again or is blocked starts no model list refresh, then reads the
// person's list.
func (m modelCredentials) credential(ctx context.Context, r agenttoken.Request, tags authn.ModelTags) (provider.Credential, error) {
	issued, err := m.Tokens.Token(ctx, r)
	if err != nil {
		return provider.Credential{}, m.refusal(ctx, r.Person, err)
	}
	if issued.Token == "" {
		// Never sent: an empty bearer would fall back to a configured key.
		return provider.Credential{}, fmt.Errorf("model credentials: the broker issued an empty token: %w", provider.ErrUnavailable)
	}
	list, found, err := m.Source.For(ctx, r)
	if err != nil {
		return provider.Credential{}, fmt.Errorf("model credentials: %w", err)
	}
	// An empty Model is no allowed model (Q21, Q61): For refuses, and the
	// proxy finds no model in the empty Models.
	models, model := personmodels.Allowed(m.Default, list, found, m.Source.Hidden)
	return provider.Credential{Bearer: issued.Token, Headers: tagHeaders(tags), Model: model, Models: models}, nil
}

// refusal is the error for a broker's refusal of person. ErrSignInAgain is
// split by the person's agent access (spec T18, Q66): blocked by an admin
// wraps provider.ErrAccessBlocked, anything else (a self-revoke, an aged-out
// sign-in) provider.ErrAccessOff. ErrUnavailable wraps
// provider.ErrUnavailable as well. The broker's errors carry no token.
func (m modelCredentials) refusal(ctx context.Context, person string, err error) error {
	switch {
	case errors.Is(err, agenttoken.ErrSignInAgain):
		st, serr := m.Tokens.Status(ctx, person)
		switch {
		case serr != nil:
			// Whether an admin blocked them is not known, so neither text
			// is right: answer as unavailable, and leave ErrSignInAgain out
			// so no consumer tells a blocked person to sign in again. The
			// cause is logged here, the one place that knows it; it is a
			// store error and carries no token.
			slog.Warn("ai.access_check_failed", "user", person, "err", serr)
			return fmt.Errorf("model credentials: %w: reading agent access: %w", provider.ErrUnavailable, serr)
		case st.Blocked:
			return fmt.Errorf("model credentials: %w: %w", provider.ErrAccessBlocked, err)
		}
		return fmt.Errorf("model credentials: %w: %w", provider.ErrAccessOff, err)
	case errors.Is(err, agenttoken.ErrUnavailable):
		return fmt.Errorf("model credentials: %w: %w", provider.ErrUnavailable, err)
	}
	return fmt.Errorf("model credentials: %w", err)
}

// tagHeaders are the usage tag headers for tags, each left out when its
// value is empty.
func tagHeaders(tags authn.ModelTags) map[string]string {
	h := make(map[string]string, 3)
	for name, v := range map[string]string{
		headerUsageSurface: tags.Surface, headerUsageAgent: tags.Agent, headerUsageInstance: tags.Instance,
	} {
		if v != "" {
			h[name] = v
		}
	}
	return h
}

// signInRefreshTimeout bounds the model list refresh a sign-in starts, so
// a key manager that never answers cannot keep it running for good.
const signInRefreshTimeout = 30 * time.Second

// listRefresher is personmodels.Source's Refresh.
type listRefresher interface {
	Refresh(ctx context.Context, r agenttoken.Request) ([]string, error)
}

// refreshingKeeper is the sign-in's authn.OfflineKeeper in person mode
// (spec T9): the agent token broker, with a refresh of the person's model
// list after each offline token it keeps, so a new sign-in's models show
// without waiting for the list to age. Use it as a pointer.
type refreshingKeeper struct {
	authn.OfflineKeeper // the broker
	// Source refreshes the person's list (personmodels.Source).
	Source  listRefresher
	Service string // the model service, as Source.Service

	bg sync.WaitGroup // the refreshes in flight
}

// Keep keeps offline for person with the broker, and when it is kept
// starts a refresh of person's model list in the background, as kind
// session. The sign-in never waits for the refresh and its answer is the
// broker's alone: the refresh runs on a context detached from the
// sign-in's, with signInRefreshTimeout, and its failure is logged and
// counted by Source. A keep that fails (agenttoken.ErrBlocked included)
// starts none.
func (k *refreshingKeeper) Keep(ctx context.Context, person, offline string) error {
	if err := k.OfflineKeeper.Keep(ctx, person, offline); err != nil {
		return err
	}
	r := authn.SignInModelRequest(person, k.Service)
	rctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), signInRefreshTimeout)
	k.bg.Add(1)
	go func() {
		defer k.bg.Done()
		defer cancel()
		_, _ = k.Source.Refresh(rctx, r) // logged and counted there
	}()
	return nil
}
