package servercmd

import (
	"bytes"
	"context"
	"fmt"
	"io/fs"
	"net"
	"net/http"
	"net/netip"
	"os"
	"os/signal"
	"path"
	"strings"
	"syscall"
	"time"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
	"github.com/tink-crypto/tink-go/v2/tink"

	"github.com/nebari-dev/javo/internal/activity"
	"github.com/nebari-dev/javo/internal/ai/agentproxy"
	"github.com/nebari-dev/javo/internal/ai/aisettings"
	"github.com/nebari-dev/javo/internal/approvals"
	"github.com/nebari-dev/javo/internal/auth/local"
	"github.com/nebari-dev/javo/internal/auth/token"
	"github.com/nebari-dev/javo/internal/authz"
	"github.com/nebari-dev/javo/internal/cli/wiring"
	"github.com/nebari-dev/javo/internal/config"
	"github.com/nebari-dev/javo/internal/connectors"
	connreg "github.com/nebari-dev/javo/internal/connectors/registry"
	"github.com/nebari-dev/javo/internal/connectors/vault"
	"github.com/nebari-dev/javo/internal/core/registry"
	"github.com/nebari-dev/javo/internal/ext/authprovider"
	"github.com/nebari-dev/javo/internal/features/authlocal"
	"github.com/nebari-dev/javo/internal/frames"
	"github.com/nebari-dev/javo/internal/gateway"
	"github.com/nebari-dev/javo/internal/gateway/admin"
	"github.com/nebari-dev/javo/internal/gateway/agenttoken"
	"github.com/nebari-dev/javo/internal/gateway/appcalls"
	gwapprovals "github.com/nebari-dev/javo/internal/gateway/approvals"
	"github.com/nebari-dev/javo/internal/gateway/apps"
	"github.com/nebari-dev/javo/internal/gateway/authn"
	"github.com/nebari-dev/javo/internal/gateway/branding"
	"github.com/nebari-dev/javo/internal/gateway/memories"
	"github.com/nebari-dev/javo/internal/gateway/proxy"
	"github.com/nebari-dev/javo/internal/gateway/workflows"
	"github.com/nebari-dev/javo/internal/httpx"
	"github.com/nebari-dev/javo/internal/memory"
	"github.com/nebari-dev/javo/internal/model"
	"github.com/nebari-dev/javo/internal/plans"
	"github.com/nebari-dev/javo/internal/podfiles"
	"github.com/nebari-dev/javo/internal/sizes"
	"github.com/nebari-dev/javo/internal/store"
	"github.com/nebari-dev/javo/internal/telemetry"
	"github.com/nebari-dev/javo/internal/templates"
)

// RBAC for the gateway (make rbac renders config/rbac/gateway; the Helm
// chart's Roles must grant the same rules, test/helm checks it). Apps,
// templates, sharing and jobs are rows of the database: the gateway writes
// nothing about them to Kubernetes.
// Accounts, sessions and API tokens are rows of the database. The only
// Secrets are the gateway's sessions key and the secrets' fingerprint key in
// the release namespace, read by name and made on the first start (create
// cannot be narrowed by name; nothing changes or deletes a Secret).
// +kubebuilder:rbac:groups="",resources=secrets,verbs=get,resourceNames=javo-sessions-key;javo-secret-fingerprint-key;javo-backup-password
// +kubebuilder:rbac:groups="",resources=secrets,verbs=create
// File picker pods: created, read, reaped and released; their events and
// the owner's home claim are read, and so are the pods of runs and apps.
// Each file pod's password is a Secret the gateway creates (create only, by
// the marker above; it never reads one there) and the pod owns.
// +kubebuilder:rbac:groups="",resources=pods,verbs=get;list;create;delete
// +kubebuilder:rbac:groups="",resources=events,verbs=list
// +kubebuilder:rbac:groups="",resources=persistentvolumeclaims,verbs=get
// App logs: the API reads the app container log (and the claim and pod
// events above) of the caller's own app.
// +kubebuilder:rbac:groups="",resources=pods/log,verbs=get
// Namespaces: when apps live in per-person namespaces the gateway finds them by
// the label the controller puts on each.
// +kubebuilder:rbac:groups="",resources=namespaces,verbs=get;list
// Nodes, read only, into a cache trimmed to their allocatable CPU and
// memory: they mark the sizes no machine can hold.
// +kubebuilder:rbac:groups="",resources=nodes,verbs=get;list;watch

