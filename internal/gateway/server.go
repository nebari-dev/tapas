// Package gateway is the single entrypoint: the authenticated REST API,
// the UI's static files and the app proxy.
package gateway

import (
	"context"
	"io"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"path"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/danielgtaylor/huma/v2/adapters/humago"
	"github.com/nebari-dev/javo/internal/actions"
	"github.com/nebari-dev/javo/internal/activity"
	"github.com/nebari-dev/javo/internal/agenthelper"
	"github.com/nebari-dev/javo/internal/ai"
	"github.com/nebari-dev/javo/internal/ai/agentproxy"
	"github.com/nebari-dev/javo/internal/ai/aisettings"
	"github.com/nebari-dev/javo/internal/ai/packapi"
	"github.com/nebari-dev/javo/internal/approvals"
	"github.com/nebari-dev/javo/internal/audit/lokiread"
	"github.com/nebari-dev/javo/internal/auth/session"
	"github.com/nebari-dev/javo/internal/auth/token"
	"github.com/nebari-dev/javo/internal/capacity"
	"github.com/nebari-dev/javo/internal/config"
	"github.com/nebari-dev/javo/internal/connectors"
	"github.com/nebari-dev/javo/internal/connectors/policy"
	connreg "github.com/nebari-dev/javo/internal/connectors/registry"
	"github.com/nebari-dev/javo/internal/connectors/vault"
	ctrljobs "github.com/nebari-dev/javo/internal/controller/jobs"
	"github.com/nebari-dev/javo/internal/controller/workspace"
	"github.com/nebari-dev/javo/internal/core/registry"
	"github.com/nebari-dev/javo/internal/diagnose"
	"github.com/nebari-dev/javo/internal/executor"
	"github.com/nebari-dev/javo/internal/ext/authprovider"
	"github.com/nebari-dev/javo/internal/ext/codehost"
	"github.com/nebari-dev/javo/internal/ext/envsource"
	"github.com/nebari-dev/javo/internal/ext/exposure"
	"github.com/nebari-dev/javo/internal/ext/placement"
	"github.com/nebari-dev/javo/internal/files"
	"github.com/nebari-dev/javo/internal/gateway/admin"
	"github.com/nebari-dev/javo/internal/gateway/agenttoken"
	"github.com/nebari-dev/javo/internal/gateway/appcalls"
	approvalsapi "github.com/nebari-dev/javo/internal/gateway/approvals"
	"github.com/nebari-dev/javo/internal/gateway/apps"
	"github.com/nebari-dev/javo/internal/gateway/audit"
	"github.com/nebari-dev/javo/internal/gateway/authn"
	"github.com/nebari-dev/javo/internal/gateway/branding"
	"github.com/nebari-dev/javo/internal/gateway/calendar"
	"github.com/nebari-dev/javo/internal/gateway/chat"
	"github.com/nebari-dev/javo/internal/gateway/clusterview"
	gwconnectors "github.com/nebari-dev/javo/internal/gateway/connectors"
	"github.com/nebari-dev/javo/internal/gateway/environments"
	"github.com/nebari-dev/javo/internal/gateway/eventhooks"
	"github.com/nebari-dev/javo/internal/gateway/frames"
	"github.com/nebari-dev/javo/internal/gateway/gaps"
	"github.com/nebari-dev/javo/internal/gateway/home"
	"github.com/nebari-dev/javo/internal/gateway/hooks"
	"github.com/nebari-dev/javo/internal/gateway/jobs"
	"github.com/nebari-dev/javo/internal/gateway/memories"
	"github.com/nebari-dev/javo/internal/gateway/namespaces"
	"github.com/nebari-dev/javo/internal/gateway/nebi"
	"github.com/nebari-dev/javo/internal/gateway/personmodels"
	"github.com/nebari-dev/javo/internal/gateway/problem"
	"github.com/nebari-dev/javo/internal/gateway/proxy"
	"github.com/nebari-dev/javo/internal/gateway/ratelimit"
	"github.com/nebari-dev/javo/internal/gateway/secrets"
	"github.com/nebari-dev/javo/internal/gateway/sizing"
	"github.com/nebari-dev/javo/internal/gateway/slackbot"
	"github.com/nebari-dev/javo/internal/gateway/storage"
	"github.com/nebari-dev/javo/internal/gateway/streams"
	"github.com/nebari-dev/javo/internal/gateway/templates"
	"github.com/nebari-dev/javo/internal/gateway/workflowrun"
	"github.com/nebari-dev/javo/internal/gateway/workflows"
	"github.com/nebari-dev/javo/internal/jobs/engine"
	"github.com/nebari-dev/javo/internal/model"
	"github.com/nebari-dev/javo/internal/netprobe"
	"github.com/nebari-dev/javo/internal/plans"
	"github.com/nebari-dev/javo/internal/reasons"
	"github.com/nebari-dev/javo/internal/sizes"
	"github.com/nebari-dev/javo/internal/storage/podstorage"
	"github.com/nebari-dev/javo/internal/store"
	"github.com/nebari-dev/javo/internal/telemetry"
	"github.com/nebari-dev/javo/internal/workload"
)

// CallTracer is broker.CallTracer, declared here because the broker is left
// out of a binary built with the tag local: it starts the span of a
// connector call (telemetry.Calls does).
type CallTracer interface {
	Start(ctx context.Context, a telemetry.CallAttrs) (context.Context, func(telemetry.CallEnd))
}

