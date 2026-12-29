// Package wiring is the only place features are wired together: registries
// from internal/core/registry are filled here, explicitly (no init()
// registration), and neither internal/gateway nor internal/controller imports
// a feature.
package wiring

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"net/http"
	"os"
	"time"

	"github.com/spf13/pflag"
	"github.com/tink-crypto/tink-go/v2/tink"

	"github.com/nebari-dev/javo/internal/ai"
	"github.com/nebari-dev/javo/internal/ai/agentproxy"
	"github.com/nebari-dev/javo/internal/ai/aisettings"
	"github.com/nebari-dev/javo/internal/ai/packapi"
	"github.com/nebari-dev/javo/internal/ai/provider"
	"github.com/nebari-dev/javo/internal/ai/redact"
	"github.com/nebari-dev/javo/internal/audit"
	"github.com/nebari-dev/javo/internal/audit/lokiread"
	"github.com/nebari-dev/javo/internal/auth/local"
	"github.com/nebari-dev/javo/internal/auth/session"
	"github.com/nebari-dev/javo/internal/auth/token"
	"github.com/nebari-dev/javo/internal/backup"
	"github.com/nebari-dev/javo/internal/backup/restic"
	"github.com/nebari-dev/javo/internal/buildinfo"
	"github.com/nebari-dev/javo/internal/config"
	"github.com/nebari-dev/javo/internal/connectors/policy"
	connreg "github.com/nebari-dev/javo/internal/connectors/registry"
	"github.com/nebari-dev/javo/internal/connectors/vault"
	"github.com/nebari-dev/javo/internal/controller/jobs"
	"github.com/nebari-dev/javo/internal/core/registry"
	"github.com/nebari-dev/javo/internal/diagnose"
	"github.com/nebari-dev/javo/internal/ext/authprovider"
	"github.com/nebari-dev/javo/internal/ext/codehost"
	"github.com/nebari-dev/javo/internal/ext/envsource"
	"github.com/nebari-dev/javo/internal/ext/exposure"
	"github.com/nebari-dev/javo/internal/ext/placement"
	"github.com/nebari-dev/javo/internal/ext/storage"
	"github.com/nebari-dev/javo/internal/features/authlocal"
	"github.com/nebari-dev/javo/internal/features/codehostgithub"
	"github.com/nebari-dev/javo/internal/features/envnebi"
	"github.com/nebari-dev/javo/internal/features/exposurepath"
	"github.com/nebari-dev/javo/internal/features/exposuresubdomain"
	"github.com/nebari-dev/javo/internal/features/placementperteam"
	"github.com/nebari-dev/javo/internal/features/placementperuser"
	"github.com/nebari-dev/javo/internal/features/placementshared"
	storageperuser "github.com/nebari-dev/javo/internal/features/storage/peruser"
	storageshared "github.com/nebari-dev/javo/internal/features/storage/shared"
	"github.com/nebari-dev/javo/internal/gateway/admin"
	"github.com/nebari-dev/javo/internal/gateway/agenttoken"
	gwconnectors "github.com/nebari-dev/javo/internal/gateway/connectors"
	"github.com/nebari-dev/javo/internal/gateway/nebi"
	"github.com/nebari-dev/javo/internal/gateway/personmodels"
	"github.com/nebari-dev/javo/internal/identity"
	"github.com/nebari-dev/javo/internal/jobs/engine"
	"github.com/nebari-dev/javo/internal/jobs/engines/bash"
	"github.com/nebari-dev/javo/internal/jobs/engines/command"
	"github.com/nebari-dev/javo/internal/jobs/engines/marimo"
	"github.com/nebari-dev/javo/internal/jobs/engines/papermill"
	"github.com/nebari-dev/javo/internal/jobs/engines/quarto"
	"github.com/nebari-dev/javo/internal/jobs/engines/workflow"
	"github.com/nebari-dev/javo/internal/memory"
	"github.com/nebari-dev/javo/internal/model"
	"github.com/nebari-dev/javo/internal/policy/detect"
	"github.com/nebari-dev/javo/internal/secrets"
	"github.com/nebari-dev/javo/internal/storage/ids"
	"github.com/nebari-dev/javo/internal/storage/podstorage"
	"github.com/nebari-dev/javo/internal/store"
	"github.com/nebari-dev/javo/internal/telemetry"
)