// gatewayOptions are the gateway's own flags; the ones it shares with the
// controller are in commonFlags.
type gatewayOptions struct {
	listen, uiDir, filesImage, templatesDir string
	// internalHost is the gateway's Service host, for pods calling the API.
	internalHost string
	// sessionsKeySecret names the Secret in the release namespace with the
	// key the sessions' provider tokens are sealed with; sessionsKeyCreate
	// makes it.
	sessionsKeySecret string
	sessionsKeyCreate bool
	filesIdleAfter    time.Duration
	trustedProxies    []string
	proxySecretFile   string
	secure            bool
	// backups are the server's own SQLite backups, set by javo server; the
	// gateway alone (Postgres) has none of its own.
	backups store.BackupPlan
	// carried is set by `javo local` and nil otherwise.
	carried *carried
}

// carried is what the gateway is given in place of flags and folders by a
// binary that carries its files and serves one person on their own
// machine (`javo local`). It is the one thing the gateway does
// differently there, and every field's zero value is what `javo server`
// does.
type carried struct {
	// listener is the loopback port already listened on, in place of
	// --listen.
	listener net.Listener
	// ui is the built UI in place of --ui-dir, and templates the built-in
	// template files in place of --templates-dir.
	ui, templates fs.FS
	// link signs the one account in through a link.
	link *authlocal.Link
	// ready is called once, when everything is set up, with the handler
	// about to be served, and returns the one to serve.
	ready func(http.Handler) http.Handler
}

func (o *gatewayOptions) register(f *pflag.FlagSet) {
	f.StringVar(&o.listen, "listen", ":8080", "address to listen on")
	f.StringVar(&o.uiDir, "ui-dir", "/ui", "directory with the built UI")
	f.StringVar(&o.internalHost, "internal-host", "", "the gateway's Service host inside the cluster (such as javo-gateway.javo-system.svc): /api/ answers there as on the UI host, for pods whose public address is out of reach")
	f.StringVar(&o.filesImage, "files-image", defaultFilesImage, "rclone image for file picker pods, pinned by digest")
	f.DurationVar(&o.filesIdleAfter, "files-idle-after", 10*time.Minute,
		"how long a user's file picker pod is kept after their last request from the UI")
	f.StringVar(&o.templatesDir, "templates-dir", "", "directory of built-in template files (*.yaml) to install into the database at start")
	f.StringSliceVar(&o.trustedProxies, "trusted-proxies", nil,
		"CIDRs of reverse proxies whose X-Forwarded-For is believed for the client address (login rate limits)")
	f.StringVar(&o.proxySecretFile, "trusted-proxy-secret-file", "",
		"file holding the secret trusted proxies send in "+gateway.ProxySecretHeader+"; set, X-Forwarded-For is believed only on requests that carry it")
	f.BoolVar(&o.secure, "secure-cookies", false, "mark the session cookie Secure even when urls.scheme is http (it always is with https)")
	f.StringVar(&o.sessionsKeySecret, "sessions-key-secret", "", "Secret in the release namespace whose key \"key\" holds the 32-byte key that seals each session's identity provider tokens in the database, read at start; empty: a key made at start, so a restart signs everyone out")
	f.BoolVar(&o.sessionsKeyCreate, "sessions-key-create", false, "make the --sessions-key-secret Secret, immutable with a new random key, when it does not exist; never changed afterwards")
}

