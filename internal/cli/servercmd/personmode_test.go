package servercmd

import (
	"context"
	"testing"
	"time"

	"github.com/nebari-dev/javo/internal/ai"
	"github.com/nebari-dev/javo/internal/ai/agentproxy"
	"github.com/nebari-dev/javo/internal/auth/session"
	"github.com/nebari-dev/javo/internal/auth/token"
	"github.com/nebari-dev/javo/internal/capacity"
	"github.com/nebari-dev/javo/internal/cli/wiring"
	"github.com/nebari-dev/javo/internal/config"
	"github.com/nebari-dev/javo/internal/core/registry"
	"github.com/nebari-dev/javo/internal/ext/authprovider"
	"github.com/nebari-dev/javo/internal/gateway"
	"github.com/nebari-dev/javo/internal/netprobe"
	"github.com/nebari-dev/javo/internal/secrets"
	"github.com/nebari-dev/javo/internal/store"
	"github.com/nebari-dev/javo/internal/store/storetest"
)

// newGateway, which run builds the gateway with, wires person mode after
// it has the broker: with ai.identity person the AI service and the model
// proxy get the person's credentials (and the proxy their model list); in
// shared mode, the default, neither gets any, as before.
func TestNewGatewayWiresPersonModeOnlyInPersonMode(t *testing.T) {
	for _, tc := range []struct {
		name     string
		identity string
		person   bool
	}{
		{name: "identity left out (a default install)"},
		{name: "identity shared", identity: "shared"},
		{name: "person mode", identity: "person", person: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			db := storetest.New(t)
			key, err := secrets.NewKey()
			if err != nil {
				t.Fatal(err)
			}
			providers := registry.New[authprovider.Provider]()
			providers.Register(&startMinter{asked: make(chan struct{}, 1)})
			platform := startPlatform(t, true)
			platform.AgentTokens.Services = append(platform.AgentTokens.Services, config.AgentTokenService{Name: "models", Audience: "llm-api", Scope: "openid", MinTokenScope: "read"})
			platform.AI = config.AICfg{
				Enabled: true, Provider: "openai", Model: "pack/default", BaseURL: "http://llm-internal.pack.svc/v1", Identity: tc.identity,
				Person: config.AIPersonCfg{Service: "models", KeyManagerURL: "http://key-manager.pack.svc"},
			}
			svc, proxy := &ai.Service{}, &agentproxy.Proxy{}
			_, err = newGateway(ctx, gateway.Config{
				Store: db, Providers: providers, People: db.People(store.IDRange{}), API: platform.API,
				Sessions: &session.DBStore{Sessions: db.Sessions()}, Tokens: &token.DBStore{Tokens: db.Tokens()},
				Engines: wiring.Engines(), NetworkPolicy: &netprobe.Store{Facts: db.Facts()},
				Machines: capacity.Unknown{}, Diagnose: wiring.DiagnoseEngine(),
				AI: svc, AgentModel: proxy,
			}, platform, key, agentTokenRuns{janitorFirst: time.Hour, janitorEvery: time.Hour})
			if err != nil {
				t.Fatalf("newGateway = %v", err)
			}
			if got := svc.Credentials != nil && proxy.Credentials != nil && proxy.Models != nil; got != tc.person {
				t.Fatalf("AI credentials %v, proxy credentials %v, proxy models %v; want all %v",
					svc.Credentials != nil, proxy.Credentials != nil, proxy.Models != nil, tc.person)
			}
			if !tc.person && (svc.Credentials != nil || proxy.Credentials != nil || proxy.Models != nil) {
				t.Fatal("shared mode got person-mode credentials")
			}
		})
	}
}

// The model proxy drops a person's cached limit status after a spend-limit
// refusal only in person mode: through the real newGateway, Proxy.LimitSeen
// is set in person mode and nil for identity unset and shared (spec T14).
func TestNewGatewayWiresLimitSeenOnlyInPersonMode(t *testing.T) {
	for _, tc := range []struct {
		name     string
		identity string
		person   bool
	}{
		{name: "identity left out (a default install)"},
		{name: "identity shared", identity: "shared"},
		{name: "person mode", identity: "person", person: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			db := storetest.New(t)
			key, err := secrets.NewKey()
			if err != nil {
				t.Fatal(err)
			}
			providers := registry.New[authprovider.Provider]()
			providers.Register(&startMinter{asked: make(chan struct{}, 1)})
			platform := startPlatform(t, true)
			platform.AgentTokens.Services = append(platform.AgentTokens.Services, config.AgentTokenService{Name: "models", Audience: "llm-api", Scope: "openid", MinTokenScope: "read"})
			platform.AI = config.AICfg{
				Enabled: true, Provider: "openai", Model: "pack/default", BaseURL: "http://llm-internal.pack.svc/v1", Identity: tc.identity,
				Person: config.AIPersonCfg{Service: "models", KeyManagerURL: "http://key-manager.pack.svc"},
			}
			proxy := &agentproxy.Proxy{}
			_, err = newGateway(ctx, gateway.Config{
				Store: db, Providers: providers, People: db.People(store.IDRange{}), API: platform.API,
				Sessions: &session.DBStore{Sessions: db.Sessions()}, Tokens: &token.DBStore{Tokens: db.Tokens()},
				Engines: wiring.Engines(), NetworkPolicy: &netprobe.Store{Facts: db.Facts()},
				Machines: capacity.Unknown{}, Diagnose: wiring.DiagnoseEngine(),
				AI: &ai.Service{}, AgentModel: proxy,
			}, platform, key, agentTokenRuns{janitorFirst: time.Hour, janitorEvery: time.Hour})
			if err != nil {
				t.Fatalf("newGateway = %v", err)
			}
			if got := proxy.LimitSeen != nil; got != tc.person {
				t.Fatalf("proxy LimitSeen set %v, want %v", got, tc.person)
			}
		})
	}
}