// ConfigLoader reads and validates the platform config file.
type ConfigLoader func() (config.Platform, error)

// ConfigFlag registers --config on f and returns the loader for the
// file it names. Controller and gateway read the same file.
func ConfigFlag(f *pflag.FlagSet) ConfigLoader {
	var path string
	f.StringVar(&path, "config", config.DefaultPath, "platform config file (rendered by Helm into ConfigMap javo-config)")
	return func() (config.Platform, error) { return config.Load(path) }
}

// ClusterFlag registers --config on f and returns what says which
// executor the install that file describes runs apps with, and whether
// that is Kubernetes. The admin commands that read or change a cluster's
// objects (claims, Jobs, storage classes) ask it before they touch
// anything: with another executor there is no cluster, and a kubeconfig
// that happens to be there is some other cluster's. A config file that
// does not exist is taken for Kubernetes, where these commands are also
// run from a machine that has a kubeconfig and no config file.
func ClusterFlag(f *pflag.FlagSet) func() (executor string, onCluster bool, err error) {
	load := ConfigFlag(f)
	return func() (string, bool, error) {
		p, err := load()
		if errors.Is(err, fs.ErrNotExist) {
			return config.ExecutorKubernetes, true, nil
		}
		return p.Executor, p.OnKubernetes(), err
	}
}

// AuthProviders registers the sign-in providers the config enables. link,
// when not nil, also signs a local account in through a link (javo local).
// The OIDC provider collects an offline token at sign-in only with
// agentTokens.enabled.
func AuthProviders(p config.Platform, users local.Users, link *authlocal.Link) *registry.Registry[authprovider.Provider] {
	r := registry.New[authprovider.Provider]()
	if p.Auth.Local.Enabled {
		r.Register(authlocal.New(authlocal.Config{Users: users, Link: link}))
	}
	if p.Auth.OIDC != nil {
		r.Register(oidcProvider(*p.Auth.OIDC, p.URLs, p.AgentTokens.Enabled))
	}
	return r
}

// AgentTokenBroker is the agent token broker when agentTokens.enabled, or
// nil when the switch is off. It seals with key, the sessions key, mints
// through the registered provider that is an authprovider.OfflineMinter
// (OfflineMinter), uses a stored token for api.tokens.groupsMaxAge after
// the provider last took it (Q75), and lists each service with its minTokenScope
// (Q77). With the switch on it fails, naming the setting and printing no
// value, when there is no sessions key, auth.oidc is absent, the client
// secret file cannot be read or is empty, or no provider can mint
// (Journey 10).
func AgentTokenBroker(p config.Platform, db *store.Store, key tink.AEAD, providers *registry.Registry[authprovider.Provider]) (*agenttoken.Broker, error) {
	if !p.AgentTokens.Enabled {
		return nil, nil
	}
	if key == nil {
		return nil, errors.New("agentTokens.enabled: no sessions key to seal the offline tokens with; set --sessions-key-secret")
	}
	if p.Auth.OIDC == nil {
		return nil, errors.New("agentTokens.enabled: auth.oidc is required: the broker exchanges the person's sign-in token at the identity provider")
	}
	if err := clientSecretThere(p.Auth.OIDC.ClientSecretFile); err != nil {
		return nil, err
	}
	minter := OfflineMinter(providers)
	if minter == nil {
		return nil, errors.New("agentTokens.enabled: no sign-in provider can mint agent tokens; configure auth.oidc")
	}
	services := make([]agenttoken.Service, 0, len(p.AgentTokens.Services))
	for _, s := range p.AgentTokens.Services {
		services = append(services, agenttoken.Service{
			Name: s.Name, Audience: s.Audience, Scope: s.Scope, MinScope: token.Scope(s.MinTokenScope),
		})
	}
	b, err := agenttoken.New(agenttoken.Config{
		Services: services,
		Rows:     db.OfflineTokens(),
		Key:      key,
		Minter:   minter,
		MaxAge:   p.API.Tokens.GroupsMaxAge.Duration,
		People:   db.People(store.IDRange{}),
	})
	if err != nil {
		return nil, fmt.Errorf("agentTokens.enabled: %w", err)
	}
	return b, nil
}