func NewGateway() *cobra.Command {
	var common commonFlags
	var opts gatewayOptions
	var runnerImage string
	cmd := &cobra.Command{
		Use:   "gateway",
		Short: "Serve the API, the UI and the app proxy",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			ctx, stop := signal.NotifyContext(cmd.Context(), os.Interrupt, syscall.SIGTERM)
			defer stop()
			sent, err := common.observe(ctx)
			if err != nil {
				return err
			}
			defer sent()
			platform, err := common.load(ctx)
			if err != nil {
				return err
			}
			db, err := common.openDB(ctx, platform)
			if err != nil {
				return err
			}
			defer db.Close()
			if err := needsCluster(platform, "javo gateway"); err != nil {
				return err
			}
			return opts.run(ctx, &common, platform, db, nil)
		},
	}
	common.register(cmd.Flags())
	opts.register(cmd.Flags())
	cmd.Flags().StringVar(&runnerImage, "runner-image", "", "unused: the controller builds job pods")
	_ = cmd.Flags().MarkDeprecated("runner-image", "the gateway no longer renders jobs")
	return cmd
}

// run serves on db until ctx ends, for apps that run on host, or on the
// cluster when host is nil.
func (o *gatewayOptions) run(ctx context.Context, common *commonFlags, platform config.Platform, db *store.Store, host *wiring.Host) error {
	trusted, err := parseTrustedProxies(o.trustedProxies)
	if err != nil {
		return err
	}
	appSizes, err := sizes.Load(common.sizesFile)
	if err != nil {
		return err
	}
	look, err := branding.Load(platform.Branding)
	if err != nil {
		return err
	}
	pl := wiring.Placement(platform)
	on, err := o.parts(ctx, common, platform, db, pl, host)
	if err != nil {
		return err
	}
	var own carried
	if o.carried != nil {
		own = *o.carried
	}
	builtin := own.templates
	if builtin == nil && o.templatesDir != "" {
		builtin = os.DirFS(o.templatesDir)
	}
	if builtin != nil {
		if err := templates.Sync(ctx, db, builtin); err != nil {
			return fmt.Errorf("install built-in templates: %w", err)
		}
	}
	bkt, err := wiring.Bucket(platform, db, o.backups)
	if err != nil {
		return err
	}
	workflowBundles, err := wiring.WorkflowBundles(platform)
	if err != nil {
		return err
	}
	sessionsKey := on.sessionsKey
	sessions := wiring.Sessions(platform, db, sessionsKey)
	// Webhook secrets are sealed with the same key (each bound to its hook),
	// so a copy of the database cannot sign deliveries.
	db.SetHookKey(sessionsKey)
	tokens := &token.DBStore{Tokens: db.Tokens()}
	go sessions.RunJanitor(ctx, platform.Sessions.SweepEvery.Duration)
	go tokens.RunJanitor(ctx, platform.Sessions.SweepEvery.Duration, apps.AppTokenWanted(db))
	go authn.RunDeviceJanitor(ctx, db, platform.Sessions.SweepEvery.Duration)
	// The audit export switch is recorded by every replica at start; the
	// loop runs only with audit.export.enabled.
	auditParts, err := wiring.Audit(ctx, platform, db)
	if err != nil {
		return err
	}
	if auditParts.Exporter != nil {
		go auditParts.Exporter.Run(ctx, auditExportEvery)
	}
	var outageGrace time.Duration
	var issuer string
	if oidc := platform.Auth.OIDC; oidc != nil {
		outageGrace, issuer = oidc.OutageGrace.Duration, oidc.Issuer
	}
	fp := on.fingerprinter
	conns, err := wiring.Connectors(ctx, platform.Connectors, db, sessionsKey, on.sessionsKeyLasting, platform.MCP.PublicURL, look.ShortName())
	if err != nil {
		return err
	}
	var connTokens connectors.TokenSource
	// A span per connector call, while connectors are on.
	var callTrace gateway.CallTracer
	if conns.Vault != nil {
		connTokens = conns.Vault
		callTrace = telemetry.NewCalls()
		go vault.RunStateJanitor(ctx, db, platform.Sessions.SweepEvery.Duration)
	}
	aiLive := wiring.AISettings(platform.AI, db, sessionsKey)
	aiSvc, err := wiring.AIService(ctx, platform.AI, aiLive, db, fp)
	if err != nil {
		return err
	}
	// Memory is built here when it is on. Recall, learning and the memories
	// API take the service from this point. The start check runs beside start and
	// keeps retrying with a growing wait until mem0 answers, so a mem0 that is
	// down is logged and never holds the gateway back.
	// mem stays a nil interface while memory is off: a nil *memory.Service
	// inside it would look like a service to the proxy.
	var mem agentproxy.Memory
	var cache *agentproxy.RecallCache
	var memoriesAPI *memories.API
	if svc := wiring.Memory(platform.Memory, on.memoryKey); svc != nil {
		mem, cache = svc, agentproxy.NewRecallCache()
		memoriesAPI = &memories.API{Memories: svc, Cache: cache}
		go memory.WaitReady(ctx, svc, platform.Memory.URL)
	}
	probeFrames(ctx, platform)
	proposals := &plans.Service{DB: db}
	go proposals.RunJanitor(ctx, time.Minute)
	go apps.TrustJanitor{DB: db, Policy: apps.TrustPolicy{Config: platform.Agents.TrustedAllowed(), DB: db}, Now: time.Now}.Run(ctx, time.Minute)
	exp := wiring.Exposure(platform)
	workloads := on.apps
	// App approvals: expiry and the sweep each minute, and callbacks to the
	// apps that asked, sent to them as the app proxy reaches them.
	var appApprovals *approvals.Service
	if platform.AppApprovals.Enabled {
		appApprovals = &approvals.Service{DB: db, People: on.people}
		go appApprovals.RunJanitor(ctx, time.Minute)
		poster := &gwapprovals.AppPoster{DB: db, Resolve: proxy.ResolveAt(exp, workloads.Addr)}
		go (&approvals.Callbacks{Service: appApprovals, Send: poster.Send}).Run(ctx, 5*time.Second)
	}
	providers := wiring.AuthProviders(platform, &local.DBUsers{Accounts: db.LocalAccounts()}, own.link)
	people := on.people
	revalidator := authn.NewRevalidator(providers, sessions, people, outageGrace, nil)
	// One keeper for the API (create, start) and the app proxy, so they
	// share its throttle.
	nebi := wiring.NebiTokens(platform, db)
	// Use of each app is kept in memory and written every
	// activity.FlushEvery, never per request; the controller reads the
	// latest any replica wrote. The app proxy and the chat routes record it.
	used := activity.NewTracker(nil)
	go used.Run(ctx, db.Apps(), activity.FlushEvery)
	slack := slackConfig(platform.Slack)
	// Call tokens are sealed with the sessions key, which every replica has:
	// the proxy of one mints what the call route of another opens.
	callTokens := &appcalls.Tokens{Seal: sessionsKey}
	srv, err := newGateway(ctx, withAudit(gateway.Config{
		Cluster:           on.cluster,
		Store:             db,
		Tokens:            tokens,
		API:               platform.API,
		Exposure:          exp,
		PublicHost:        common.publicHost,
		PixiImage:         platform.Environments.PixiImage,
		LockAgents:        wiring.LockAgents(platform),
		Providers:         providers,
		Revalidator:       revalidator,
		People:            people,
		Roles:             platform.Roles,
		URLs:              platform.URLs,
		Sharing:           platform.Sharing,
		StaleAfter:        platform.Identity.StaleAfter.Duration,
		Sessions:          sessions,
		Placement:         pl,
		SecureCookies:     o.secure,
		TrustedProxies:    trusted,
		UIDir:             o.uiDir,
		UI:                own.ui,
		Branding:          look,
		Analytics:         platform.Analytics,
		Homes:             on.homes,
		Usage:             on.usage,
		Groups:            wiring.PersonGroups(db, platform),
		Storage:           platform.Storage.Spec(),
		Executor:          workloads,
		Runs:              on.runs,
		PreviewsEnabled:   platform.Source.Previews.Enabled,
		Editing:           platform.Source.Editing.Enabled,
		Thumbnails:        platform.Thumbnails.Enabled,
		PreviewsMaxPerApp: platform.Source.Previews.MaxPerApp,
		CodeHosts:         wiring.CodeHosts(platform),
		Sizes:             appSizes,
		Machines:          on.machines,
		Engines:           wiring.Engines(),
		ContainerImages:   platform.ContainerImages,
		IdleStop:          platform.IdleStop,
		NetworkPolicy:     on.policy,
		Ready:             db.Ready,
		Backups: admin.BackupConfig{
			Engine: common.database.Engine, Dir: o.backups.Dir, Schedule: o.backups.Schedule, Keep: o.backups.Keep, Bucket: bkt,
		},
		Diagnose:        wiring.DiagnoseEngine(),
		Plans:           proposals,
		Approvals:       appApprovals,
		AI:              aiSvc,
		Memories:        memoriesAPI,
		AgentModel:      wiring.AgentModel(ctx, platform.AI, aiLive, mem, cache, platform.Memory.RecallTimeout.Duration),
		AppModels:       platform.AI.Agent.Apps,
		AISettings:      aiLive,
		InternalHost:    on.internalHost,
		Agent:           apps.AgentConfig{Model: agentModelOf(aiLive), Set: agentSetOf(aiLive), More: platform.AI.Agent.Models, Images: platform.AI.Agent.ImageModels, Template: platform.AI.Agent.Template},
		AIFeatures:      platform.AI.Features,
		AIIncludeOwners: platform.AI.Admin.IncludeOwners,
		MCP:             platform.MCP,
		Connectors:      conns.Registry,
		ConnectorTokens: connTokens,
		ConnectorPolicy: conns.Policy,
		JobPolicy:       conns.JobPolicy,
		JobPlans:        platform.Connectors.Jobs.Enabled,
		AppCalls:        platform.Connectors.AppCalls.Enabled,
		AppCallTokens:   callTokens,
		// The catalogue comes with the store's catalogue (#319); until
		// then publishing answers 503.
		Workflows: workflows.Options{
			Enabled: platform.Workflows.Enabled, Bundles: workflowBundles, Environments: os.DirFS(path.Join(podfiles.ImageDir, "envs")), Fingerprints: fp,
			Sources: workflows.NewSources(platform.Workflows.Imports.AllowHosts), GitHub: githubTokens(conns.Registry, connTokens),
			Events: workflows.EventOptions{
				Enabled: platform.Workflows.Events.Enabled,
				Limit:   store.EventLimit{Runs: platform.Workflows.Events.RunsPerHour, Per: time.Hour},
			},
		},
		CallTrace:       callTrace,
		ConnectorVault:  conns.Vault,
		ConnectorSignIn: conns.SignIn,
		ConnectorHTTP:   httpx.Guard{PublicOnly: true, Internal: platform.Connectors.InternalHosts}.Client(),
		TrustedAgents:   platform.Agents.TrustedAllowed(),
		DeviceLoginOff:  !platform.Auth.DeviceLogin.IsEnabled(),
		Environments:    wiring.EnvironmentSource(platform),
		NebiTokens:      nebi,
		Frames:          platform.Frames,
		OIDCIssuer:      issuer,
		Activity:        used,
		ChatOff:         !platform.Chat.IsEnabled(),
		GapReports:      platform.GapReports,
		ChatStartOnHome: platform.Chat.StartsOnHome(),
		ChatUploadBytes: platform.Chat.UploadLimit(),
		Slack:           slack,
	}, platform.Audit, auditParts), platform, sessionsKey, defaultAgentTokenRuns)
	if err != nil {
		return err
	}
	// Slack's messages under way are handed on before the gateway ends.
	slackCtx, stopSlack := context.WithCancel(ctx)
	slackEnded := make(chan struct{})
	go func() {
		defer close(slackEnded)
		srv.RunSlack(slackCtx)
	}()
	defer func() {
		stopSlack()
		<-slackEnded
	}()
	srv.Apps(proxy.New(proxy.Config{
		Store: db, Sessions: sessions, Activity: used,
		Exposure: exp, Roles: platform.Roles, URLs: platform.URLs, Sharing: platform.Sharing, Revalidator: revalidator,
		NebiTokens: nebi, SecureCookies: o.secure, Branding: look,
		Resolve: proxy.ResolveAt(exp, workloads.Addr),
		// Every replica has the sessions key, so any of them reads the
		// route cookie another one set.
		Seal: sessionsKey,
		// Only where each app has an origin of its own (appcalls.Possible).
		CallHeaders: (&appcalls.Minter{
			Enabled: platform.Connectors.AppCalls.Enabled && conns.Registry != nil && appcalls.Possible(authz.OriginOf(exp, platform.Sharing.AllowOneHost)),
			Tokens:  callTokens, PublicURL: platform.MCP.PublicURL,
		}).Headers,
	}))
	var handler http.Handler = srv
	if o.proxySecretFile != "" {
		secret, err := readProxySecret(o.proxySecretFile)
		if err != nil {
			return err
		}
		handler = gateway.RequireProxySecret(secret, srv)
	}
	if own.ready != nil {
		handler = own.ready(handler)
	}
	return serve(ctx, o.listen, own.listener, telemetry.Handler(handler))
}