// Config wires the gateway's dependencies.
type Config struct {
	// Ready, when set, is asked by /readyz; an error means the gateway is not
	// ready to take traffic and its text is the answer.
	Ready func(context.Context) error
	// Cluster reads Pods, Pod events, home claims, nodes and namespaces;
	// nil where apps do not run on a cluster. The gateway never writes
	// apps, templates or jobs to Kubernetes: those are rows of Store.
	Cluster clusterview.View
	// Store holds apps, templates, sharing and jobs. Required: NewServer
	// panics without it.
	Store *store.Store
	// Tokens holds personal API tokens. Required: NewServer panics without it.
	Tokens *token.DBStore
	// API configures tokens (api.tokens) and the docs page (api.docs).
	API      config.APICfg
	Sessions session.Store
	// Providers are the ways to sign in, wired in internal/cli/wiring.
	Providers *registry.Registry[authprovider.Provider]
	// People finds or creates a person at sign-in.
	People authn.People
	// Roles binds groups to roles, for /api/me.
	Roles config.Roles
	// URLs and Sharing say where apps are served and whether one host may
	// carry public sharing.
	URLs    config.URLs
	Sharing config.SharingCfg
	// Exposure decides where apps are served; wired in internal/cli/wiring.
	Exposure exposure.Backend
	// PublicHost (--public-host), PixiImage (environments.pixiImage) and
	// LockAgents (workloads.landlock) fill in the command each app is shown
	// to run, as the controller does.
	PublicHost, PixiImage string
	LockAgents            bool
	// StaleAfter is how long since last login before a person shared with
	// shows as no longer active; zero means never.
	StaleAfter time.Duration
	// OutageGrace is how long a session outlives an unreachable identity
	// provider; zero means 15 minutes. It is used only when Revalidator is nil.
	OutageGrace time.Duration
	// NebiTokens keeps the owner's Nebi token of apps that get one; nil while
	// Nebi is off. Share the one given to proxy.New.
	NebiTokens *nebi.Tokens
	// AgentTokens is the agent token broker; nil while agentTokens.enabled
	// is off, and then no sign-in collects an offline token.
	AgentTokens *agenttoken.Broker
	// JobModels is authn.Authenticator.JobModels: whether a job may call a
	// model as its owner, and its template's agent. nil (shared mode) admits
	// no job.
	JobModels func(ctx context.Context, job string) (agent string, ok bool, err error)
	// PersonModels is each person's model list in person mode (ai.identity
	// person); nil is shared mode, as before. Set, NewServer gives AI its
	// Credentials and AgentModel its Credentials and Models before it serves
	// anything: each person's own token from AgentTokens for
	// PersonModels.Service, their usage tags and their models, with the
	// AISettings model in force as the platform default. AgentTokens is
	// then required.
	PersonModels *personmodels.Source
	// PackAPI is the pack's key manager client in person mode, for
	// GET /api/ai/limit (with the caller's own token) and the admin limits
	// routes (with the signed-in admin's own token); nil in shared mode.
	// NewServer needs it with PersonModels.
	PackAPI *packapi.Client
	// Frames is the frames section, defaults applied.
	Frames config.FramesCfg
	// Activity records the use of apps for "Stop when idle": the chat
	// routes record it on the person's chat app. Share the one given to
	// proxy.New; nil records nothing.
	Activity *activity.Tracker
	// Revalidator asks providers whether a signed-in person is still valid.
	// Share the one given to proxy.New; nil builds one from Providers.
	Revalidator *authn.Revalidator
	// Now is the clock; nil means time.Now.
	Now func() time.Time
	// PreviewsEnabled says the platform lets apps from a GitHub repository
	// turn on previews (the app view reports it as previewsAvailable).
	PreviewsEnabled bool
	// Editing is source.editing.enabled: owners may add
	// editors to apps from a GitHub repository.
	Editing bool
	// Thumbnails lets an app's owner give its card a picture
	// (config thumbnails.enabled). Off, the picture routes are not served and
	// app views carry no thumbnail.
	Thumbnails bool
	// PreviewsMaxPerApp is the platform's cap on previews per app; 0 means
	// model.MaxPreviewMax.
	PreviewsMaxPerApp int32
	// CodeHosts verify the webhook deliveries of previews, served at
	// /hooks/<host id>/<hook id>. Nil serves no webhook.
	CodeHosts *registry.Registry[codehost.Host]
	// Placement decides the namespace of each app; wired in internal/cli/wiring.
	Placement placement.Placement
	// SecureCookies sets the session cookie's Secure flag even when
	// URLs.URLScheme is http; with https it is always set.
	SecureCookies bool
	// TrustedProxies are the peers whose X-Forwarded-For header is believed
	// when finding a client's address (for login rate limits). Empty
	// trusts none.
	TrustedProxies []netip.Prefix
	// UIDir holds the built UI. Empty serves no UI, unless UI is set.
	UIDir string
	// UI is the built UI as files that are not a folder of this machine
	// (javo local serves the ones its binary carries), in place of UIDir.
	// The API docs page reads UIDir only.
	UI fs.FS
	// Slack is the Slack app's events endpoint (slack.enabled and its
	// secrets); its zero value answers 404. Its store, links, name, roles,
	// people and chat are the gateway's.
	Slack slackbot.Config
	// Branding is the install's name, logo, favicon and accent, from
	// branding.Load; nil shows the built-in look.
	Branding *branding.Branding
	// Analytics is where the UI sends page views; the zero value sends none.
	Analytics config.AnalyticsCfg
	// Homes lists home folders for GET /api/files and frees a user's home
	// after an app is created. The gateway command always sets it; nil (only
	// when printing the OpenAPI document or in tests) answers GET /api/files
	// with a server error and frees nothing.
	Homes storage.Homes
	// Executor is what runs the apps and Runs what runs jobs' runs: their
	// logs are read through them. The gateway command always sets both;
	// nil (only when printing the OpenAPI document or in tests) answers
	// the log routes with a server error.
	Executor executor.Executor
	Runs     executor.Executor
	// ChatOff is chat.enabled false: Home is the Apps page and the chat
	// routes refuse.
	ChatOff bool
	// ChatStartOnHome is chat.startOnHome: Home starts a stopped chat app.
	ChatStartOnHome bool
	// ChatUploadBytes is chat.uploadBytes: the most one file uploaded in the
	// chat may be. Zero is the default.
	ChatUploadBytes int64
	// AppAddr is where an app's server listens, for the chat routes; nil
	// means the Executor's Addr (tests set their own).
	AppAddr func(ctx context.Context, ref workload.Ref, port int32) (string, error)
	// Sizes are the admin-defined app sizes; empty offers none and keeps
	// template resources.
	Sizes sizes.Catalog
	// Machines reads the cluster's nodes, so sizes no machine can hold are
	// marked and refused. Required: NewServer panics without it.
	Machines capacity.Source
	// Engines lists the ways a file can run as a job. Required: NewServer
	// panics without it.
	Engines *engine.Registry
	// NetworkPolicy is the stored NetworkPolicy probe result. Creating an
	// app from a template with no login of its own needs it to read
	// Enforced. Required: NewServer panics without it.
	NetworkPolicy netprobe.Reader
	// ContainerImages says whether apps may run an image their creator
	// names (templates with userImage) and from which registries.
	ContainerImages config.ContainerImagesCfg
	// IdleStop is the admin's "Stop when idle" policy.
	IdleStop config.IdleStopCfg
	// Diagnose finds the cause of a failed app; its rules are wired in
	// internal/cli/wiring. Required: NewServer panics without it.
	Diagnose *diagnose.Engine
	// Plans keeps proposed changes until they are approved; nil keeps them
	// in Store with the default lifetime.
	Plans *plans.Service
	// Approvals keeps the approval requests apps ask people to decide
	// (config appApprovals.enabled); nil serves none of its routes.
	Approvals *approvals.Service
	// AI runs the model features; nil when AI is off (no provider exists).
	AI *ai.Service
	// AIFeatures turns single AI features off while AI is on.
	AIFeatures config.AIFeatures
	// InternalHost is the gateway's Service host inside the cluster (such as
	// javo-gateway.javo-system.svc): pods call the API there, since the
	// public address may not be reachable from them. It serves /api/ as the
	// UI host does, and the Frames endpoint; browsers cannot reach it.
	InternalHost string
	// Agent is the admin's agent model ("" while off) and template.
	Agent apps.AgentConfig
	// AgentModel is the coding agents' model endpoint; nil serves none. Only
	// the token of an app whose template has agentModel may call it, and,
	// with AppModels, a regular app's token with model access.
	AgentModel *agentproxy.Proxy
	// AppModels is ai.agent.apps: a regular app's own token may call
	// AgentModel as its owner while its template allows it (modelAccess)
	// and its owner turned it on (App.ModelAccess).
	AppModels bool
	// GapReports is the gapReports section: people report bugs and ask for
	// features at /api/gaps. Off, those routes answer 404.
	GapReports config.GapReportsCfg
	// Memories serves a person's memories at /api/memories; nil registers the
	// routes with memory off, so they answer 404 and say so.
	Memories *memories.API
	// AISettings is the AI settings in force, which platform admins change
	// in Admin > Models; nil while AI is off.
	AISettings *aisettings.Live
	// AIIncludeOwners names app owners in the admin report and its answers.
	AIIncludeOwners bool
	// MCP serves agents at /mcp when enabled.
	MCP config.MCPCfg
	// Connectors is the connectors platform admins add; nil while
	// connectors are off (connectors.enabled), when their routes answer 409.
	Connectors *connreg.Registry
	// ConnectorTokens gives connector calls their bearer; nil means nobody
	// is connected, so no connector tool is offered.
	ConnectorTokens connectors.TokenSource
	// ConnectorPolicy is the rules every connector call is checked against;
	// nil denies every connector call.
	ConnectorPolicy policy.Checker
	// JobPlans is connectors.jobs.enabled: coding agents may propose, and
	// owners approve, plans for jobs that call connectors (Q88). False
	// refuses both; jobs approved already keep running.
	JobPlans bool
	// AppCalls is connectors.appCalls.enabled: apps may call connectors as the
	// person using them, with their owner's approved list (#551).
	AppCalls bool
	// AppCallTokens opens the call tokens apps call with; the app proxy
	// mounted with Apps mints them with the same key (appcalls.Minter).
	// nil refuses every call.
	AppCallTokens *appcalls.Tokens
	// Workflows is workflows.enabled with the catalogue and registry
	// shared workflows use; off answers 404 on every workflow route.
	Workflows workflows.Options
	// JobPolicy decides a job's connector calls by the job's own rules; nil
	// (a binary built with the tag local, or connectors off) denies every
	// job call that has rules.
	JobPolicy policy.JobChecker
	// CallTrace starts a span per connector call; nil (a binary built with
	// the tag local, or connectors off) traces nothing.
	CallTrace CallTracer
	// ConnectorVault is the connected accounts (the same vault as
	// ConnectorTokens in production); nil while connectors are off.
	ConnectorVault *vault.Vault
	// ConnectorSignIn signs people in at connectors' vendors; nil while
	// connectors are off and in a binary built with the tag local.
	ConnectorSignIn gwconnectors.SignIn
	// ConnectorHTTP reaches connectors: the guarded client (httpx.Guard
	// with connectors.internalHosts). nil is one that allows no internal
	// host.
	ConnectorHTTP *http.Client
	// TrustedAgents is agents.allowTrusted: owners may let their coding
	// agents act without asking, unless a platform admin switched it off.
	TrustedAgents bool
	// DeviceLoginOff is auth.deviceLogin.enabled false: no device login
	// routes and no /llms.txt.
	DeviceLoginOff bool
	// Storage is the platform config's storage section, defaults applied,
	// for GET /api/storage and the admin storage report.
	Storage model.ClusterStorageSpec
	// Usage reads how full a home is for GET /api/storage?usage=true; nil
	// leaves usage out. Groups tells a person's groups for the group folders
	// listed there and in /api/files; nil means none.
	Usage  storage.HomeUsages
	Groups podstorage.Memberships
	// Backups is where the database backups are, for the admin's Backups page.
	Backups admin.BackupConfig
	// AuditPage is audit.page.enabled: the audit events are served at
	// /api/audit/events, and /api/info says so.
	AuditPage bool
	// AuditRead is the client of the audit route, which answers every
	// application's audit events; nil with no audit.read.url, and then only
	// Tapas's own are read. AuditService is audit.read.service, the service
	// of AgentTokens that a person's token for the route is minted for.
	AuditRead    *lokiread.Client
	AuditService string
	// AuditExport is audit.export.enabled: with every application's events
	// come how many of Tapas's own were not sent yet.
	AuditExport bool
	// OIDCIssuer is auth.oidc.issuer, "" without it: a subject in the audit
	// events is a person's at this issuer.
	OIDCIssuer string
	// Environments is the environment manager apps and jobs may pick a pixi
	// environment from; nil offers none (wired in internal/cli/wiring).
	Environments envsource.Source
}

