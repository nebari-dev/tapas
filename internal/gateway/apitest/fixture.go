// Package apitest runs the whole gateway against a test database and a fake
// cluster, for tests that call the HTTP API: New builds the server with the
// Options given, and Fixture signs people in and makes requests.
package apitest

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/nebari-dev/javo/internal/activity"
	"github.com/nebari-dev/javo/internal/audit/lokiread"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nebari-dev/javo/internal/ai/agentproxy"
	"github.com/nebari-dev/javo/internal/capacity/nodes"
	"github.com/nebari-dev/javo/internal/gateway/agenttoken"
	"github.com/nebari-dev/javo/internal/gateway/appcalls"
	"github.com/nebari-dev/javo/internal/gateway/apps"
	"github.com/nebari-dev/javo/internal/gateway/clusterview/kubeview"
	"github.com/nebari-dev/javo/internal/gateway/memories"

	"golang.org/x/crypto/argon2"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	"github.com/nebari-dev/javo/internal/ai"
	"github.com/nebari-dev/javo/internal/ai/aisettings"
	"github.com/nebari-dev/javo/internal/ai/packapi"
	"github.com/nebari-dev/javo/internal/ai/provider"
	"github.com/nebari-dev/javo/internal/approvals"
	"github.com/nebari-dev/javo/internal/auth/local"
	"github.com/nebari-dev/javo/internal/auth/session"
	"github.com/nebari-dev/javo/internal/auth/token"
	"github.com/nebari-dev/javo/internal/authz"
	"github.com/nebari-dev/javo/internal/config"
	"github.com/nebari-dev/javo/internal/connectors"
	"github.com/nebari-dev/javo/internal/connectors/oauth"
	connpolicy "github.com/nebari-dev/javo/internal/connectors/policy"
	"github.com/nebari-dev/javo/internal/connectors/policy/opa"
	connreg "github.com/nebari-dev/javo/internal/connectors/registry"
	"github.com/nebari-dev/javo/internal/connectors/vault"
	"github.com/nebari-dev/javo/internal/core/registry"
	"github.com/nebari-dev/javo/internal/diagnose"
	"github.com/nebari-dev/javo/internal/executor"
	"github.com/nebari-dev/javo/internal/executor/kube"
	"github.com/nebari-dev/javo/internal/ext/authprovider"
	"github.com/nebari-dev/javo/internal/ext/codehost"
	"github.com/nebari-dev/javo/internal/ext/envsource"
	"github.com/nebari-dev/javo/internal/ext/exposure"
	"github.com/nebari-dev/javo/internal/ext/placement"
	"github.com/nebari-dev/javo/internal/features/authlocal"
	"github.com/nebari-dev/javo/internal/features/exposurepath"
	"github.com/nebari-dev/javo/internal/features/exposuresubdomain"
	"github.com/nebari-dev/javo/internal/gateway"
	adminapi "github.com/nebari-dev/javo/internal/gateway/admin"
	gwapprovals "github.com/nebari-dev/javo/internal/gateway/approvals"
	"github.com/nebari-dev/javo/internal/gateway/authn"
	"github.com/nebari-dev/javo/internal/gateway/branding"
	gwconnectors "github.com/nebari-dev/javo/internal/gateway/connectors"
	"github.com/nebari-dev/javo/internal/gateway/gatewaytest"
	"github.com/nebari-dev/javo/internal/gateway/nebi"
	"github.com/nebari-dev/javo/internal/gateway/personmodels"
	"github.com/nebari-dev/javo/internal/gateway/proxy"
	"github.com/nebari-dev/javo/internal/gateway/slackbot"
	"github.com/nebari-dev/javo/internal/gateway/storage"
	"github.com/nebari-dev/javo/internal/gateway/workflows"
	"github.com/nebari-dev/javo/internal/httpx"
	"github.com/nebari-dev/javo/internal/jobs/engine"
	"github.com/nebari-dev/javo/internal/model"
	"github.com/nebari-dev/javo/internal/netprobe"
	"github.com/nebari-dev/javo/internal/secrets"
	"github.com/nebari-dev/javo/internal/sizes"
	"github.com/nebari-dev/javo/internal/storage/podstorage"
	"github.com/nebari-dev/javo/internal/store"
	"github.com/nebari-dev/javo/internal/store/storetest"
	"github.com/nebari-dev/javo/internal/workload"
)