// withAudit is cfg with what the gateway serves the audit events from: the
// audit section and the parts built from it.
func withAudit(cfg gateway.Config, c config.AuditCfg, parts wiring.AuditParts) gateway.Config {
	cfg.AuditPage, cfg.AuditExport = c.Page.IsEnabled(), c.Export.Enabled
	cfg.AuditRead, cfg.AuditService = parts.Read, parts.Service
	return cfg
}

// auditExportEvery is how often the audit export loop sends the waiting
// rows.
const auditExportEvery = 5 * time.Second

// probeFrames checks Frames beside start when Frames is on: frames.ready or
// frames.unreachable. It never holds start: the check runs on its own, and
// its client gives up at frames.timeout.
func probeFrames(ctx context.Context, platform config.Platform) {
	if !wiring.FramesOn(platform) {
		return
	}
	f := platform.Frames
	go func() { _ = frames.Probe(ctx, f.URL, &http.Client{Timeout: f.Timeout.Duration}) }()
}

// agentTokenRuns is when the broker's janitor sweeps and how Purge waits
// for the minter; a test makes them short.
type agentTokenRuns struct {
	janitorFirst, janitorEvery time.Duration
	purge                      agenttoken.PurgeOptions
}

// defaultAgentTokenRuns are Q72's, Q75's and Q110's values.
var defaultAgentTokenRuns = agentTokenRuns{
	janitorFirst: agenttoken.JanitorFirst, janitorEvery: agenttoken.JanitorEvery,
}