// Server routes /api/ to the API, /healthz, the UI at /, and any handler
// mounted later with Handle (for example the app proxy at /u/).
type Server struct {
	// API is the huma API so other features can register operations on
	// it. Every /api route needs a session unless it is in publicRoutes.
	API huma.API
	mux *http.ServeMux
	// handler is mux behind the request body deadline.
	handler http.Handler
	// exp and uiHost send requests for another host to apps.
	exp    exposure.Backend
	uiHost string
	// internalHost serves /api/ and /mcp like uiHost (Config.InternalHost).
	internalHost string
	apps         http.Handler
	// old redirects the path addresses apps had before urls.mode became
	// subdomain; nil in path mode.
	old *oldAppAddresses
	// ui is the built UI's files (nil without one): on one host they are
	// never an app's root request.
	ui http.FileSystem
	// https says the install is served over TLS, so its hosts get HSTS.
	https bool
	// refreshes is the sign-in's keeper in person mode; nil otherwise.
	refreshes *refreshingKeeper
	// slack answers the Slack app's events.
	slack *slackbot.Handler
}

// NewServer builds the gateway with the API, health check and UI.
// It panics when Store, Engines, NetworkPolicy, Tokens or Machines is missing: a gateway
// without them would refuse every request that needs them, so a wiring
// mistake must stop the start-up.
func NewServer(cfg Config) *Server {
	if cfg.Store == nil || cfg.Engines == nil || cfg.NetworkPolicy == nil || cfg.Tokens == nil || cfg.Machines == nil || cfg.Diagnose == nil {
		panic("gateway.NewServer: Config.Store, Config.Engines, Config.NetworkPolicy, Config.Tokens, Config.Machines and Config.Diagnose are required")
	}
	apiMux := http.NewServeMux()
	hc := huma.DefaultConfig(model.ProductName, "v1alpha1")
	hc.OpenAPIPath = "/api/openapi"
	hc.DocsPath = ""
	hc.SchemasPath = ""
	hc.CreateHooks = nil // no $schema links: no extra public routes
	hc.Security = authn.RequireSession
	hc.Components.SecuritySchemes = map[string]*huma.SecurityScheme{
		authn.SessionScheme: {Type: "apiKey", In: "cookie", Name: model.CookieName(model.SessionCookieName, true),
			Description: "Set at sign-in. Over plain http (urls.scheme http without --secure-cookies) it is " + model.SessionCookieName + "."},
		authn.BearerScheme: {Type: "http", Scheme: "bearer", Description: "A personal API token (" + token.Prefix + "...), " +
			"created under Settings. A read token may only GET; tokens cannot manage tokens."},
	}
	hc.Transformers = append(hc.Transformers, problem.Sanitize)
	api := humago.New(apiMux, hc)
	api.UseMiddleware(authn.WorkloadTokensReadOnly(api), authn.HomeReadsGuard(api))

	if cfg.Providers == nil {
		cfg.Providers = registry.New[authprovider.Provider]()
	}
	if cfg.Revalidator == nil {
		cfg.Revalidator = authn.NewRevalidator(cfg.Providers, cfg.Sessions, cfg.People, cfg.OutageGrace, cfg.Now)
	}
	now := cfg.Now
	if now == nil {
		now = time.Now
	}
	var pack *packLimits // the pack's limits; nil in shared mode
	if cfg.PersonModels != nil {
		wirePersonMode(cfg)
		pack = wirePersonLimits(cfg, now)
		cfg.Agent.Person = personAgentModels(
			modelCredentials{Tokens: cfg.AgentTokens, Service: cfg.PersonModels.Service, Source: cfg.PersonModels},
			agentModel(cfg.Agent.Model))
	}
	trust := apps.TrustPolicy{Config: cfg.TrustedAgents, DB: cfg.Store}
	a := &authn.Authenticator{
		Providers: cfg.Providers, People: cfg.People, Roles: cfg.Roles, Sessions: cfg.Sessions,
		Secure: cfg.URLs.SecureCookies(cfg.SecureCookies), Limiter: ratelimit.NewLogin(now), Trusted: cfg.TrustedProxies,
		Clock: cfg.Now, Revalidator: cfg.Revalidator, Tokens: cfg.Tokens, GroupsMaxAge: cfg.API.Tokens.GroupsMaxAge.Duration,
		Apps: apps.AppTokenWanted(cfg.Store), Jobs: jobs.JobTokenWanted(cfg.Store), Agents: apps.AgentTokens(cfg.Store, ctrljobs.PeopleAccess{People: cfg.People, Roles: cfg.Roles}, trust, now),
		JobModels: cfg.JobModels, RunModels: runModels(cfg),
	}
	// A nil broker stays a nil interface: a typed nil would make every
	// sign-in read the person and log agent_token.collect_failed.
	var refreshes *refreshingKeeper
	if cfg.AgentTokens != nil {
		a.OfflineTokens = cfg.AgentTokens
		// Person mode: a sign-in also refreshes the person's model list.
		if cfg.PersonModels != nil {
			refreshes = &refreshingKeeper{OfflineKeeper: cfg.AgentTokens, Source: cfg.PersonModels, Service: cfg.PersonModels.Service}
			a.OfflineTokens = refreshes
		}
	}
	if cfg.AppModels {
		a.AppModels = apps.AppModels(cfg.Store, ctrljobs.PeopleAccess{People: cfg.People, Roles: cfg.Roles})
	}
	mux := http.NewServeMux()
	a.Register(api, mux)
	if cfg.Branding == nil {
		cfg.Branding = branding.Default()
	}
	cfg.Branding.Register(api, mux)
	registerAnalytics(api, cfg.Analytics)
	nss := namespaces.New(cfg.Placement, cfg.Cluster)
	var listings *storage.Listings
	if cfg.Homes != nil {
		listings = storage.NewListings(cfg.Homes, now)
		cfg.Homes = listings
		// A person using the UI may open the picker any moment: keep their home open.
		a.Active = cfg.Homes.Touch
	}
	sz := sizing.Rules{Sizes: cfg.Sizes, Machines: cfg.Machines, Roles: cfg.Roles}
	envs := &environments.API{Source: cfg.Environments, IDToken: a.IDToken}
	envs.Register(api)
	if cfg.Plans == nil {
		cfg.Plans = &plans.Service{DB: cfg.Store, Now: cfg.Now}
	}
	limits := cfg.API.Limits.WithDefaults()
	logStreams := streams.New(limits.StreamsPerPerson)
	// One bound on decoding uploaded pictures: app cards and report screenshots.
	decodes := ratelimit.NewConcurrent(limits.ThumbnailDecodes)
	run := workspace.Platform{Exposure: cfg.Exposure, PublicHost: cfg.PublicHost, PixiImage: cfg.PixiImage, LockAgents: cfg.LockAgents}
	cb := newConnectorBroker(cfg)
	jobsAPI := &jobs.API{DB: cfg.Store, Namespaces: nss, Rules: sz, Runs: cfg.Runs, Homes: cfg.Homes, Engines: cfg.Engines, Environments: envs, Streams: logStreams}
	// Report a gap: its report-gap action joins the plan catalog, so an
	// agent's report is filed once the person approves it.
	gapsAPI := &gaps.API{DB: cfg.Store, Off: !cfg.GapReports.IsEnabled(), Reviewers: cfg.GapReports.Reviewers, Repository: cfg.GapReports.GitHub.Repository, Roles: cfg.Roles, People: cfg.People, Decodes: decodes, Now: now}
	wf := &workflows.API{DB: cfg.Store, Roles: cfg.Roles, Homes: cfg.Homes, Jobs: jobsAPI, URLs: cfg.URLs, Options: cfg.Workflows}
	// Folder uploads, and the files of a create-app plan, are bound by api.limits.
	st := &storage.API{
		DB: cfg.Store, Spec: cfg.Storage, Cluster: cfg.Cluster, Sizes: cfg.Sizes, Namespaces: nss, Roles: cfg.Roles,
		Usage: cfg.Usage, Groups: cfg.Groups, Now: now, Upload: uploadLimits(cfg), UploadReadTimeout: limits.UploadReadTimeout.Duration,
	}
	ws := apps.New(apps.Config{
		Run:   run,
		Store: cfg.Store, Cluster: cfg.Cluster, Namespaces: nss, Homes: cfg.Homes, Folders: st, Sizing: sz, Exposure: cfg.Exposure,
		Logs: cfg.Executor, NetworkPolicy: cfg.NetworkPolicy, Images: cfg.ContainerImages, Tokens: cfg.Tokens,
		IdleStop: cfg.IdleStop, Diagnose: cfg.Diagnose, Environments: envs,
		NebiTokens: cfg.NebiTokens, IDToken: a.IDToken,
		PreviewsEnabled: cfg.PreviewsEnabled, Editing: cfg.Editing, Thumbnails: cfg.Thumbnails, PreviewsMaxPerApp: cfg.PreviewsMaxPerApp,
		Now: now, URLs: cfg.URLs, CodeHosts: cfg.CodeHosts, Trust: trust, AppModels: cfg.AppModels,
		Plans: cfg.Plans, AI: cfg.AI, AIFeatures: cfg.AIFeatures, AIIncludeOwners: cfg.AIIncludeOwners,
		People: cfg.People, Sharing: cfg.Sharing, StaleAfter: cfg.StaleAfter,
		Streams: logStreams, Decodes: decodes, Agent: cfg.Agent, Limit: limitOf(pack),
		ExtraActions: slices.Concat(connectorActions(cb, cfg.Roles, agentTokensOf(cfg)),
			jobActions(cb, cfg.Roles, jobsAPI, runsOnKubernetes(cfg.Runs), cfg.JobPlans, ratelimit.NewBuckets()),
			appActions(cb, cfg.Roles, cfg.Store, cfg.AppCalls, ratelimit.NewBuckets()),
			[]actions.Action{gapsAPI.Action(), wf.ImportAction()}),
	})
	ws.Register(api)
	(&secrets.API{DB: cfg.Store, Roles: cfg.Roles}).Register(api)
	(&home.API{Layouts: cfg.Store.HomeLayouts(), EmbedApps: home.EmbedSource(cfg.URLs, cfg.Exposure) != ""}).Register(api)
	if cfg.Memories != nil {
		cfg.Memories.Register(api)
	} else {
		(&memories.API{}).Register(api)
	}
	adminAPI := &admin.API{Workspaces: ws, DB: cfg.Store, People: cfg.People, Roles: cfg.Roles, Now: now, Backups: cfg.Backups, Cluster: cfg.Cluster, Logs: cfg.Executor, AI: cfg.AISettings, Trust: trust}
	if pack != nil { // as a.OfflineTokens above: a nil one stays a nil interface
		adminAPI.Limits = pack
	}
	adminAPI.Register(api)
	auditAPI := &audit.API{
		Enabled: cfg.AuditPage, Roles: cfg.Roles, Rows: cfg.Store.Audit(), Platform: newAuditReader(cfg, now),
		Names:   auditNames{People: cfg.People, DB: cfg.Store, Issuer: cfg.OIDCIssuer},
		Refused: telemetry.NewAuditExport().ReadRefused, Now: now,
	}
	if cfg.AuditExport {
		auditAPI.Waiting = cfg.Store.AuditExport().Stats
	}
	auditAPI.Register(api)
	(&templates.API{DB: cfg.Store, Roles: cfg.Roles, Run: run, Idle: cfg.IdleStop}).Register(api)
	mountConnectors(api, cfg)
	(&calendar.API{Reader: calendarReader(cb), CallerOf: pageCaller(cfg.Roles), PublicURL: cfg.MCP.PublicURL, Now: cfg.Now}).Register(api)
	(&frames.API{Reader: framesReader(cb, framesOn(cfg)), CallerOf: framesPageCaller(cfg.Roles, agentTokensOf(cfg))}).Register(api)
	chatAddr := cfg.AppAddr
	if chatAddr == nil && cfg.Executor != nil {
		chatAddr = cfg.Executor.Addr
	}
	var chatHomes chat.Homes
	if cfg.Homes != nil {
		chatHomes = cfg.Homes
	}
	chatAPI := &chat.API{
		DB: cfg.Store, Off: cfg.ChatOff, StartOnHome: cfg.ChatStartOnHome, Roles: cfg.Roles, Addr: chatAddr, Activity: cfg.Activity, Streams: logStreams, Models: cfg.Agent.Models,
		Homes: chatHomes, Usage: cfg.Usage, Namespaces: nss, UploadLimit: cfg.ChatUploadBytes, UploadReadTimeout: limits.UploadReadTimeout.Duration,
		RequestCap: requestCap(cfg.AgentModel), Frames: framesOn(cfg), OwnSignInOnly: ws.OwnSignInOnly,
	}
	if runsOnKubernetes(cfg.Runs) {
		// Elsewhere no network policy holds what a channel's app reaches.
		chatAPI.StartChannel = ws.StartChannel
	}
	chatAPI.Register(api)
	gapsAPI.Chats = chatAPI
	gapsAPI.Register(api)
	st.Register(api)
	storage.RegisterFiles(api, listings, nss, st)

	(&authn.TokensAPI{Store: cfg.Tokens, Roles: cfg.Roles, Apps: cfg.Store.Apps(), MaxLifetime: cfg.API.Tokens.MaxLifetime.Duration, Now: now, Docs: cfg.API.Docs.Enabled, Audit: cfg.AuditPage}).Register(api)
	// As a.OfflineTokens above: a nil broker stays a nil interface.
	access := &authn.AgentAccessAPI{People: cfg.People, Roles: cfg.Roles, AllAI: cfg.PersonModels != nil}
	if cfg.AgentTokens != nil {
		access.Broker = cfg.AgentTokens
	}
	access.Register(api)
	if !cfg.DeviceLoginOff {
		(&authn.DeviceAPI{
			DB: cfg.Store, Tokens: cfg.Tokens, MaxLifetime: cfg.API.Tokens.MaxLifetime.Duration, PublicURL: cfg.MCP.PublicURL,
			Limiter: ratelimit.NewBuckets(), Now: now,
		}).Register(api)
	}
	jobsAPI.Register(api)
	questions := &workflowrun.API{DB: cfg.Store, People: cfg.Store.People(store.IDRange{}), Limiter: ratelimit.NewBuckets(), Now: cfg.Now}
	questions.Register(api)
	registerAppCallConsents(api, cfg, cb)
	if cfg.Approvals != nil {
		(&approvalsapi.API{Service: cfg.Approvals, Apps: cfg.Store.Apps()}).Register(api)
	}
	if cfg.Connectors != nil {
		wf.Connectors = cfg.Connectors
	}
	if cfg.JobPolicy != nil {
		wf.JobPolicy = cfg.JobPolicy
	}
	wf.Register(api)

	slack := cfg.Slack
	slack.DB, slack.PublicURL, slack.Product = cfg.Store, cfg.MCP.PublicURL, cfg.Branding.ShortName()
	// A sender's message runs as them, as a personal token of theirs does,
	// in their own chat: the browser's path.
	slack.Roles, slack.Persons, slack.Chat, slack.Plans, slack.Questions = cfg.Roles, a, chatAPI, ws, questions
	bot := slackbot.New(slack)
	mux.Handle("POST "+slackbot.Route, bot)
	mux.HandleFunc("POST "+slackbot.InteractionsRoute, bot.Interactions)
	if cfg.CodeHosts != nil {
		mux.Handle("POST "+hooks.Route, &hooks.Receiver{
			DB: cfg.Store, Hosts: cfg.CodeHosts, Trusted: cfg.TrustedProxies, Limiter: ratelimit.NewBuckets(), Now: now,
		})
	}
	if w := cfg.Workflows; w.Enabled && w.Events.Enabled {
		mux.Handle("POST "+eventhooks.Route, &eventhooks.Receiver{
			DB: cfg.Store, Trusted: cfg.TrustedProxies, Limiter: ratelimit.NewBuckets(), Limit: w.Events.Limit, Now: now,
			Lookups: make(chan struct{}, eventhooks.MaxLookups),
		})
	}
	if cfg.Exposure != nil && cfg.Exposure.SeparateHost() {
		mux.Handle("GET "+proxy.TicketRoute, &proxy.Tickets{
			Apps: &proxy.AppLookup{DB: cfg.Store}, Sessions: cfg.Sessions,
			Exposure: cfg.Exposure, URLs: cfg.URLs, Roles: cfg.Roles, Now: now, Revalidator: cfg.Revalidator,
			Secure: cfg.URLs.SecureCookies(cfg.SecureCookies), Limiter: ratelimit.NewBuckets(), Branding: cfg.Branding,
		})
	}
	if p := cfg.AgentModel; p != nil {
		// A job's token is admitted only in person mode (the proxy has
		// Credentials), for a job JobModels admitted (spec T2, Q44); a
		// workflow run's token in either mode, as RunModels admits it.
		p.Caller = func(ctx context.Context) (string, bool) {
			ok := authn.ViaAgentModelToken(ctx) || authn.ViaRunModelToken(ctx) || (p.Credentials != nil && authn.ViaModelJobToken(ctx))
			return authn.User(ctx).ID, ok
		}
		p.App = authn.AppOf
		p.Register(apiMux)
	}
	// A regular app's own token with model access (ai.agent.apps) is
	// admitted too, as its owner; its calls never touch the owner's
	// memories, which the people it is shared with could read back.
	if p := cfg.AgentModel; p != nil && cfg.AppModels {
		agents := p.Caller
		p.Caller = func(ctx context.Context) (string, bool) {
			person, ok := agents(ctx)
			return person, ok || authn.ViaAppModelToken(ctx)
		}
		p.NoMemory = func(ctx context.Context) bool { return !authn.ViaAgentModelToken(ctx) && authn.ViaAppModelToken(ctx) }
		calls := ratelimit.NewBuckets()
		p.Limit = func(ctx context.Context) (time.Duration, bool) {
			if authn.ViaAgentModelToken(ctx) || !authn.ViaAppModelToken(ctx) {
				return 0, true
			}
			return calls.Take(ratelimit.Bucket{Key: authn.AppOf(ctx), Spec: appModelRate})
		}
	}
	// A workflow run's prompts may hold other people's answers: its calls
	// never touch its owner's memories either.
	if p := cfg.AgentModel; p != nil {
		others := p.NoMemory
		p.NoMemory = func(ctx context.Context) bool {
			return authn.ViaRunModelToken(ctx) || others != nil && others(ctx)
		}
	}
	var srv *Server
	openApps := openApp(a, func() http.Handler { return srv.apps })
	apiMux.Handle(agenthelper.OpenRoute+"{app}", openApps)
	apiMux.Handle(agenthelper.OpenRoute+"{app}/{path...}", openApps)
	mux.Handle("/api/", noSniff(authn.SameOrigin(a.RequireUser(catalogFallback(apiMux)))))
	// An app's calls take a call token only: not the API's sign-in.
	mux.Handle("POST "+appcalls.Route, noSniff(appCallsHandler(cfg, cb)))
	// The clone steps of app pods read the repositories Tapas keeps with
	// each app's clone token, not a person's sign-in.
	mux.Handle(apps.RepoClonePath, noSniff(apps.RepoClone(cfg.Store)))
	// People reach the code of apps they may edit with Git, as themselves.
	mux.Handle(apps.CodePath, noSniff(apps.CodeSignIn(cfg.Branding.ShortName(), a.RequireUser(ws.Code()))))
	docs := apiDocs(cfg.API.Docs.Enabled, cfg.UIDir)
	mux.Handle("GET "+apiDocsRoute, docs)
	mux.Handle("GET /api/docs", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !cfg.API.Docs.Enabled {
			docs.ServeHTTP(w, r)
			return
		}
		http.Redirect(w, r, apiDocsRoute, http.StatusMovedPermanently)
	}))
	if cfg.MCP.Enabled {
		mountMCP(mux, api.OpenAPI(), ws.DescribeActions(), a, cfg, cb)
	}
	if !cfg.DeviceLoginOff {
		mux.Handle("GET "+llmsRoute, noSniff(a.WithOrigin(llmsHandler(cfg.MCP.PublicURL))))
	}
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) })
	// /readyz is what the pod waits on before it gets traffic; /healthz only
	// says the process is alive.
	mux.Handle("GET /readyz", readiness(cfg.Ready, now))
	var ui http.FileSystem
	switch {
	case cfg.UI != nil:
		ui = http.FS(cfg.UI)
	case cfg.UIDir != "":
		ui = http.Dir(cfg.UIDir)
	}
	if ui != nil {
		mux.Handle("/", uiHandler(ui, cfg.Branding.ImageOrigins(), home.EmbedSource(cfg.URLs, cfg.Exposure), cfg.Analytics.Origin()))
	}
	// App requests on the UI host (/u/) carry the app's own uploads; only
	// the platform's routes get the body deadline.
	bodies := bodyDeadline(limits.BodyReadTimeout.Duration, mux)
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, appsPath) {
			mux.ServeHTTP(w, r)
			return
		}
		bodies.ServeHTTP(w, r)
	})
	srv = &Server{API: api, mux: mux, handler: handler, exp: cfg.Exposure, uiHost: cfg.URLs.UIHost, internalHost: cfg.InternalHost, https: cfg.URLs.URLScheme() == "https", ui: ui, refreshes: refreshes, slack: bot,
		old: newOldAppAddresses(cfg.URLs, cfg.Exposure)}
	return srv
}

