package gateway

import (
	"context"
	"fmt"

	"github.com/nebari-dev/javo/internal/ai/aisettings"
	"github.com/nebari-dev/javo/internal/ai/provider"
	"github.com/nebari-dev/javo/internal/gateway/authn"
	"github.com/nebari-dev/javo/internal/gateway/personmodels"
)

// personCredentials is modelCredentials with the platform default model read
// for each call, so a model an admin saves in Settings > AI applies to the
// next call, as the rest of the AI settings do.
type personCredentials struct {
	base     modelCredentials
	platform func(ctx context.Context) string
}

func (p personCredentials) now(ctx context.Context) modelCredentials {
	m := p.base
	m.Default = p.platform(ctx)
	return m
}

// For is ai.Credentials.
func (p personCredentials) For(ctx context.Context, feature string) (provider.Credential, error) {
	return p.now(ctx).For(ctx, feature)
}

// ForAgent is agentproxy.Proxy.Credentials.
func (p personCredentials) ForAgent(ctx context.Context) (provider.Credential, error) {
	return p.now(ctx).ForAgent(ctx)
}

// Models is agentproxy.Proxy.Models.
func (p personCredentials) Models(ctx context.Context, person string) ([]string, error) {
	return p.now(ctx).Models(ctx, person)
}

// platformModel is the platform default model of the AI settings in force:
// the coding agents' model while they have one, else the model the AI
// features use; "" while there is none (no settings, or they cannot be
// read).
func platformModel(live *aisettings.Live) func(ctx context.Context) string {
	return func(ctx context.Context) string {
		if live == nil {
			return ""
		}
		if m := live.AgentModel(ctx); m != "" {
			return m
		}
		b, err := live.Backend(ctx)
		if err != nil {
			return ""
		}
		return b.Model
	}
}

// personAgentModels is apps.AgentConfig.Person: the caller's models and
// default, by personmodels.Allowed over their stored list (which starts a
// background refresh when it is missing or old), the default first.
func personAgentModels(src *personmodels.Source, platform func(ctx context.Context) string) func(ctx context.Context) ([]string, string, error) {
	return func(ctx context.Context) ([]string, string, error) {
		r, _, err := authn.ModelRequest(ctx, src.Service)
		if err != nil {
			return nil, "", fmt.Errorf("person models: %w", err)
		}
		list, found, err := src.For(ctx, r)
		if err != nil {
			return nil, "", fmt.Errorf("person models: %w", err)
		}
		models, def := personmodels.Allowed(platform(ctx), list, found, src.Hidden)
		if def != "" {
			_, models = personmodels.Default(def, models)
		}
		return models, def, nil
	}
}

// wirePersonMode gives cfg's AI service and model proxy the person's
// credentials and models (spec T8, T9). It runs before anything is served,
// so no call sees the fields change. It panics without AgentTokens: config
// validation requires agentTokens.enabled in person mode, so its absence is
// a wiring mistake.
func wirePersonMode(cfg Config) {
	if cfg.AgentTokens == nil {
		panic("gateway.NewServer: Config.PersonModels needs Config.AgentTokens")
	}
	creds := personCredentials{
		base:     modelCredentials{Tokens: cfg.AgentTokens, Service: cfg.PersonModels.Service, Source: cfg.PersonModels},
		platform: platformModel(cfg.AISettings),
	}
	if cfg.AI != nil {
		cfg.AI.Credentials = creds
	}
	if p := cfg.AgentModel; p != nil {
		p.Credentials, p.Models = creds.ForAgent, creds.Models
	}
}