// clientSecretThere checks that the client secret file can be read and is
// not empty. Its error names auth.oidc.clientSecretFile and neither the
// path nor the content.
func clientSecretThere(path string) error {
	const setting = "agentTokens.enabled: auth.oidc.clientSecretFile"
	if path == "" {
		return errors.New(setting + " is required: the token exchange authenticates with the client secret")
	}
	b, err := os.ReadFile(path)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return errors.New(setting + " names a file that does not exist")
	case err != nil:
		return errors.New(setting + " cannot be read")
	case len(bytes.TrimSpace(b)) == 0:
		return errors.New(setting + " is empty")
	}
	return nil
}

// OfflineMinter is the registered provider that can mint agent tokens
// (the first by id, as providers.All lists them), found by what it does
// and not by its id, or a nil interface when
// none can: Purge revokes only when its minter is not nil.
func OfflineMinter(providers *registry.Registry[authprovider.Provider]) authprovider.OfflineMinter {
	for _, p := range providers.All() {
		if m, ok := p.(authprovider.OfflineMinter); ok {
			return m
		}
	}
	return nil
}

// Exposure picks the exposure that urls.mode names; config validation
// has already limited the mode to a registered one.
func Exposure(p config.Platform) exposure.Backend {
	r := registry.New[exposure.Backend]()
	r.Register(exposurepath.New(p.URLs))
	r.Register(exposuresubdomain.New(p.URLs))
	b, ok := r.Get(p.URLs.Mode)
	if !ok {
		panic("urls.mode " + p.URLs.Mode + " has no exposure backend")
	}
	return b
}

// Placement picks the placement that namespaces.mode names; config
// validation has already limited the mode to a registered one.
func Placement(p config.Platform) placement.Placement {
	r := registry.New[placement.Placement]()
	r.Register(placementshared.New(p.Namespaces))
	r.Register(placementperuser.New(p.Namespaces))
	r.Register(placementperteam.New(p.Namespaces))
	b, ok := r.Get(p.Namespaces.Mode)
	if !ok {
		panic("namespaces.mode " + p.Namespaces.Mode + " has no placement")
	}
	return b
}

// CodeHosts registers the code hosts previews can follow pull requests on.
func CodeHosts(p config.Platform) *registry.Registry[codehost.Host] {
	r := registry.New[codehost.Host]()
	gh := p.Source.Previews.GitHub
	r.Register(codehostgithub.New(codehostgithub.Config{APIURL: gh.APIURL, TokenFile: gh.TokenFile}))
	return r
}

// extractionInstructions tell mem0 what to keep from a conversation: lasting
// facts about the person and their work, nothing about the task at hand. mem0
// adds them to its own extraction prompt as custom instructions, which take
// priority over it.
const extractionInstructions = "Extract lasting facts that would help an assistant in later conversations, about the person and about their work. About the person: their name, role, team, skills, the tools and languages they prefer, how they like answers or code written, and standing instructions. About their work: the projects, products, repositories, datasets and services they work on and what they are for, where their data lives, team conventions, decisions they or their team made and why, deadlines and milestones with their dates, and the people they work with. Extract these even when they are mentioned in passing while asking for something else. Do not extract one-off details of the task at hand, code, file contents, error messages, command output, secrets or credentials, or anything the assistant suggested that the person did not take up. If there is no such fact, extract nothing."

// ssnCheck refuses a memory write when any message holds a US Social Security
// number. The error names the kind of data, never the number.
func ssnCheck(_ context.Context, _, _ string, msgs []memory.Message) error {
	for _, m := range msgs {
		if len(detect.SSN().Find(m.Text)) > 0 {
			return fmt.Errorf("%w: ssn", memory.ErrWriteRefused)
		}
	}
	return nil
}

// Memory is the memory service over the mem0 pack when memory.enabled, or nil
// when it is off: then nothing talks to mem0. key is mem0's admin key; adding
// memories gets its own, longer timeout because mem0 asks a model to extract
// them. Writes holding an SSN are refused, and adds carry Tapas's extraction
// instructions.
func Memory(c config.MemoryCfg, key string) *memory.Service {
	if !c.Enabled {
		return nil
	}
	client := memory.NewMem0(c.URL, key, &http.Client{Timeout: c.Timeout.Duration},
		memory.WithAddClient(&http.Client{Timeout: c.AddTimeout.Duration}),
		memory.WithInstructions(extractionInstructions))
	return memory.NewService(client, ssnCheck)
}