// appModelRate is how often one app may call the model as its owner,
// whoever uses it: the gateway sees the app's server, not its visitors. A
// visitor's question is one or a few calls and each takes seconds to answer,
// so 30 at once serve several visitors asking together, or a page that asks
// for a row each, and one every 2 seconds keeps a busy app going. A loop or a
// crowd spends at most 30 calls a minute of its owner's money after that.
// Each gateway replica counts on its own.
var appModelRate = ratelimit.Spec{Every: 2 * time.Second, Burst: 30}

// readyFor is how long one answer of the readiness check is reused.
const readyFor = time.Second

// readiness serves /readyz: ready asked at most once per readyFor, however
// many probes come, and a fixed answer, since the route is public and the
// error may name the database's internals (they are logged instead).
func readiness(ready func(context.Context) error, now func() time.Time) http.Handler {
	var mu sync.Mutex
	var until time.Time
	var last error
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if ready != nil {
			mu.Lock()
			if t := now(); !t.Before(until) {
				if last = ready(r.Context()); last != nil {
					slog.Warn("not ready", "err", last)
				}
				until = t.Add(readyFor)
			}
			err := last
			mu.Unlock()
			if err != nil {
				http.Error(w, "not ready", http.StatusServiceUnavailable)
				return
			}
		}
		w.WriteHeader(http.StatusOK)
	})
}