// startAgentTokens builds the agent token broker when agentTokens.enabled
// and starts its janitor in every replica (Q75, Q106); a missing setting
// fails start, naming it (Journey 10). With the switch off it answers nil
// and starts Purge, which ends the tokens collected while the switch was
// on (Q41). Neither holds start: both run beside it, as memory.Probe does
// (Q43), so an identity provider that does not answer never keeps the
// gateway from serving.
func startAgentTokens(ctx context.Context, platform config.Platform, db *store.Store, key tink.AEAD, providers *registry.Registry[authprovider.Provider], runs agentTokenRuns) (*agenttoken.Broker, error) {
	broker, err := wiring.AgentTokenBroker(platform, db, key, providers)
	if err != nil {
		return nil, err
	}
	if broker != nil {
		go broker.RunJanitor(ctx, runs.janitorFirst, runs.janitorEvery)
		return broker, nil
	}
	go func() {
		_ = agenttoken.Purge(ctx, db.OfflineTokens(), key, wiring.OfflineMinter(providers), runs.purge)
	}()
	return nil, nil
}

// newGateway builds the gateway over cfg. It is where the agent token
// broker reaches the gateway: startAgentTokens over cfg.Providers gives
// cfg.AgentTokens, nil with the switch off (and Purge started beside
// start). Person mode is wired here too, since it needs the broker: the
// model list source, the jobs that may call a model and the key manager
// client for the limit routes; all stay nil in shared mode.
func newGateway(ctx context.Context, cfg gateway.Config, platform config.Platform, key tink.AEAD, runs agentTokenRuns) (*gateway.Server, error) {
	agentTokens, err := startAgentTokens(ctx, platform, cfg.Store, key, cfg.Providers, runs)
	if err != nil {
		return nil, err
	}
	cfg.AgentTokens = agentTokens
	if cfg.PersonModels, err = wiring.PersonModels(platform.AI, cfg.Store, agentTokens); err != nil {
		return nil, err
	}
	cfg.JobModels = wiring.JobModels(platform.AI, cfg.Store)
	cfg.PackAPI = wiring.PackAPI(platform.AI)
	return gateway.NewServer(cfg), nil
}