// FramesOn is whether the Frames integration is on: off, the gateway never
// calls Frames and no app is given its server.
func FramesOn(p config.Platform) bool { return p.Frames.Enabled }

// EnvironmentSource is the environment manager apps and jobs may pick a
// pixi environment from: Nebi when nebi.enabled, else none (nil keeps the
// forms from offering environments).
func EnvironmentSource(p config.Platform) envsource.Source {
	if !p.Nebi.Enabled {
		return nil
	}
	return envnebi.New(envnebi.Config{URL: p.Nebi.URL})
}

// NebiTokens keeps the owner's Nebi token of apps that get one (gateway),
// nil while Nebi is off.
func NebiTokens(p config.Platform, db *store.Store) *nebi.Tokens {
	if !p.Nebi.Enabled {
		return nil
	}
	return &nebi.Tokens{Store: db, Source: envnebi.New(envnebi.Config{URL: p.Nebi.URL})}
}

// NebiURL is Nebi's address for apps with Nebi access, empty while the
// integration is off (then no app gets a Nebi token).
func NebiURL(p config.Platform) string {
	if !p.Nebi.Enabled {
		return ""
	}
	return p.Nebi.URL
}

// LockAgents says whether the coding agents start locked in with Landlock
// (workloads.landlock), for the controller that plans their apps and the
// gateway that shows what they run, on every executor. Where apps run as
// processes NewHost refuses a machine that cannot apply the lock.
func LockAgents(p config.Platform) bool { return p.Workloads.Landlock }

// Engines is the only place job engines are wired in.
func Engines() *engine.Registry {
	r := registry.New[engine.Engine]()
	r.Register(papermill.New())
	r.Register(marimo.New())
	// No Pluto engine: Pluto.jl was dropped (DEPENDENCIES.md).
	r.Register(quarto.New())
	r.Register(command.New())
	r.Register(bash.New())
	r.Register(workflow.New())
	return r
}

// DiagnoseEngine is the only place diagnosis rules are wired in.
func DiagnoseEngine() *diagnose.Engine { return diagnose.NewEngine(diagnose.DefaultRules()...) }

// Sessions is the gateway's session store: a session lasts sessions.ttl,
// and key seals its identity provider tokens.
func Sessions(p config.Platform, db *store.Store, key tink.AEAD) *session.DBStore {
	return &session.DBStore{Sessions: db.Sessions(), Key: key, TTL: p.Sessions.TTL.Duration}
}

// ConnectorParts is what connectors run on: the connectors admins add,
// the vault of connected accounts (also the token source of connector
// calls) and the sign-in at vendors. All are nil while connectors are off;
// SignIn is nil in a binary built with the tag local too.
type ConnectorParts struct {
	Registry *connreg.Registry
	Vault    *vault.Vault
	SignIn   gwconnectors.SignIn
	// Policy decides every connector call by the rules in
	// connectors.policy.rulesDir, kept loaded until ctx ends.
	Policy policy.Checker
	// JobPolicy decides a job's connector calls by the job's own rules
	// (the built-in templates); nil in a binary built with the tag local.
	JobPolicy policy.JobChecker
}

// Connectors builds the connector parts, sealed with the gateway's
// sessions key; none while connectors.enabled is false. lasting says
// whether that key survives a restart (read from a Secret or a file): one
// made at start would lose every stored client secret and token on the
// next one, so connectors are refused with it. publicURL is the base of
// the OAuth redirect address. The rules are watched until ctx ends.
func Connectors(ctx context.Context, c config.ConnectorsCfg, db *store.Store, seal tink.AEAD, lasting bool, publicURL, brand string) (ConnectorParts, error) {
	if !c.Enabled {
		return ConnectorParts{}, nil
	}
	if !lasting {
		return ConnectorParts{}, errors.New("connectors.enabled needs a sessions key that survives restarts (--sessions-key-secret): connectors' client secrets and tokens are sealed with it")
	}
	// The sign-in reads clients from a registry, the vault refreshes and
	// revokes through the sign-in, and the registry the API uses drops
	// connections through the vault.
	clients := connreg.New(connreg.Config{DB: db, Seal: seal, InternalHosts: c.InternalHosts})
	var p ConnectorParts
	var oauth vault.OAuth
	var check connreg.ClientChecker
	p.SignIn, oauth, check = signIn(c, db, seal, clients, publicURL, brand)
	p.Vault = vault.New(vault.Config{DB: db, Seal: seal, OAuth: oauth})
	p.Registry = connreg.New(connreg.Config{DB: db, Seal: seal, InternalHosts: c.InternalHosts, Connections: p.Vault, Check: check})
	p.Policy = connectorPolicy(ctx, c.Policy)
	jp, err := jobPolicy()
	if err != nil {
		return ConnectorParts{}, err
	}
	p.JobPolicy = jp
	return p, nil
}