// Fixture is a running gateway: its fake cluster, database, people,
// sessions, tokens and server.
type Fixture struct {
	T      *testing.T
	Client client.Client
	Db     *store.Store
	People *FailablePeople
	Store  *session.DBStore
	Tokens *token.DBStore
	Srv    *gateway.Server
	// AI is the AI settings in force, with Options.AIConfig.
	AI *aisettings.Live
	// Connectors is the connectors, with Options.Connectors; nil while off.
	Connectors *connreg.Registry
	// Vault is the connected accounts, with Options.Connectors.
	Vault *vault.Vault
	// ConnectorPolicy decides connector calls by the rules in
	// Options.ConnectorRules, with Options.Connectors.
	ConnectorPolicy *opa.Engine
	// Revalidator is the gateway's, for a proxy mounted on it.
	Revalidator *authn.Revalidator
	// AppCallTokens mints the call tokens apps get, with Options.AppCalls;
	// nil otherwise.
	AppCallTokens *appcalls.Tokens
	// Approvals is the app approvals service; nil while Options.Approvals
	// is off.
	Approvals *approvals.Service
	// ApprovalCallbacks sends the callbacks it owes apps, to the address
	// Options.AppAddr gives; nil while Options.Approvals is off.
	ApprovalCallbacks *approvals.Callbacks
	// AgentTokens is the gateway's agent token broker, with
	// Options.AgentTokens; nil otherwise (the switch off).
	AgentTokens *agenttoken.Broker
	// PersonModels is the model list source, with Options.PersonPack; nil
	// in shared mode.
	PersonModels *personmodels.Source
	secure       bool
	// o, roles, placement and groupsMaxAge are what New built the gateway
	// with, for the parts a test builds again as the gateway does
	// (jobplans.go).
	o            Options
	roles        config.Roles
	placement    placement.Placement
	groupsMaxAge time.Duration
}

// noneRules are connector policy rules that deny nothing: rules that
// decide nothing at all do not load.
const noneRules = `package tapas.rules.none

# METADATA
# title: Nothing
# description: Never fires.
deny contains rego.metadata.rule() if input.where.connector == "no connector has this name"
`