// appsPath is where apps are served on the UI host when they have no host
// of their own.
const appsPath = "/u/"

// Handle mounts h at pattern (http.ServeMux syntax).
func (s *Server) Handle(pattern string, h http.Handler) { s.mux.Handle(pattern, h) }

// RunSlack takes up, until ctx ends, the Slack events a gateway took and
// did not finish answering (it stopped meanwhile). With Slack off it
// returns at once.
func (s *Server) RunSlack(ctx context.Context) { s.slack.Run(ctx) }

// Apps mounts the app proxy. When apps have their own host it answers every
// request for that host and none for the UI's; otherwise it serves /u/ on the
// UI host.
func (s *Server) Apps(h http.Handler) {
	s.apps = h
	if !s.exp.SeparateHost() {
		s.mux.Handle(appsPath, h)
	}
}

// hsts pins a host to https for a year. It names no subdomains: other hosts
// of the organisation's domain are not the gateway's to pin.
const hsts = "max-age=31536000"

// gatewayHeaders are set on every answer of the gateway itself (not an
// app's): no sniffing, no referrer to other origins, a browsing context of
// its own, framing by the same origin only, and no powerful features but
// the microphone, for the chat's voice input, on the UI's own origin only.
var gatewayHeaders = map[string]string{
	"X-Content-Type-Options":     "nosniff",
	"Referrer-Policy":            "same-origin",
	"Cross-Origin-Opener-Policy": "same-origin",
	"X-Frame-Options":            "SAMEORIGIN",
	"Permissions-Policy":         "camera=(), microphone=(self), geolocation=(), payment=(), usb=()",
}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if s.https {
		w.Header().Set("Strict-Transport-Security", hsts)
	}
	// Before the apps: the old apps host may be the new apps domain itself,
	// which no app's address is.
	if s.old != nil && s.old.redirect(w, r) {
		return
	}
	if s.apps != nil && (s.forApps(r) || s.appAtRoot(r)) {
		s.apps.ServeHTTP(w, r)
		return
	}
	if p := r.URL.Path; p != "/u" && !strings.HasPrefix(p, "/u/") {
		h := w.Header()
		for k, v := range gatewayHeaders {
			h.Set(k, v)
		}
		// API answers are personal: never kept in a browser or shared cache.
		// A route that needs another policy sets its own.
		if strings.HasPrefix(p, "/api/") {
			h.Set("Cache-Control", "no-store")
		}
	}
	s.handler.ServeHTTP(w, r)
}