// The export loop's settings (spec: Component trees and DI). A zero value
// of any of them fails quietly, so each is asserted in a test.
const (
	auditBatch      = 200
	auditMaxRefused = 3
	auditLeaseFor   = 60 * time.Second
)

// The audit route client's settings (spec: Component trees and DI): the most
// time one request to the route spans, and the most time one read spends.
const (
	auditReadWindow = 30 * 24 * time.Hour
	auditReadBudget = 10 * time.Second
)

// AuditParts is what the gateway's audit export and its reads of the audit
// route run on. Exporter is nil while audit.export.enabled is false: no
// sender is built and no loop runs.
type AuditParts struct {
	Exporter *audit.Exporter
	Read     *lokiread.Client // nil with no audit.read.url
	Service  string           // audit.read.service: whose token Read's calls carry
}

// Audit records the export switch, and builds the export loop and, with
// audit.read.url set, the client of the audit route. Every
// gateway replica calls it at start: Switch writes an audit.export.enabled
// or audit.export.disabled row only when the config changed what the
// newest one says, so a restart or a second replica writes none, and a
// default install that never turns export on writes neither. With export
// on, the replica's host name (the pod's name on Kubernetes) is its lease
// holder; an empty one is refused before the switch is recorded, since
// every empty holder would hold the lease at once. The controller, in its
// own process, calls none of this: its rows wait by the column's default.
func Audit(ctx context.Context, p config.Platform, db *store.Store) (AuditParts, error) {
	parts := AuditParts{Service: p.Audit.Read.Service}
	if u := p.Audit.Read.URL; u != "" {
		parts.Read = &lokiread.Client{BaseURL: u, Window: auditReadWindow, Budget: auditReadBudget}
	}
	c := p.Audit.Export
	if !c.Enabled {
		if err := db.AuditExport().Switch(ctx, false); err != nil {
			return AuditParts{}, err
		}
		return parts, nil
	}
	holder, err := hostname()
	if err != nil {
		return AuditParts{}, fmt.Errorf("audit.export.enabled needs this replica's host name as its export lease holder: %w", err)
	}
	if holder == "" {
		return AuditParts{}, errors.New("audit.export.enabled needs this replica's host name (the pod's name on Kubernetes) as its export lease holder, and the host name is empty")
	}
	send, err := telemetry.NewAuditSender(c.URL)
	if err != nil {
		return AuditParts{}, fmt.Errorf("audit.export.url: %w", err)
	}
	if err := db.AuditExport().Switch(ctx, true); err != nil {
		return AuditParts{}, err
	}
	parts.Exporter = &audit.Exporter{
		Rows:       db.AuditExport(),
		Send:       send,
		Meter:      telemetry.NewAuditExport(),
		Holder:     holder,
		Batch:      auditBatch,
		MaxRefused: auditMaxRefused,
		LeaseFor:   auditLeaseFor,
	}
	return parts, nil
}

// AISettings is the AI settings in force (the config's, with what a
// platform admin set in Admin > Models in their place), or nil when AI is
// off: then no factory ever runs and nothing connects to a model. The
// config's key comes only from the environment (JAVO_AI_API_KEY, a Secret in
// the chart); seal is the gateway's sessions key, which seals the admin's.
func AISettings(c config.AICfg, db *store.Store, seal tink.AEAD) *aisettings.Live {
	return aiSettings(c, os.Getenv("JAVO_AI_API_KEY"), db, seal, aiProviders())
}

func aiSettings(c config.AICfg, key string, db *store.Store, seal tink.AEAD, r *provider.Registry) *aisettings.Live {
	if !c.Enabled {
		return nil
	}
	return &aisettings.Live{
		Config: c, ConfigKey: key, DB: db, Seal: seal,
		// Each provider gets its own circuit breaker.
		Build: func(pc provider.Config) (provider.Provider, error) {
			p, err := r.New(pc)
			if err != nil {
				return nil, err
			}
			return provider.WithBreaker(p), nil
		},
	}
}