// minProxySecret is the shortest proxy secret accepted: it must not be
// guessable by the traffic it keeps out.
const minProxySecret = 32

// readProxySecret reads the trusted proxies' secret, without surrounding
// white space.
func readProxySecret(path string) ([]byte, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("--trusted-proxy-secret-file: %w", err)
	}
	b = bytes.TrimSpace(b)
	if len(b) < minProxySecret {
		return nil, fmt.Errorf("--trusted-proxy-secret-file: the secret has %d characters, want at least %d", len(b), minProxySecret)
	}
	return b, nil
}

// parseTrustedProxies parses CIDRs such as 10.42.0.1/32.
func parseTrustedProxies(in []string) ([]netip.Prefix, error) {
	out := make([]netip.Prefix, 0, len(in))
	for _, s := range in {
		p, err := netip.ParsePrefix(strings.TrimSpace(s))
		if err != nil {
			return nil, fmt.Errorf("--trusted-proxies: %q is not a CIDR such as 10.42.0.1/32", s)
		}
		out = append(out, p.Masked())
	}
	return out, nil
}

// defaultFilesImage is rclone 1.75.2, pinned by digest. Its known advisories
// and the mitigations that make them acceptable are in DEPENDENCIES.md.
const defaultFilesImage = "rclone/rclone:1.75.2@sha256:2687085f718d3c628f7fdfb77c52a1d344332aed543110bb88088f2c70d43eb5"