// forApps is true for a request that arrived on the apps' host. The UI and
// its API never answer there, so an app cannot be handed the UI's origin. On
// the internal host, /api/ and /mcp (which the agent helper calls) are the
// gateway's (Q38). The other exception is the
// health check: a probe sends the pod's address as Host,
// which is neither host, so /healthz and /readyz are the gateway's unless they name an app.
func (s *Server) forApps(r *http.Request) bool {
	if !s.exp.SeparateHost() {
		return false
	}
	_, isApp := s.exp.Match(r)
	if s.internalHost != "" && (strings.HasPrefix(r.URL.Path, "/api/") || r.URL.Path == "/mcp") {
		if h, _, err := net.SplitHostPort(r.Host); (err == nil && strings.EqualFold(h, s.internalHost)) || strings.EqualFold(r.Host, s.internalHost) {
			return false
		}
	}
	if s.uiHost != "" {
		if strings.EqualFold(r.Host, s.uiHost) {
			return false
		}
		return isApp || (r.URL.Path != "/healthz" && r.URL.Path != "/readyz")
	}
	return isApp
}

// rootClaimer is the app proxy (proxy.New): it says whether a request
// outside /u/ is a root request of an app, one its page sent for an absolute
// path.
type rootClaimer interface{ ClaimsRoot(r *http.Request) bool }