// AIService builds the AI features over the settings in force, or nil when
// AI is off (live nil). A config that does not build fails the start, as it
// always has; settings an admin saved only log it, so the admin can fix
// them in the UI. The provider self-test runs in the background now and
// again after each change.
//
// fp finds the owners' stored secret values in log lines before anything is
// sent; nil (no fingerprint key) withholds the log lines of every owner who
// has secrets.
func AIService(ctx context.Context, c config.AICfg, live *aisettings.Live, db *store.Store, fp *secrets.Fingerprinter) (*ai.Service, error) {
	if live == nil {
		return nil, nil
	}
	if buildinfo.Local {
		return nil, buildinfo.LeftOut("the AI assistant (ai.enabled)")
	}
	if _, err := live.Backend(ctx); err != nil {
		over, oerr := live.Overridden(ctx)
		if oerr != nil || !over {
			return nil, err
		}
		slog.Error("the AI settings saved in Admin > Models do not build a provider; AI calls fail until they are fixed", "err", err)
	}
	// Secrets in log lines are hidden before anything is sent (gitleaks rules).
	scan, err := secretScanner()
	if err != nil {
		return nil, fmt.Errorf("load the secret scanner: %w", err)
	}
	// In person mode the pack's spend limit is the limit, so there is no
	// daily token budget (ai.dailyTokensPerUser is ignored).
	var budget ai.Budget = &ai.DBBudget{Usage: db.AIUsage(), Daily: c.DailyTokensPerUser}
	if c.PersonMode() {
		budget = ai.NoBudget{}
	}
	svc := &ai.Service{
		Backend: live.Backend, MaxInputRunes: c.MaxInputRunes, Redactor: scan,
		Budget: budget,
		SecretsOf: func(ctx context.Context, owner string) (func(string) []redact.Span, bool, error) {
			find, unchecked, err := secrets.Lookout(ctx, db, fp, owner)
			if err != nil {
				return nil, false, err
			}
			return func(text string) []redact.Span {
				var out []redact.Span
				for _, m := range find(text) {
					out = append(out, redact.Span{Start: m.Start, End: m.End, Name: m.Name})
				}
				return out
			}, unchecked, nil
		},
	}
	if c.PersonMode() {
		// No self-test (Q20): there is no key to test, and no person to
		// call as. The gateway gives svc its Credentials.
		return svc, nil
	}
	live.Changed = func() { go svc.SelfTest(context.WithoutCancel(ctx)) }
	go svc.SelfTest(ctx)
	return svc, nil
}

// AgentModel is the coding agents' model endpoint, or nil while AI is off.
// It forwards with the key of the settings in force; spend is capped at the
// provider, not here. While those settings give no agent model
// (config.AICfg.AgentModel) it answers that there is none. A nil mem leaves
// memory off for these calls; otherwise cache and recallTimeout bound recall.
// In person mode it records a span and a count per model call; the gateway
// gives it the person's credentials and model list.
func AgentModel(ctx context.Context, c config.AICfg, live *aisettings.Live, mem agentproxy.Memory, cache *agentproxy.RecallCache, recallTimeout time.Duration) *agentproxy.Proxy {
	if live == nil {
		return nil
	}
	if live.AgentModel(ctx) == "" {
		slog.Info("the coding agents' model endpoint has no model now", "why", "it needs provider openai (any OpenAI-compatible server) and ai.agent.enabled, in the config or in Admin > Models")
	}
	p := &agentproxy.Proxy{
		Upstream: live.Upstream, MaxRequestBytes: c.Agent.MaxRequestBytes,
		Memory: mem, Recall: cache, RecallTimeout: recallTimeout,
		Limits: func(ctx context.Context) map[string]agentproxy.Limits { return modelLimits(ctx, live, c.Agent.Limits) },
	}
	if c.PersonMode() {
		p.Calls = telemetry.NewModelCalls()
	}
	return p
}