// serve runs h on addr, or on l when it is already listened on, until ctx
// ends, then drains for up to 10s.
func serve(ctx context.Context, addr string, l net.Listener, h http.Handler) error {
	hs := &http.Server{Addr: addr, Handler: h, ReadHeaderTimeout: 10 * time.Second, IdleTimeout: 2 * time.Minute}
	errc := make(chan error, 1)
	go func() {
		if l != nil {
			errc <- hs.Serve(l)
			return
		}
		errc <- hs.ListenAndServe()
	}()
	select {
	case err := <-errc:
		return err
	case <-ctx.Done():
	}
	shutdown, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	return hs.Shutdown(shutdown)
}

// uidRange is the range new people get a uid from: the configured one when
// uids are allocated, none when every pod runs as one fixed uid.
func uidRange(c config.IdentityCfg) store.IDRange {
	if c.UIDMode != config.UIDModeAllocated {
		return store.IDRange{}
	}
	return store.IDRange{First: c.UIDRange.First, Last: c.UIDRange.Last}
}

// githubTokens is the people's own GitHub connections, for importing a
// workflow from a private github.com repository; nil while connectors are
// off, when imports read public repositories only.
func githubTokens(reg *connreg.Registry, tokens connectors.TokenSource) workflows.GitHubTokens {
	if reg == nil || tokens == nil {
		return nil
	}
	return workflows.ConnectorGitHub{Connectors: reg, Tokens: tokens}
}

// agentModelOf is the agent model of the AI settings in force; nil (AI off)
// is always off.
func agentModelOf(l *aisettings.Live) func(context.Context) string {
	if l == nil {
		return nil
	}
	return l.AgentModel
}

// agentSetOf is the agent models in force of l, nil without AI settings.
func agentSetOf(l *aisettings.Live) func(context.Context) model.AgentSet {
	if l == nil {
		return nil
	}
	return l.Agent
}