// Options change how New builds the gateway; the zero value is a gateway
// with local sign-in, the shared namespace and default roles.
type Options struct {
	Secure  bool
	Trusted []netip.Prefix
	Funcs   *interceptor.Funcs
	UiDir   string
	// UI is the built UI as files, in place of UiDir.
	UI fs.FS
	// Branding is the install's look; nil is the built-in one.
	Branding *branding.Branding
	// Analytics is where the UI sends page views; the zero value sends none.
	Analytics config.AnalyticsCfg
	Files     *StubFilesLister
	Logs      kube.PodLogs
	Sizes     sizes.Catalog
	// NoLocal leaves the local provider out, as when auth.local is disabled.
	NoLocal bool
	// Extra providers are registered next to local.
	Extra []authprovider.Provider
	// Now is the gateway's clock; nil means the real one.
	Now func() time.Time
	// Sessions builds the session store in place of the fixture's own, as
	// the server command does; its clock is set to Now.
	Sessions func(*store.Store) *session.DBStore
	// Urls and staleAfter are the platform settings sharing reads.
	Urls         config.URLs
	AllowOneHost bool
	StaleAfter   time.Duration
	// Placement says where apps live; nil is the shared namespace wsNS.
	Placement placement.Placement
	// Roles replaces the default (javo-admins are platform admins, everyone a member).
	Roles *config.Roles
	// Policy, when set, is the stored NetworkPolicy probe result.
	Policy netprobe.State
	// Engines configures the jobs API.
	Engines *engine.Registry
	// Images governs apps that run an image their creator names.
	Images config.ContainerImagesCfg
	// People are signed in before the test starts, each with the login time
	// given (the zero time keeps the real one).
	People []TestPerson
	// Uids is identity.uidRange.
	Uids store.IDRange
	// GroupsMaxAge and maxLifetime are api.tokens; apiDocs is api.docs.enabled.
	GroupsMaxAge time.Duration
	MaxLifetime  time.Duration
	ApiDocs      bool
	// APILimits is api.limits; zero values are the defaults.
	APILimits config.APILimitsCfg
	// Editing is Config.Editing.
	Editing bool
	// Previews is Config.PreviewsEnabled.
	Previews bool
	// Thumbnails is Config.Thumbnails.
	Thumbnails bool
	// PreviewsMax is Config.PreviewsMaxPerApp.
	PreviewsMax int32
	// CodeHosts is Config.CodeHosts.
	CodeHosts *registry.Registry[codehost.Host]
	// NoTrustedAgents is agents.allowTrusted false.
	NoTrustedAgents bool
	// NoDeviceLogin is auth.deviceLogin.enabled false.
	NoDeviceLogin bool
	// JobPlans is connectors.jobs.enabled (Config.JobPlans): off, as by
	// default, the job-connectors action refuses every proposal and
	// approval.
	JobPlans bool
	// AppCalls is connectors.appCalls.enabled (Config.AppCalls): off, as by
	// default, unless set.
	AppCalls bool
	// Workflows is Config.Workflows.
	Workflows workflows.Options
	// Homes, when set, serves every home in place of Files.
	Homes *MemHomes
	// Ready is Config.Ready: nil leaves the gateway always ready.
	Ready func(context.Context) error
	// Idle is the "Stop when idle" policy; the zero value is the chart's
	// (Off by default, 10 minutes to 7 days).
	Idle config.IdleStopCfg
	// Ai, when set, turns the AI features on with this service (all features).
	Ai *ai.Service
	// AIConfig, when set, turns AI on over the AI settings in force
	// (Fixture.AI): this config, with AIConfigKey as its key and providers
	// built by AIBuild, overridden by what admins save. They back the AI
	// service, the agents' endpoint and agent model, unless Ai, AgentModel
	// or Agent.Model say otherwise.
	AIConfig    *config.AICfg
	AIConfigKey string
	AIBuild     func(provider.Config) (provider.Provider, error)
	// Mcp serves /mcp; MCPOAuth is mcp.oauth.
	MCPOAuth config.MCPOAuthCfg
	Mcp      bool
	// Slack is the Slack events endpoint's settings (gateway.Config.Slack).
	Slack slackbot.Config
	// PublicURL is mcp.publicURL, the address agents reach the gateway at.
	PublicURL string
	// Connectors turns connectors on (Fixture.Connectors), with plain http
	// allowed to ConnectorInternalHosts. ConnectorTokens and ConnectorHTTP
	// are Config's.
	Connectors             bool
	ConnectorInternalHosts []string
	ConnectorTokens        connectors.TokenSource
	ConnectorHTTP          *http.Client
	// ConnectorRules is the directory of the rules connector calls are
	// checked against, loaded once; "" is rules that deny nothing.
	ConnectorRules string
	// JobRules gives the gateway the built-in job rule templates
	// (opa.NewJobRules), as the gateway command does with connectors on;
	// without it every job plan answers that its rules cannot be checked.
	JobRules bool
	// AgentModel serves the coding agents' model endpoint.
	AgentModel *agentproxy.Proxy
	// Memory, when set, is the memory store of the agent model endpoint's
	// proxy, default or given, with a recall cache of its own.
	Memory agentproxy.Memory
	// Memories is the store behind /api/memories and MemoriesCache the
	// recall cache a delete forgets; unset, the routes answer that memory is
	// off.
	Memories      memories.Store
	MemoriesCache memories.Forgetter
	// Agent is the admin's agent model and template.
	Agent apps.AgentConfig
	// Usage reads a home's usage and groups tells a person's groups; nil
	// leaves each out of the gateway.
	Usage  storage.HomeUsages
	Groups podstorage.Memberships
	// Storage is the config's storage section; the zero value is defaults.
	Storage model.ClusterStorageSpec
	// Backups is where the database backups are (Config.Backups).
	Backups adminapi.BackupConfig
	// Environments is Config.Environments: nil offers none.
	Environments envsource.Source
	// PublicHost and PixiImage are Config.PublicHost and Config.PixiImage.
	PublicHost, PixiImage string
	// LockAgents is Config.LockAgents (workloads.landlock).
	LockAgents bool
	// AppModels is Config.AppModels (ai.agent.apps).
	AppModels bool
	// Nebi, when set, gives the gateway a nebi.Tokens over it (Nebi on).
	Nebi nebi.TokenSource
	// Limits are the store's per-person caps; the zero value is none.
	Limits store.Limits
	// AppAddr, when set, is where apps' servers listen (the chat routes
	// call it); without it they have no address.
	AppAddr func(ctx context.Context, ref workload.Ref, port int32) (string, error)
	// ChatOff is Config.ChatOff (chat.enabled false).
	ChatOff bool
	// NoChatStartOnHome is chat.startOnHome false: Home starts no chat app.
	NoChatStartOnHome bool
	// ChatUploadBytes is chat.uploadBytes; zero is the default.
	ChatUploadBytes int64
	// Activity is Config.Activity: where the use of apps is recorded.
	Activity *activity.Tracker
	// AgentTokens, when set, turns agentTokens.enabled on: the gateway gets
	// a broker over this minter, sealing with a new key, for the service
	// AgentTokensService, with MaxAge GroupsMaxAge (Fixture.AgentTokens).
	// nil leaves the switch off.
	AgentTokens authprovider.OfflineMinter
	// AgentTokenServices are the services the broker lists with
	// AgentTokens; nil lists AgentTokensService alone.
	AgentTokenServices []agenttoken.Service
	// Frames is Config.Frames, the frames section (defaults not applied).
	Frames config.FramesCfg
	// JobModels is Config.JobModels (person mode); nil admits no job.
	JobModels func(ctx context.Context, job string) (agent string, ok bool, err error)
	// PersonPack turns person mode on, as the gateway command wires it: the
	// gateway gets a model list source (Fixture.PersonModels, Config.PersonModels)
	// over this key manager, with the broker for AIConfig.Person.Service and
	// AIConfig.Person.HiddenModels, and a key manager client
	// (Config.PackAPI) at AIConfig.Person.KeyManagerURL for the limit
	// routes. It needs AIConfig in person mode and AgentTokens with that
	// service. nil is shared mode.
	PersonPack personmodels.Lister
	// InternalHost is Config.InternalHost, the host pods call the gateway at.
	InternalHost string
	// GapReports is gapReports.enabled and GapReviewers its
	// reviewers.groups.
	GapReports   bool
	GapReviewers []string
	// GapRepository is gapReports.github.repository.
	GapRepository string
	// Approvals turns appApprovals.enabled on: the gateway gets
	// Fixture.Approvals, on the fixture's clock.
	Approvals bool
	// AuditPage is audit.page.enabled (Config.AuditPage).
	AuditPage bool
	// AuditRead, AuditService and AuditExport are Config's: the client of
	// the audit route, the broker's service for it, and
	// audit.export.enabled. A nil AuditRead is no audit.read.url.
	AuditRead    *lokiread.Client
	AuditService string
	AuditExport  bool
	// OIDCIssuer is Config.OIDCIssuer (auth.oidc.issuer).
	OIDCIssuer string
}