// modelLimits is the token limits of the agents' models: each the admin
// sets (ai.agent.limits), else what the provider in force lists. The
// admin's hold while the provider cannot list its models.
func modelLimits(ctx context.Context, live *aisettings.Live, admin map[string]config.ModelLimits) map[string]agentproxy.Limits {
	out := map[string]agentproxy.Limits{}
	if list, err := live.ProviderModels(ctx); err != nil {
		slog.Debug("the provider's model limits are unknown", "err", err)
	} else {
		for _, m := range list {
			if m.Context > 0 || m.MaxOutput > 0 {
				out[m.ID] = agentproxy.Limits{Context: m.Context, MaxOutput: m.MaxOutput}
			}
		}
	}
	for id, a := range admin {
		l := out[id]
		out[id] = agentproxy.Limits{Context: cmp.Or(a.ContextWindow, l.Context), MaxOutput: cmp.Or(a.MaxOutput, l.MaxOutput)}
	}
	return out
}

// JobAccess is the only place the job reconciler's access rule is chosen:
// the owner's person row, decided by authz like the API decides.
func JobAccess(people identity.PersonByName, roles config.Roles) jobs.Access {
	return jobs.PeopleAccess{People: people, Roles: roles}
}

// newStorageRegistry registers both storage backends; which one a home uses
// is decided by the cluster inventory and the admin's setting.
func newStorageRegistry() *registry.Registry[storage.Backend] {
	r := registry.New[storage.Backend]()
	r.Register(storageperuser.New())
	r.Register(storageshared.New())
	return r
}

// StorageBackendsByMode indexes the registered storage backends by the home
// mode each one serves.
func StorageBackendsByMode() map[model.HomeMode]storage.Backend {
	out := map[model.HomeMode]storage.Backend{}
	for _, b := range newStorageRegistry().All() {
		out[b.Mode()] = b
	}
	return out
}

// PersonGroups is the groups a person's pods and file listings act with:
// those of their last sign-in, while api.tokens.groupsMaxAge allows.
func PersonGroups(db *store.Store, platform config.Platform) ids.PersonGroups {
	return ids.PersonGroups{People: db.People(store.IDRange{}), MaxAge: platform.API.Tokens.GroupsMaxAge.Duration}
}

// StorageResolver is what every pod of a person mounts (apps, job runs, file
// pods), read from the database: the home, the ready folders of the
// person's groups, the scratch limit and co-location.
func StorageResolver(db *store.Store, platform config.Platform) podstorage.Resolver {
	return podstorage.Resolver{
		Homes: db.Homes(), Folders: db.SharedFolders(),
		Cluster:  store.StorageView{Storage: db.Storage(), Config: platform.Storage.Spec()},
		Groups:   PersonGroups(db, platform),
		Backends: StorageBackendsByMode(),
	}
}

// Bucket is the gateway's view of the backup bucket, or nil when the install
// names none. dbBackups are the server's own SQLite backups, whose copies
// Back up now also makes; empty for a gateway alone (Postgres).
func Bucket(p config.Platform, db *store.Store, dbBackups store.BackupPlan) (*admin.Bucket, error) {
	c := p.Backup.S3
	if c == nil {
		return nil, nil
	}
	t, err := c.Target()
	if err != nil {
		return nil, err
	}
	b := &admin.Bucket{
		Endpoint: c.Endpoint, Name: c.Bucket, Prefix: c.Prefix, Keep: c.Homes.Keep(),
		HomeSnapshots: func(ctx context.Context, ns, owner string) ([]restic.Snapshot, error) {
			return backup.HomeSnapshots(ctx, t, ResticBin(), ns, owner)
		},
	}
	copier := DatabaseCopier(t, db, dbBackups.Keep)
	b.DatabaseCopies, b.FetchDatabase = copier.List, copier.Fetch
	if dbBackups.Dir != "" {
		b.CopyDatabase = copier.CopyRun
	}
	return b, nil
}

// DatabaseCopier copies the database backups to the bucket, keeping as many
// there as on disk.
func DatabaseCopier(t restic.Target, db *store.Store, keep int) backup.DatabaseCopier {
	return backup.DatabaseCopier{Repo: t.Repo(ResticBin(), backup.DatabaseRepo), Facts: db.Facts(), Keep: keep, Dest: t.Dest(backup.DatabaseRepo)}
}

// ResticBin is the restic the javo image carries (on PATH); JAVO_RESTIC
// names another.
func ResticBin() string {
	if b := os.Getenv("JAVO_RESTIC"); b != "" {
		return b
	}
	return "restic"
}