// appAtRoot is true, when apps share the UI host, for a root request of an
// app (rootClaimer) for a path the gateway does not serve itself: not a
// route of its own (any method), not /api or /u, not a file of the built UI
// and not a navigation, since the web UI routes its own pages in the browser
// and the server cannot tell which paths those are. Requests without Fetch
// Metadata are never an app's here, for the same reason.
func (s *Server) appAtRoot(r *http.Request) bool {
	c, ok := s.apps.(rootClaimer)
	if !ok || s.exp == nil || s.exp.SeparateHost() {
		return false
	}
	if mode := r.Header.Get("Sec-Fetch-Mode"); mode == "" || mode == "navigate" {
		return false
	}
	p := path.Clean("/" + r.URL.Path)
	if p == "/" || p == "/index.html" || p == "/api" || p == "/u" || strings.HasPrefix(p, "/api/") || strings.HasPrefix(p, "/u/") {
		return false
	}
	if s.ui != nil && isFile(s.ui, p) {
		return false
	}
	for _, m := range []string{r.Method, http.MethodGet, http.MethodPost} {
		q := *r
		q.Method = m
		if _, pattern := s.mux.Handler(&q); pattern != "" && pattern != "/" {
			return false
		}
	}
	return c.ClaimsRoot(r)
}