// AgentTokensService is the one service a fixture's broker lists: Frames,
// open to agents of every scope from read.
var AgentTokensService = agenttoken.Service{
	Name: "frames", Audience: "frames-api", Scope: "openid email frames-audience", MinScope: token.ScopeRead,
}

// New builds a gateway over a test database and a fake cluster.
// objs are seeded first: apps, templates and jobs (*model.App, *model.Template,
// *model.Job) go to the database, any other client.Object to the cluster.
func New(t *testing.T, o Options, objs ...any) *Fixture {
	t.Helper()
	s := runtime.NewScheme()
	if err := corev1.AddToScheme(s); err != nil {
		t.Fatal(err)
	}
	var kobjs []client.Object
	for _, obj := range objs {
		if k, ok := obj.(client.Object); ok {
			kobjs = append(kobjs, k)
		}
	}
	b := fake.NewClientBuilder().WithScheme(s).WithObjects(kobjs...).
		WithIndex(&corev1.Event{}, "involvedObject.name", func(o client.Object) []string {
			return []string{o.(*corev1.Event).InvolvedObject.Name}
		}).
		WithIndex(&corev1.Pod{}, "spec.nodeName", func(o client.Object) []string { return []string{o.(*corev1.Pod).Spec.NodeName} })
	if o.Funcs != nil {
		b = b.WithInterceptorFuncs(*o.Funcs)
	}
	c := b.Build()
	db := storetest.New(t)
	db.SetLimits(o.Limits)
	users := &local.DBUsers{Accounts: db.LocalAccounts()}
	hash, err := aliceHash()
	if err != nil {
		t.Fatal(err)
	}
	if err := users.Add(context.Background(), "alice", hash, []string{"javo-admins"}, false); err != nil {
		t.Fatal(err)
	}
	// The store shares the fixture's clock, so expiry follows the test's time.
	sessions := &session.DBStore{Sessions: db.Sessions(), Now: o.Now}
	if o.Sessions != nil {
		sessions = o.Sessions(db)
		sessions.Now = o.Now
	}
	people := &FailablePeople{People: db.People(o.Uids)}
	for _, p := range o.People {
		p.SignIn(t, db, people)
	}
	gatewaytest.Seed(t, db, objs)
	providers := registry.New[authprovider.Provider]()
	if !o.NoLocal {
		providers.Register(authlocal.New(authlocal.Config{Users: users}))
	}
	for _, p := range o.Extra {
		providers.Register(p)
	}
	var roles config.Roles
	roles.PlatformAdmin.Groups = []string{"javo-admins"}
	if o.Roles != nil {
		roles = *o.Roles
	}
	pl := o.Placement
	if pl == nil {
		pl = SharedPlacement()
	}
	if o.Engines == nil {
		o.Engines = TestEngines()
	}
	policy := &netprobe.Store{Facts: db.Facts()}
	if o.Policy != "" {
		if err := policy.Put(context.Background(), netprobe.Result{State: o.Policy}); err != nil {
			t.Fatal(err)
		}
	}
	tokens := &token.DBStore{Tokens: db.Tokens(), Now: o.Now}
	var api config.APICfg
	api.Tokens.GroupsMaxAge.Duration, api.Tokens.MaxLifetime.Duration, api.Docs.Enabled = o.GroupsMaxAge, o.MaxLifetime, o.ApiDocs
	api.Limits = o.APILimits
	if api.Tokens.GroupsMaxAge.Duration == 0 {
		api.Tokens.GroupsMaxAge.Duration = 30 * 24 * time.Hour
	}
	if o.Idle.MaxMinutes == 0 {
		o.Idle.MinMinutes, o.Idle.MaxMinutes = 10, 7*24*60
	}
	o.Storage.ApplyDefaults()
	var nebiTokens *nebi.Tokens
	if o.Nebi != nil {
		nebiTokens = &nebi.Tokens{Store: db, Source: o.Nebi}
	}
	var live *aisettings.Live
	if o.AIConfig != nil {
		key, err := secrets.NewKey()
		if err != nil {
			t.Fatal(err)
		}
		live = &aisettings.Live{Config: *o.AIConfig, ConfigKey: o.AIConfigKey, DB: db, Seal: key, Build: o.AIBuild}
		if o.Ai == nil {
			o.Ai = &ai.Service{Backend: live.Backend, Budget: Unlimited{}, MaxInputRunes: 20000}
		}
		if o.AgentModel == nil {
			o.AgentModel = &agentproxy.Proxy{Upstream: live.Upstream, MaxRequestBytes: 1 << 20}
		}
		if o.Agent.Model == nil && o.Agent.Set == nil {
			o.Agent.Model, o.Agent.Set = live.AgentModel, live.Agent
		}
	}
	var broker *agenttoken.Broker
	var conns *connreg.Registry
	var vlt *vault.Vault
	var signIn *oauth.Service
	var connPolicy *opa.Engine
	var checker connpolicy.Checker // nil, not a nil *opa.Engine, while off
	if o.Connectors {
		key, err := secrets.NewKey()
		if err != nil {
			t.Fatal(err)
		}
		// As the gateway wires them: the sign-in reads clients from a
		// registry, the vault refreshes through the sign-in, and the
		// registry the API uses drops connections through the vault.
		hc := o.ConnectorHTTP
		if hc == nil {
			hc = httpx.Guard{PublicOnly: true, Internal: o.ConnectorInternalHosts}.Client()
		}
		clients := connreg.New(connreg.Config{DB: db, Seal: key, InternalHosts: o.ConnectorInternalHosts})
		signIn = oauth.New(oauth.Config{
			DB: db, Seal: key, Clients: clients, HTTP: hc, InternalHosts: o.ConnectorInternalHosts,
			PublicURL: o.PublicURL, Now: o.Now,
		})
		vlt = vault.New(vault.Config{DB: db, Seal: key, OAuth: signIn, Now: o.Now})
		conns = connreg.New(connreg.Config{DB: db, Seal: key, InternalHosts: o.ConnectorInternalHosts, Connections: vlt, Check: signIn})
		if o.ConnectorTokens == nil {
			o.ConnectorTokens = vlt
		}
		if o.ConnectorRules == "" {
			o.ConnectorRules = t.TempDir()
			if err := os.WriteFile(filepath.Join(o.ConnectorRules, "none.rego"), []byte(noneRules), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		connPolicy = opa.New(opa.Config{Dir: o.ConnectorRules})
		_ = connPolicy.Reload(context.Background()) // rules that do not load deny: some tests mean that
		checker = connPolicy
	}
	var jobRules connpolicy.JobChecker // nil, not a nil *opa.JobRules, while off
	if o.JobRules {
		r, err := opa.NewJobRules(opa.JobConfig{})
		if err != nil {
			t.Fatal(err)
		}
		jobRules = r
	}
	if o.AgentTokens != nil {
		key, err := secrets.NewKey()
		if err != nil {
			t.Fatal(err)
		}
		services := o.AgentTokenServices
		if services == nil {
			services = []agenttoken.Service{AgentTokensService}
		}
		broker, err = agenttoken.New(agenttoken.Config{
			Services: services, Rows: db.OfflineTokens(), Key: key,
			Minter: o.AgentTokens, MaxAge: api.Tokens.GroupsMaxAge.Duration, Now: o.Now,
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	var personModels *personmodels.Source
	var packAPI *packapi.Client
	if o.PersonPack != nil {
		if broker == nil || o.AIConfig == nil || !o.AIConfig.PersonMode() {
			t.Fatal("apitest: PersonPack needs AIConfig in person mode and AgentTokens")
		}
		personModels = &personmodels.Source{
			Rows: db.PersonModels(), Pack: o.PersonPack, Tokens: broker,
			Service: o.AIConfig.Person.Service, Hidden: o.AIConfig.Person.HiddenModels,
		}
		packAPI = &packapi.Client{BaseURL: o.AIConfig.Person.KeyManagerURL}
	}
	if o.Memory != nil && o.AgentModel != nil {
		o.AgentModel.Memory, o.AgentModel.Recall = o.Memory, agentproxy.NewRecallCache()
	}
	rv := authn.NewRevalidator(providers, sessions, people, 0, o.Now)
	var callTokens *appcalls.Tokens
	if o.AppCalls {
		key, err := secrets.NewKey()
		if err != nil {
			t.Fatal(err)
		}
		callTokens = &appcalls.Tokens{Seal: key}
	}
	var exp exposure.Backend = exposurepath.New(o.Urls)
	if o.Urls.Mode == "subdomain" {
		exp = exposuresubdomain.New(o.Urls)
	}
	// Apps' logs are read through the executor, from the same fake as the
	// job runs', whose pods are found through c.
	var apps executor.Executor
	if o.Logs != nil {
		apps = &kube.Executor{PodLogs: o.Logs}
	}
	runs := &kube.Executor{Client: c}
	if o.Logs != nil {
		runs.PodLogs = o.Logs
	}
	var memoriesAPI *memories.API
	if o.Memories != nil || o.MemoriesCache != nil {
		memoriesAPI = &memories.API{Memories: o.Memories, Cache: o.MemoriesCache}
	}
	var appApprovals *approvals.Service
	var callbacks *approvals.Callbacks
	if o.Approvals {
		appApprovals = &approvals.Service{DB: db, People: people, Now: o.Now}
		resolve := func(context.Context, *model.App, *model.Template) (proxy.Backend, error) {
			return proxy.Backend{}, errors.New("the fixture has no AppAddr")
		}
		if o.AppAddr != nil {
			resolve = proxy.ResolveAt(exp, o.AppAddr)
		}
		callbacks = &approvals.Callbacks{Service: appApprovals, Send: (&gwapprovals.AppPoster{DB: db, Resolve: resolve}).Send}
	}
	srv := gateway.NewServer(gateway.Config{
		Memories: memoriesAPI, Approvals: appApprovals,
		NebiTokens: nebiTokens, Revalidator: rv,
		Tokens: tokens, API: api, IdleStop: o.Idle,
		Usage: o.Usage, Groups: o.Groups, Storage: o.Storage,

		Cluster: kubeview.Of(c), Store: db, Sessions: sessions, Providers: providers,
		People: people, Roles: roles, Now: o.Now,
		Placement: pl, SecureCookies: o.Secure, UIDir: o.UiDir, UI: o.UI, Branding: o.Branding, Analytics: o.Analytics,
		Homes: homesOf(o), TrustedProxies: o.Trusted, Executor: apps, Runs: runs.Runs(), Sizes: o.Sizes, Machines: nodes.Source{Reader: c},
		URLs: o.Urls, Exposure: exp, Sharing: config.SharingCfg{AllowOneHost: o.AllowOneHost}, StaleAfter: o.StaleAfter,
		Diagnose: diagnose.NewEngine(diagnose.DefaultRules()...),
		AI:       o.Ai, AgentModel: o.AgentModel, AISettings: live, Agent: o.Agent, MCP: config.MCPCfg{Enabled: o.Mcp, PublicURL: o.PublicURL, OAuth: o.MCPOAuth}, AIFeatures: config.AIFeatures{Explain: true, Draft: true, Palette: true, Admin: true},
		NetworkPolicy: policy, Engines: o.Engines, ContainerImages: o.Images, Ready: o.Ready, PreviewsEnabled: o.Previews, Editing: o.Editing, Thumbnails: o.Thumbnails, PreviewsMaxPerApp: o.PreviewsMax, CodeHosts: o.CodeHosts, Backups: o.Backups,
		Environments: o.Environments, PublicHost: o.PublicHost, PixiImage: o.PixiImage, LockAgents: o.LockAgents, AppModels: o.AppModels,
		TrustedAgents: !o.NoTrustedAgents, DeviceLoginOff: o.NoDeviceLogin, Connectors: conns,
		ConnectorTokens: o.ConnectorTokens, ConnectorPolicy: checker, JobPolicy: jobRules, JobPlans: o.JobPlans, AppCalls: o.AppCalls, AppCallTokens: callTokens, Workflows: o.Workflows, ConnectorHTTP: o.ConnectorHTTP, ConnectorVault: vlt, ConnectorSignIn: signInOf(signIn),
		AppAddr: o.AppAddr, ChatOff: o.ChatOff, ChatStartOnHome: !o.NoChatStartOnHome, ChatUploadBytes: o.ChatUploadBytes, Activity: o.Activity,
		AgentTokens: broker, JobModels: o.JobModels, Frames: o.Frames, InternalHost: o.InternalHost, GapReports: config.GapReportsCfg{Enabled: &o.GapReports, Reviewers: config.RoleBinding{Groups: o.GapReviewers}, GitHub: config.GapGitHubCfg{Repository: o.GapRepository}},
		PersonModels: personModels, PackAPI: packAPI, Slack: o.Slack, AuditPage: o.AuditPage, AuditRead: o.AuditRead, AuditService: o.AuditService, AuditExport: o.AuditExport, OIDCIssuer: o.OIDCIssuer,
	})
	return &Fixture{Approvals: appApprovals, ApprovalCallbacks: callbacks, AI: live, Connectors: conns, Vault: vlt, ConnectorPolicy: connPolicy, T: t, Client: c, Db: db, People: people, Store: sessions, Tokens: tokens, Srv: srv, Revalidator: rv, AppCallTokens: callTokens, AgentTokens: broker, PersonModels: personModels, secure: o.Urls.SecureCookies(o.Secure),
		o: o, roles: roles, placement: pl, groupsMaxAge: api.Tokens.GroupsMaxAge.Duration}
}

// signInOf keeps a nil sign-in a nil interface.
func signInOf(s *oauth.Service) gwconnectors.SignIn {
	if s == nil {
		return nil
	}
	return s
}

// aliceHash is alice's password as an argon2id hash with the smallest cost
// argon2 allows, made once. The real cost is deliberately slow and almost
// every test signs alice in; local.VerifyPassword reads the cost from the
// hash, so sign-in still runs the real check.
var aliceHash = sync.OnceValues(func() (string, error) {
	salt := make([]byte, 16)
	if _, err := rand.Read(salt); err != nil {
		return "", err
	}
	const memory, time, threads = 8, 1, 1
	key := argon2.IDKey([]byte("alice-password"), salt, time, memory, threads, 32)
	b64 := base64.RawStdEncoding
	return fmt.Sprintf("$argon2id$v=%d$m=%d,t=%d,p=%d$%s$%s", argon2.Version, memory, time, threads, b64.EncodeToString(salt), b64.EncodeToString(key)), nil
})

// homesOf is o.Homes when set, else o.Files.
func homesOf(o Options) storage.Homes {
	if o.Homes != nil {
		return o.Homes
	}
	return Homes(o.Files)
}

// Homes keeps a nil stub a nil interface, so the files route stays out.
func Homes(s *StubFilesLister) storage.Homes {
	if s == nil {
		return nil
	}
	return s
}

// Session is a signed-in browser session of the person with this identity.
func (f *Fixture) Session(id string, groups ...string) *http.Cookie {
	f.T.Helper()
	tok, err := f.Store.Create(context.Background(), session.Session{Principal: authz.Principal{ID: id, Username: strings.SplitN(id, "-", 2)[0], Groups: groups}, Provider: "local", Kind: session.KindUI, RevalidateAt: time.Now().Add(time.Hour)})
	if err != nil {
		f.T.Fatal(err)
	}
	return f.Cookie(tok)
}

// Cookie is the session cookie carrying tok, named as this gateway names it.
func (f *Fixture) Cookie(tok string) *http.Cookie {
	return &http.Cookie{Name: model.CookieName(model.SessionCookieName, f.secure), Value: tok}
}

// Do sends one request to the gateway, with the session cookie c if any.
func (f *Fixture) Do(method, path, body string, c *http.Cookie) *httptest.ResponseRecorder {
	f.T.Helper()
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	if body != "" {
		r.Header.Set("Content-Type", "application/json")
	}
	r.Header.Set(authn.RequestHeader, "1")
	if c != nil {
		r.AddCookie(c)
	}
	w := httptest.NewRecorder()
	f.Srv.ServeHTTP(w, r)
	return w
}

// Decode reads the response body as JSON, failing the test if it is not.
func Decode[T any](t *testing.T, w *httptest.ResponseRecorder) T {
	t.Helper()
	var v T
	if err := json.Unmarshal(w.Body.Bytes(), &v); err != nil {
		t.Fatalf("decode %q: %v", w.Body.String(), err)
	}
	return v
}

// Problem is the JSON of a problem answer.
type Problem struct {
	Title  string `json:"title"`
	Detail string `json:"detail"`
	Status int    `json:"status"`
	Errors []struct {
		Location string `json:"location"`
		Message  string `json:"message"`
	} `json:"errors"`
}

func (p Problem) FieldMessage(loc string) (string, bool) {
	for _, e := range p.Errors {
		if e.Location == loc {
			return e.Message, true
		}
	}
	return "", false
}

type StepJSON struct {
	Type, Status, Reason, Title, What, Todo, Blame, Who string
	Evidence                                            []string
}

type WorkspaceJSON struct {
	Name, DisplayName, Template, Kind, File, FilePath, Phase, URL, Size string
	Steps                                                               []StepJSON
	CanShare                                                            bool
}

func (f *Fixture) LoginFrom(ip, user, pw string) *httptest.ResponseRecorder {
	r := httptest.NewRequest("POST", "/api/auth/local/login", strings.NewReader(`{"username":"`+user+`","password":"`+pw+`"}`))
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set(authn.RequestHeader, "1")
	r.RemoteAddr = ip + ":40000"
	w := httptest.NewRecorder()
	f.Srv.ServeHTTP(w, r)
	return w
}

func (f *Fixture) LoginVia(proxy, client, user, pw string) *httptest.ResponseRecorder {
	r := httptest.NewRequest("POST", "/api/auth/local/login", strings.NewReader(`{"username":"`+user+`","password":"`+pw+`"}`))
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set(authn.RequestHeader, "1")
	r.Header.Set("X-Forwarded-For", client)
	r.RemoteAddr = proxy + ":40000"
	w := httptest.NewRecorder()
	f.Srv.ServeHTTP(w, r)
	return w
}

func SampleTemplateObj(name, kind string) *model.Template {
	t := gatewaytest.Template(name, kind)
	t.Spec.DisplayName = "Streamlit"
	t.Spec.Sample = &model.TemplateSample{Path: "/opt/javo/samples/" + name, Open: "app.py", Title: "Sales explorer"}
	return t
}

func LoginlessTemplate() *model.Template {
	t := gatewaytest.Template("code", "jupyterlab")
	t.Spec.AppLogin = "Disabled"
	return t
}

func JobOnlyTemplate() *model.Template {
	t := gatewaytest.Template("jobs-py", "custom")
	t.Spec.JobOnly = true
	t.Spec.Jobs = &model.TemplateJobs{Engines: []string{"papermill"}, Kernels: []string{"python3"}}
	return t
}

// Apps are the stored apps, deleted ones left out.
func (f *Fixture) Apps() []model.App {
	f.T.Helper()
	all, err := f.Db.Apps().ListAll(context.Background())
	if err != nil {
		f.T.Fatal(err)
	}
	var out []model.App
	for _, a := range all {
		if a.DeletedAt.IsZero() {
			out = append(out, a)
		}
	}
	return out
}

func (f *Fixture) WorkspaceCount() int { return len(f.Apps()) }

// GetWorkspace is owner's stored app with this short name.
func (f *Fixture) GetWorkspace(owner, short string) *model.App {
	f.T.Helper()
	app, err := f.Db.Apps().GetByOwnerName(context.Background(), owner, short)
	if err != nil {
		f.T.Fatalf("get %s: %v", short, err)
	}
	return &app
}

// CodingAgentTemplate is a coding agent's template, "coder": its apps get
// read and write API access by default, and their own tokens carry
// coding-agent caps (agentDeploy and agentModel), which the gateway's
// Authenticator.Agents (apps.AgentTokens) gives on every request while the
// app is private and its owner may use the template.
func CodingAgentTemplate() *model.Template {
	t := AgentTemplate()
	t.Name, t.Spec.DisplayName, t.Spec.Category = "coder", "coder", model.CategoryAgents
	t.Spec.AgentDeploy, t.Spec.AgentModel = true, true
	return t
}

// AppToken is a new token of app's own, of scope, made as the controller
// makes it. app is a seeded app; the token works while app wants a token of
// that scope (its API access).
func (f *Fixture) AppToken(app *model.App, scope token.Scope) string {
	f.T.Helper()
	text, _, err := f.Tokens.Create(context.Background(), model.Actor{System: model.SystemController}, token.Token{
		Name: app.Name, Owner: app.Owner, Scope: scope,
		App: &token.App{Namespace: app.Namespace, Name: app.ObjectName(), Short: app.Name},
	})
	if err != nil {
		f.T.Fatal(err)
	}
	return text
}