// StoreLimits are the per-person caps of the limits section, for
// store.Store.SetLimits.
func StoreLimits(c config.LimitsCfg) store.Limits {
	return store.Limits{
		Apps: int64(c.Apps), RunningApps: int64(c.RunningApps), Previews: int64(c.Previews), Jobs: int64(c.Jobs),
		RunsPerJob: int64(c.ActiveRunsPerJob), RunsPerPerson: int64(c.ActiveRunsPerPerson),
		APITokens: int64(c.APITokens), PendingPlans: int64(c.PendingPlans),
	}
}

// PersonModels is each person's model list in person mode (ai.identity
// person, AI on): the person_models rows, refreshed in the background from
// the pack's key manager at ai.person.keyManagerURL with the person's token
// from broker for ai.person.service, after personmodels.RefreshAge, with
// ai.person.hiddenModels never offered. Its Service is the one the
// gateway's credential source reads, so both always name the same broker
// service. nil in shared mode or with AI off. In person mode a nil broker
// is an error: config validation requires agentTokens.enabled there, so
// that is a wiring mistake, not a setting.
func PersonModels(c config.AICfg, db *store.Store, broker *agenttoken.Broker) (*personmodels.Source, error) {
	if !c.Enabled || !c.PersonMode() {
		return nil, nil
	}
	if broker == nil {
		return nil, errors.New("ai.identity person: no agent token broker; agentTokens.enabled is required")
	}
	return &personmodels.Source{
		Rows: db.PersonModels(), Pack: PackAPI(c), Tokens: broker,
		Service: c.Person.Service, MaxAge: personmodels.RefreshAge, Hidden: c.Person.HiddenModels,
		Failures: telemetry.NewModelListRefreshes(),
	}, nil
}

// PackAPI is the client of the pack's key manager at ai.person.keyManagerURL
// in person mode (AI on), for the model list and the limit routes
// (gateway.Config.PackAPI); nil in shared mode or with AI off.
func PackAPI(c config.AICfg) *packapi.Client {
	if !c.Enabled || !c.PersonMode() {
		return nil
	}
	return &packapi.Client{BaseURL: c.Person.KeyManagerURL}
}

// AgentPodModels is workspace.Reconciler.PersonModels in person mode: the
// owner's models and default for an agent app's pod, by personmodels.PodModels
// over their stored list and the coding agents' model in force (agent,
// aisettings.AgentModelOf, read at each call), the default first; login
// while the agent is off. nil in shared mode or with AI off. It only reads
// the store; the gateway keeps the list fresh.
func AgentPodModels(c config.AICfg, db *store.Store, agent func(ctx context.Context) (string, error)) func(ctx context.Context, owner string) ([]string, string, error) {
	if !c.Enabled || !c.PersonMode() {
		return nil
	}
	return personmodels.PodModels(db.PersonModels(), c.Person.HiddenModels, agent)
}

// PersonImageModels is workspace.Reconciler.PersonImageModels and the
// gateway's image models in person mode: ai.agent.imageModels, since the
// key manager does not say which models take images. nil in shared mode or
// with AI off.
func PersonImageModels(c config.AICfg) []string {
	if !c.Enabled || !c.PersonMode() {
		return nil
	}
	return c.Agent.ImageModels
}

// JobModels is authn.Authenticator.JobModels in person mode: a job may call
// a model as its owner when it is not deleted and its template sets
// agentModel, and its agent tag is the template's agent. nil in shared mode
// or with AI off, which admits no job.
func JobModels(c config.AICfg, db *store.Store) func(ctx context.Context, job string) (agent string, ok bool, err error) {
	if !c.Enabled || !c.PersonMode() {
		return nil
	}
	return func(ctx context.Context, id string) (string, bool, error) {
		j, err := db.Jobs().Get(ctx, id)
		switch {
		case errors.Is(err, store.ErrNotFound):
			return "", false, nil
		case err != nil:
			return "", false, err
		case !j.DeletedAt.IsZero():
			return "", false, nil
		}
		t, err := db.Templates().Get(ctx, j.Spec.Template)
		switch {
		case errors.Is(err, store.ErrNotFound):
			return "", false, nil
		case err != nil:
			return "", false, err
		case !t.Spec.AgentModel:
			return "", false, nil
		}
		return t.Spec.Agent, true, nil
	}
}