// catalogFallback answers requests that match no route (the mux's own 404
// and 405) with a problem whose text comes from the catalog, keeping the
// status and the Allow header the mux sets.
func catalogFallback(mux *http.ServeMux) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h, pattern := mux.Handler(r)
		if pattern != "" {
			mux.ServeHTTP(w, r)
			return
		}
		rec := &statusOnly{header: http.Header{}}
		h.ServeHTTP(rec, r)
		code := reasons.MsgNoSuchAddress
		if rec.status == http.StatusMethodNotAllowed {
			code = reasons.MsgMethodNotAllowed
		}
		if allow := rec.header.Get("Allow"); allow != "" {
			w.Header().Set("Allow", allow)
		}
		problem.Write(w, rec.status, reasons.Msg(code))
	})
}

// statusOnly keeps a handler's status and headers and drops its body.
type statusOnly struct {
	header http.Header
	status int
}

func (s *statusOnly) Header() http.Header { return s.header }

func (s *statusOnly) Write(b []byte) (int, error) {
	if s.status == 0 {
		s.status = http.StatusOK
	}
	return len(b), nil
}

func (s *statusOnly) WriteHeader(code int) {
	if s.status == 0 {
		s.status = code
	}
}

func noSniff(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		next.ServeHTTP(w, r)
	})
}

// bodyDeadline gives a request with a body d to send all of it; a client
// that sends it slower is cut off instead of holding the connection. The
// deadline ends once the body is read, so the answer may take as long as it
// needs, and requests without a body (log streams, websocket upgrades) get
// none: a read deadline left on the connection would end them.
func bodyDeadline(d time.Duration, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Body == nil || r.Body == http.NoBody || r.Header.Get("Upgrade") != "" {
			next.ServeHTTP(w, r)
			return
		}
		rc := http.NewResponseController(w)
		if err := rc.SetReadDeadline(time.Now().Add(d)); err != nil {
			next.ServeHTTP(w, r)
			return
		}
		// A body left unread keeps the deadline: the server reads the rest
		// after the handler, and must not wait forever for it either. The
		// server sets its own deadlines again for the connection's next
		// request.
		r.Body = &deadlineBody{ReadCloser: r.Body, done: func() { _ = rc.SetReadDeadline(time.Time{}) }}
		next.ServeHTTP(w, r)
	})
}

// deadlineBody calls done once its body has been read to the end.
type deadlineBody struct {
	io.ReadCloser
	done func()
	once sync.Once
}

func (b *deadlineBody) Read(p []byte) (int, error) {
	n, err := b.ReadCloser.Read(p)
	if err == io.EOF {
		b.once.Do(b.done)
	}
	return n, err
}

// serviceTokens is what the gateway needs of the agent token broker
// (*agenttoken.Broker): a person's token for one of its services.
type serviceTokens interface {
	Token(ctx context.Context, r agenttoken.Request) (agenttoken.Issued, error)
}

// framesOn reports whether agents reach Frames, through the connector broker
// as the built-in Frames connector: Frames, the MCP endpoint, connectors and
// agent tokens are all on. Config loading refuses Frames without the others.
func framesOn(cfg Config) bool {
	return cfg.Frames.Enabled && cfg.MCP.Enabled && cfg.Connectors != nil && cfg.AgentTokens != nil
}

// agentTokensOf is cfg's agent token broker as an interface: nil, not a
// typed nil, while agent tokens are off.
func agentTokensOf(cfg Config) serviceTokens {
	if cfg.AgentTokens == nil {
		return nil
	}
	return cfg.AgentTokens
}

// uploadLimits is api.limits' bounds on a folder upload, which the files of
// a create-app plan share.
func uploadLimits(cfg Config) files.UploadLimits {
	l := cfg.API.Limits.WithDefaults()
	return files.UploadLimits{Bytes: l.UploadBytes, Entries: l.UploadFiles}
}

// requestCap is the most one request to the agents' model may be, or zero
// when the gateway serves no such model.
func requestCap(p *agentproxy.Proxy) int64 {
	if p == nil {
		return 0
	}
	return p.MaxRequestBytes
}
