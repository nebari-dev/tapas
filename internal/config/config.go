// Package config is the platform config file shared by `javo controller` and
// `javo gateway`. Helm renders it into the javo-config ConfigMap.
package config

import (
	"encoding/base64"
	stdjson "encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/validation"
	"sigs.k8s.io/json"
	"sigs.k8s.io/yaml"

	"github.com/nebari-dev/javo/internal/auth/token"
	"github.com/nebari-dev/javo/internal/backup/restic"
	"github.com/nebari-dev/javo/internal/model"
	"github.com/nebari-dev/javo/internal/podspec"
)

// DefaultPath is where the chart mounts the config file.
const DefaultPath = "/etc/" + model.ProductName + "/config.yaml"

// Platform is the whole config file.
type Platform struct {
	Auth       Auth        `json:"auth"`
	Roles      Roles       `json:"roles"`
	URLs       URLs        `json:"urls"`
	Namespaces Namespaces  `json:"namespaces"`
	Identity   IdentityCfg `json:"identity"`
	Sessions   SessionCfg  `json:"sessions"`
	Sharing    SharingCfg  `json:"sharing"`
	// ContainerImages governs apps that run an image their creator names
	// (templates with userImage).
	ContainerImages ContainerImagesCfg `json:"containerImages"`
	// API configures the public API: personal tokens and the docs page.
	API APICfg `json:"api"`
	// IdleStop governs stopping apps nobody has used for a while.
	IdleStop IdleStopCfg `json:"idleStop"`
	// Storage is the admin's choice for homes, group folders and scratch.
	Storage StorageCfg `json:"storage"`
	// Backup is the bucket the database backups are copied to and the
	// volumes (home folders) backed up to; the database is backed up by the
	// server or its CronJob (database.backup).
	Backup BackupCfg `json:"backup"`
	// Source configures apps that run from a Git repository.
	Source SourceCfg `json:"source"`
	// AI configures the optional model features; off by default.
	AI AICfg `json:"ai"`
	// MCP configures the agent endpoint at /mcp.
	MCP MCPCfg `json:"mcp"`
	// Connectors lets agents reach vendors' MCP servers through Tapas.
	Connectors ConnectorsCfg `json:"connectors"`
	// Workflows lets people publish a workflow folder for colleagues to
	// install their own copy of; off by default.
	Workflows WorkflowsCfg `json:"workflows"`
	// Chat is the chat with pi that Home opens on (/api/chat); on by default.
	Chat ChatCfg `json:"chat"`
	// Slack lets people ask their agent from a direct message to the
	// organization's Slack app; off by default.
	Slack SlackCfg `json:"slack"`
	// GapReports lets people report a bug or ask for a feature from inside
	// Tapas (/api/gaps); off by default.
	GapReports GapReportsCfg `json:"gapReports"`
	// Agents configures what coding-agent apps may be allowed to do.
	Agents AgentsCfg `json:"agents"`
	// Thumbnails lets owners give their apps' cards a picture; off by default.
	Thumbnails ThumbnailsCfg `json:"thumbnails"`
	// AppApprovals lets apps ask people for business approvals; off by
	// default.
	AppApprovals AppApprovalsCfg `json:"appApprovals"`
	// Nebi lets apps and jobs run in a person's Nebi environment; off by default.
	Nebi NebiCfg `json:"nebi"`
	// Memory turns on mem0-backed memory for the gateway's callers; off by
	// default, and only for executor kubernetes.
	Memory MemoryCfg `json:"memory"`
	// Environments configures how apps and jobs get their pixi environments.
	Environments EnvironmentsCfg `json:"environments"`
	// Branding is the white-label name, logo, favicon and accent of the UI.
	Branding BrandingCfg `json:"branding"`
	// Analytics is where the UI reports page views; off by default.
	Analytics AnalyticsCfg `json:"analytics"`
	// Limits caps what one person may have and run at a time.
	Limits LimitsCfg `json:"limits"`
	// AgentTokens lets the gateway hand a coding agent a short-lived token
	// for another service on the person's behalf; off by default.
	AgentTokens AgentTokensCfg `json:"agentTokens"`
	// Frames connects the gateway to the organization's Frames service, whose
	// token the agent token broker mints; off by default, and only for
	// executor kubernetes.
	Frames FramesCfg `json:"frames"`
	// Audit configures reading the audit log in Tapas; off by default.
	Audit AuditCfg `json:"audit"`
	// Workloads is the extra isolation of people's pods (apps, previews and
	// job runs); off by default.
	Workloads WorkloadsCfg `json:"workloads"`
	// Executor is what runs apps: kubernetes (the default), docker or
	// process. KeysDir, Docker and Process are the settings of the ones
	// that are not Kubernetes (executor.go).
	Executor string     `json:"executor,omitempty"`
	KeysDir  string     `json:"keysDir,omitempty"`
	Docker   DockerCfg  `json:"docker"`
	Process  ProcessCfg `json:"process"`
}

// AgentTokensCfg turns on the agent token broker and lists the services it
// may mint tokens for.
type AgentTokensCfg struct {
	Enabled  bool                `json:"enabled"`
	Services []AgentTokenService `json:"services,omitempty"`
}

// AgentTokenService is one service an agent may ask for a token for.
type AgentTokenService struct {
	Name     string `json:"name"`            // what callers ask for: "frames"
	Audience string `json:"audience"`        // sent as the exchange's audience, and what aud must equal
	Scope    string `json:"scope,omitempty"` // sent as the exchange's scope (Q54); empty means "openid email" (Q62)
	// MinTokenScope is the lowest scope of an agent's Tapas token this service is minted for:
	// "read", "propose" or "read-write"; empty means "read-write" (Q77).
	MinTokenScope string `json:"minTokenScope,omitempty"`
}

// FramesCfg turns on the Frames integration. While Enabled is false the
// gateway never talks to Frames.
type FramesCfg struct {
	Enabled bool `json:"enabled"`
	// URL is Frames' address, such as http://nebari-frames.frames.svc:8080;
	// the gateway calls URL + "/mcp".
	URL string `json:"url"`
	// Timeout bounds one call to Frames; default 10s.
	Timeout metav1.Duration `json:"timeout"`
	// Service names the agentTokens.services entry whose token Frames takes;
	// default "frames".
	Service string `json:"service"`
}

// AuditCfg is the audit section. Tapas records its audit events whatever it
// says.
type AuditCfg struct {
	Page AuditPageCfg `json:"page"`
	// Export sends Tapas's audit events to the audit pipeline.
	Export AuditExportCfg `json:"export"`
	// Read is where the platform's audit log is read.
	Read AuditReadCfg `json:"read"`
}

// AuditPageCfg is audit.page.
type AuditPageCfg struct {
	// Enabled serves GET /api/audit/events and /api/audit/access;
	// GET /api/info then says audit is on. Default true.
	Enabled *bool `json:"enabled,omitempty"`
}

// IsEnabled is Enabled with its default.
func (c AuditPageCfg) IsEnabled() bool { return c.Enabled == nil || *c.Enabled }

// AuditReadCfg is audit.read. With no URL no client is built, and Tapas
// reads only its own table.
type AuditReadCfg struct {
	// URL is the audit route's address, without /loki/api/v1/query_range,
	// which the client adds. The gateway calls it with the person's own
	// token, which the agent token broker mints, so it needs agentTokens. It
	// and Service are checked only while URL is set.
	URL string `json:"url"`
	// Service names the agentTokens.services entry whose token the route
	// takes; default "audit".
	Service string `json:"service"`
}

// AuditExportCfg is audit.export. Off, no sender is built, no loop runs and
// nothing is sent; events still wait on their rows and are sent, oldest
// first, once it is turned on.
type AuditExportCfg struct {
	Enabled bool `json:"enabled"`
	// URL is the full address of Tapas's receiver on the audit collector,
	// path included, such as http://<collector>:<port>/v1/logs. It is
	// checked and used only while Enabled; no OTEL_* variable is read for
	// it.
	URL string `json:"url"`
}

// validate checks the URL only with export on. No message repeats it: it
// may hold a credential.
func (c AuditExportCfg) validate(bad func(key, format string, a ...any)) {
	if !c.Enabled {
		return
	}
	if u, err := url.Parse(c.URL); c.URL == "" || err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Hostname() == "" {
		bad("audit.export.url", "enabled needs the http or https address of Tapas's receiver on the audit collector, with a host (the value is not shown: it may hold a credential)")
	} else if u.User != nil {
		bad("audit.export.url", "must not carry a user name or password (the value is not shown)")
	} else if strings.ContainsAny(c.URL, "?#") {
		bad("audit.export.url", "must be the receiver's address only, without a query or fragment (the value is not shown: it may hold a token)")
	}
}

// validate checks the URL, and what a read needs of agentTokens, only while
// there is one. No message repeats the URL: it may hold a credential.
func (c AuditReadCfg) validate(tokens AgentTokensCfg, bad func(key, format string, a ...any)) {
	if c.URL == "" {
		return
	}
	if u, err := url.Parse(c.URL); err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Hostname() == "" {
		bad("audit.read.url", "needs the audit route's http or https address with a host (the value is not shown: it may hold a credential)")
	} else if u.User != nil {
		bad("audit.read.url", "must not carry a user name or password: the route is called with the person's token (the value is not shown)")
	} else if strings.ContainsAny(c.URL, "?#") {
		bad("audit.read.url", "must be the audit route's address only, without a query or fragment (the value is not shown: it may hold a token)")
	}
	if !tokens.Enabled {
		bad("agentTokens.enabled", "required with audit.read.url: the audit route is called with a token the broker mints")
	} else if !slices.ContainsFunc(tokens.Services, func(s AgentTokenService) bool { return s.Name == c.Service }) {
		bad("audit.read.service", "must name an entry of agentTokens.services: the broker mints the audit route's token from it")
	}
}

// DefaultAgentTokenScope is the scope an exchange asks for when a service
// sets none.
const DefaultAgentTokenScope = "openid email"

func (c *AgentTokensCfg) applyDefaults() {
	for i := range c.Services {
		setStr(&c.Services[i].Scope, DefaultAgentTokenScope)
		setStr(&c.Services[i].MinTokenScope, string(token.ScopeReadWrite))
	}
}

// validate checks the services' shape always, and what the switch needs only
// when it is on. No message prints a value: auth.oidc holds a secret's path.
func (c AgentTokensCfg) validate(oidc *OIDC, bad func(key, format string, a ...any)) {
	if c.Enabled {
		switch {
		case oidc == nil:
			bad("auth.oidc", "required with agentTokens.enabled: the broker exchanges the person's sign-in token at the identity provider")
		case oidc.ClientSecretFile == "":
			bad("auth.oidc.clientSecretFile", "required with agentTokens.enabled: the token exchange authenticates with the client secret")
		}
		if len(c.Services) == 0 {
			bad("agentTokens.services", "enabled needs at least one service: tokens would be collected that nothing may use")
		}
	}
	seen := map[string]bool{}
	for i, s := range c.Services {
		key := fmt.Sprintf("agentTokens.services[%d].", i)
		switch {
		case s.Name == "":
			bad(key+"name", "required")
		case seen[s.Name]:
			bad(key+"name", "repeats an earlier service")
		}
		seen[s.Name] = true
		if s.Audience == "" {
			bad(key+"audience", "required: the identity provider's client id for the service")
		}
		if m := token.Scope(s.MinTokenScope); !m.Personal() || m == token.ScopeAdmin {
			bad(key+"minTokenScope", "must be read, propose or read-write (admin tokens are made only by a person in the browser)")
		}
	}
}

// LimitsCfg is the admin's caps per person, so one person cannot fill the
// cluster or the database. A count left out (or 0) gets its default; every
// cap applies to platform admins too.
type LimitsCfg struct {
	// RunningApps is how many of a person's apps (previews not counted) may
	// run at once: creating, starting or importing one more is refused.
	RunningApps int32 `json:"runningApps"`
	// Apps is how many apps a person may have, running or stopped.
	Apps int32 `json:"apps"`
	// Previews is how many previews of pull requests a person's apps may
	// have in total; previews past it are not started.
	Previews int32 `json:"previews"`
	// Jobs is how many jobs a person may have.
	Jobs int32 `json:"jobs"`
	// ActiveRunsPerJob and ActiveRunsPerPerson cap the runs going at once,
	// of one job and of all of a person's jobs. Run now is refused at a cap,
	// and scheduled runs are skipped until a run ends.
	ActiveRunsPerJob    int32 `json:"activeRunsPerJob"`
	ActiveRunsPerPerson int32 `json:"activeRunsPerPerson"`
	// APITokens is how many personal API tokens a person may have.
	APITokens int32 `json:"apiTokens"`
	// PendingPlans is how many proposed changes may wait for a person's approval.
	PendingPlans int32 `json:"pendingPlans"`
	// JobMaxTimeout is the longest any run may take; a job or template that
	// sets a longer time limit, or none, gets this one.
	JobMaxTimeout metav1.Duration `json:"jobMaxTimeout"`
	// Namespace is what each per-user or per-team namespace gets; empty is
	// nothing. Not allowed in shared mode.
	Namespace NamespaceLimitsCfg `json:"namespace"`
}

// NamespaceLimitsCfg is a ResourceQuota and a LimitRange for each namespace
// of one person or one team.
type NamespaceLimitsCfg struct {
	// Quota is the ResourceQuota's hard limits (requests.cpu, limits.memory,
	// pods, requests.ephemeral-storage and so on). A quota on a resource
	// makes Kubernetes refuse pods that do not ask for it, so give
	// ContainerDefaultRequests (or ContainerDefaults) for each.
	Quota corev1.ResourceList `json:"quota,omitempty"`
	// ContainerDefaults and ContainerDefaultRequests are the limits and
	// requests the LimitRange gives a container that names none.
	ContainerDefaults        corev1.ResourceList `json:"containerDefaults,omitempty"`
	ContainerDefaultRequests corev1.ResourceList `json:"containerDefaultRequests,omitempty"`
}

// IsSet reports whether any part is given.
func (c NamespaceLimitsCfg) IsSet() bool {
	return len(c.Quota) > 0 || len(c.ContainerDefaults) > 0 || len(c.ContainerDefaultRequests) > 0
}

// The defaults of LimitsCfg.
const (
	DefaultRunningApps         = 10
	DefaultApps                = 50
	DefaultPreviews            = 20
	DefaultJobs                = 50
	DefaultActiveRunsPerJob    = 3
	DefaultActiveRunsPerPerson = 10
	DefaultAPITokens           = 50
	DefaultPendingPlans        = 20
	DefaultJobMaxTimeout       = 24 * time.Hour
)

func (c *LimitsCfg) applyDefaults() {
	for _, f := range []struct {
		n   *int32
		def int32
	}{
		{&c.RunningApps, DefaultRunningApps}, {&c.Apps, DefaultApps}, {&c.Previews, DefaultPreviews},
		{&c.Jobs, DefaultJobs}, {&c.ActiveRunsPerJob, DefaultActiveRunsPerJob},
		{&c.ActiveRunsPerPerson, DefaultActiveRunsPerPerson}, {&c.APITokens, DefaultAPITokens},
		{&c.PendingPlans, DefaultPendingPlans},
	} {
		if *f.n == 0 {
			*f.n = f.def
		}
	}
	setDur(&c.JobMaxTimeout, DefaultJobMaxTimeout)
}

func (c LimitsCfg) validate(bad func(key, format string, a ...any)) {
	for _, f := range []struct {
		key string
		n   int32
	}{
		{"runningApps", c.RunningApps}, {"apps", c.Apps}, {"previews", c.Previews}, {"jobs", c.Jobs},
		{"activeRunsPerJob", c.ActiveRunsPerJob}, {"activeRunsPerPerson", c.ActiveRunsPerPerson},
		{"apiTokens", c.APITokens}, {"pendingPlans", c.PendingPlans},
	} {
		if f.n < 1 {
			bad("limits."+f.key, "%d must be at least 1", f.n)
		}
	}
	if c.JobMaxTimeout.Duration <= 0 {
		bad("limits.jobMaxTimeout", "%s must be positive", c.JobMaxTimeout.Duration)
	}
}

// WorkloadsCfg is the extra isolation of people's pods from the node, and
// of the coding agents from their owner's files.
type WorkloadsCfg struct {
	// HostUsers false runs each pod in a user namespace of its own; omitted
	// means true (the node's). Needs Kubernetes 1.33+ and a runtime and
	// kernel with user namespace and idmapped mount support.
	HostUsers *bool `json:"hostUsers,omitempty"`
	// RuntimeClassName is a RuntimeClass the pods run under (gVisor, Kata);
	// empty is the cluster's default runtime.
	RuntimeClassName string `json:"runtimeClassName,omitempty"`
	// Landlock starts the coding agents (Claude Code, pi, herdr) locked in
	// with Landlock: the agent and every command it runs may read and write
	// only its project, its own state and caches, and read the system
	// (pod/files/agents/agent-lock.sh). Needs Linux 6.2+ (Landlock version
	// 3) on the nodes; on an older kernel the agent does not start. It is
	// the one setting here that every executor takes: with executor docker
	// the daemon's kernel must have it, and with executor process Tapas does
	// not start where the lock cannot be applied (a Mac).
	Landlock bool `json:"landlock,omitempty"`
}

// Isolation is what the controller applies to people's pods.
func (w WorkloadsCfg) Isolation() podspec.Isolation {
	return podspec.Isolation{UserNamespace: w.HostUsers != nil && !*w.HostUsers, RuntimeClassName: w.RuntimeClassName}
}

// EnvironmentsCfg configures the pixi environments apps and jobs run in: a
// template's own, a picked Nebi one, or a repository's pixi.lock.
type EnvironmentsCfg struct {
	// PixiImage is an image with pixi on PATH (and sh, flock, sha256sum,
	// base64, gunzip); an init container of each app or job pod that runs in
	// an environment installs it with this image. Templates with an
	// environment run in it too.
	PixiImage string `json:"pixiImage,omitempty"`
	// Location is where installed environments live: home (the owner's home
	// volume, the default) or node (a volume on the node the pod runs on).
	// Kubernetes only.
	Location string `json:"location,omitempty"`
	// Node holds the settings of location node.
	Node NodeEnvironments `json:"node,omitempty"`
	// Mirror is the cluster's package mirror: pods install through it, with
	// conda-forge as pixi's second channel. Kubernetes only.
	Mirror EnvironmentMirror `json:"mirror,omitempty"`
}

// Where environments live.
const (
	EnvironmentsHome = "home"
	EnvironmentsNode = "node"
)

// DefaultEnvsSize is the node-local environments volume's size when
// environments.node.sizeLimit is not set.
const DefaultEnvsSize = "8Gi"

// NodeEnvironments is the settings of environments.location node.
type NodeEnvironments struct {
	// SizeLimit bounds the environments volume of each pod. It counts inside
	// storage.scratch.diskLimit. Default 8Gi, filled in only for node.
	SizeLimit *resource.Quantity `json:"sizeLimit,omitempty"`
}

// Defaults of the mirror's trust bundle, filled in only when a mirror url is
// set.
const (
	DefaultTrustBundleConfigMap = "nebari-trust-bundle"
	DefaultTrustBundleKey       = "ca-certificates.crt"
)

// EnvironmentMirror is the settings of the package mirror. With no URL there
// is no mirror and pods install from conda-forge directly.
type EnvironmentMirror struct {
	// URL is the mirror's address, with scheme oci or https, such as
	// oci://mirror.oci-mirror.svc/channel-mirrors/conda-forge.
	URL string `json:"url,omitempty"`
	// TrustBundle names the ConfigMap key holding the CA certificates that
	// vouch for the mirror. Pods mount it when the ConfigMap exists; without
	// it they install without the bundle and pixi falls back to conda-forge.
	TrustBundle TrustBundle `json:"trustBundle,omitempty"`
	// AuthSecret names a Secret in the release namespace holding the
	// mirror's credentials: pixi's auth file under the key auth.json. The
	// controller copies it into each namespace it runs pods in, and only
	// the install step mounts it; apps never see it. Empty for none.
	AuthSecret string `json:"authSecret,omitempty"`
}

// TrustBundle is a ConfigMap key holding a CA bundle. Defaults to
// nebari-trust-bundle and ca-certificates.crt, filled in only with a mirror
// url.
type TrustBundle struct {
	ConfigMap string `json:"configMap,omitempty"`
	Key       string `json:"key,omitempty"`
}

// trustKeyRe is the charset of a ConfigMap key. The key is baked into a shell
// script, so nothing else may reach it.
var trustKeyRe = regexp.MustCompile(`^[-._a-zA-Z0-9]+$`)

// ThumbnailsCfg configures pictures on app cards. While Enabled is false the
// picture routes are not served, app views carry no thumbnail and the cards
// show the app kind's logo as before.
type ThumbnailsCfg struct {
	Enabled bool `json:"enabled"`
}

// AppApprovalsCfg turns on the approvals API apps call to ask people for
// a decision (internal/approvals). While Enabled is false its routes are
// not served and nothing is expired or sent.
type AppApprovalsCfg struct {
	Enabled bool `json:"enabled"`
}

// NebiCfg is the optional Nebi environments integration. While Enabled is
// false nothing talks to Nebi and no form offers environments. The gateway
// asks Nebi as the signed-in person, with their OIDC ID token, so it needs
// auth.oidc and a Nebi that trusts the same issuer.
type NebiCfg struct {
	Enabled bool `json:"enabled"`
	// URL is Nebi's address as the gateway and the apps reach it, such as
	// https://nebi.example.com: apps whose template sets nebiToken call it
	// as their owner. The picked environments install with
	// environments.pixiImage.
	URL string `json:"url,omitempty"`
}

// MemoryCfg turns on mem0-backed memory. While Enabled is false the gateway
// never talks to mem0 and never reads its key.
type MemoryCfg struct {
	Enabled bool `json:"enabled"`
	// URL is the mem0 pack's Service address, such as
	// http://mem0-nebari-mem0.mem0.svc:8000.
	URL string `json:"url"`
	// Timeout bounds search, list, get and delete calls; default 10s.
	Timeout metav1.Duration `json:"timeout"`
	// AddTimeout bounds add calls, which are slower because mem0 runs model
	// extraction inline; default 120s.
	AddTimeout metav1.Duration `json:"addTimeout"`
	// RecallTimeout bounds the memory search before an agent's model call;
	// default 2s.
	RecallTimeout metav1.Duration `json:"recallTimeout"`
	// APIKeySecret is where mem0's admin key lives.
	APIKeySecret SecretKeyRef `json:"apiKeySecret"`
}

// SecretKeyRef names one key of a Secret in a namespace.
type SecretKeyRef struct {
	// Namespace is required when memory is on.
	Namespace string `json:"namespace"`
	// Name defaults to mem0-admin-key, the mem0 pack's own default.
	Name string `json:"name"`
	// Key defaults to api-key, the mem0 pack's own default.
	Key string `json:"key"`
}

// AICfg configures the model features. With Enabled false no provider is
// built and nothing connects to a model.
type AICfg struct {
	Enabled bool `json:"enabled"`
	// Provider is a registered adapter: anthropic, or openai (any
	// OpenAI-compatible server: vLLM, Ollama, llama.cpp, Azure OpenAI).
	Provider string `json:"provider"`
	Model    string `json:"model"`
	BaseURL  string `json:"baseURL"`
	// Timeout bounds one model call; default 60s.
	Timeout  metav1.Duration `json:"timeout"`
	Features AIFeatures      `json:"features"`
	// DailyTokensPerUser is each person's model token allowance per UTC day.
	DailyTokensPerUser int64 `json:"dailyTokensPerUser"`
	// MaxInputRunes caps the evidence sent in one call; older log lines go first.
	MaxInputRunes int `json:"maxInputRunes"`
	Admin         struct {
		// IncludeOwners sends app owners' names to the model in admin questions.
		IncludeOwners bool `json:"includeOwners"`
	} `json:"admin"`
	// Agent is the model coding-agent apps (templates with agentModel) use
	// through the gateway, with the admin's key.
	Agent AIAgentCfg `json:"agent"`
	// Identity is shared (default: one key for everyone) or person (each
	// person's own model access, through the pack's key manager).
	Identity string `json:"identity"`
	// Person configures person mode; read only when Identity is person.
	Person AIPersonCfg `json:"person"`
}

// AIPersonCfg configures ai.identity: person.
type AIPersonCfg struct {
	// Service is the agentTokens.services entry whose audience the model
	// endpoint and the key manager both accept.
	Service string `json:"service"`
	// KeyManagerURL is the base URL of the pack's key manager API.
	KeyManagerURL string `json:"keyManagerURL"`
	// HiddenModels are exact model ids never offered in chat or to agents
	// and never picked as a default.
	HiddenModels []string `json:"hiddenModels"`
}

// PersonMode reports whether each person's own model access is used.
func (c AICfg) PersonMode() bool { return c.Identity == "person" }

// AIAgentCfg configures the coding agents' model endpoint.
type AIAgentCfg struct {
	// Enabled defaults to true: on whenever AI is.
	Enabled *bool `json:"enabled,omitempty"`
	// Model is the default model; empty means ai.model.
	Model string `json:"model,omitempty"`
	// Models are more models an agent may ask for; any other is replaced
	// by Model.
	Models []string `json:"models,omitempty"`
	// ImageModels are the agent models (Model and Models) that take
	// images; pi is told so, and the chat sends them a message's images.
	// A name that is not one of them is ignored.
	ImageModels []string `json:"imageModels,omitempty"`
	// Template is the template "Build with pi" in the search bar starts;
	// default pi.
	Template string `json:"template,omitempty"`
	// Apps lets regular apps call the endpoint with their own token, as
	// their owner, when their template sets modelAccess and the owner turns
	// it on for the app; default false.
	Apps bool `json:"apps,omitempty"`
	// MaxRequestBytes caps one request body; default 8 MiB.
	MaxRequestBytes int64 `json:"maxRequestBytes,omitempty"`
	// AppTools is how the coding agents reach Tapas's own app and job read
	// tools on the tapas MCP server (pod/files/agents/pi-setup.mjs, pi's
	// toolExposure): hidden, deferred (default: found through pi's
	// tool_search, declared once loaded) or direct (declared on every
	// request).
	AppTools string `json:"appTools,omitempty"`
	// Skills are the admin's skills for every coding agent, beside the ones
	// the platform ships (pod/files/skills): a SKILL.md by skill name. An
	// empty one turns a shipped skill off.
	Skills map[string]string `json:"skills,omitempty"`
	// Limits are token limits the admin sets per model id. pi sizes its
	// answers and compacts by them; each one set is used in place of what
	// the provider's model list says.
	Limits map[string]ModelLimits `json:"limits,omitempty"`
}

// ModelLimits is a model's context window and longest answer in tokens; 0
// is not set.
type ModelLimits struct {
	ContextWindow int `json:"contextWindow,omitempty"`
	MaxOutput     int `json:"maxOutput,omitempty"`
}

// maxSkills is how many bytes ai.agent.skills may hold: they travel in the
// environment of each agent pod's copy step, whose one variable Linux caps
// at 128 KiB, as base64 of JSON.
const maxSkills = 48 << 10

var skillName = regexp.MustCompile(`^[a-z0-9]+(-[a-z0-9]+)*$`)

// checkSkill is what is wrong with an admin's skill: agents leave out one
// whose front matter does not give its folder's name and a description.
func checkSkill(name, text string) error {
	if len(name) > 64 || !skillName.MatchString(name) {
		return errors.New("a skill's name is lower-case letters, digits and single hyphens, at most 64")
	}
	if text == "" {
		return nil
	}
	rest, ok := strings.CutPrefix(text, "---\n")
	front, _, closed := strings.Cut(rest, "\n---")
	var head struct {
		Name        string `json:"name"`
		Description string `json:"description"`
	}
	if !ok || !closed || yaml.Unmarshal([]byte(front), &head) != nil || head.Name != name || head.Description == "" {
		return fmt.Errorf("must start with front matter that has name: %s and a description", name)
	}
	return nil
}

// MaxContextWindow is the largest context window ai.agent.limits takes,
// above any model's.
const MaxContextWindow = 10_000_000

// AgentModel is the model coding agents get through the gateway, or "" when
// that is off: AI off, the agent turned off, or a provider that is not
// OpenAI-compatible (requests are forwarded in the OpenAI format).
func (c AICfg) AgentModel() string {
	if !c.Enabled || c.Provider != "openai" || (c.Agent.Enabled != nil && !*c.Agent.Enabled) {
		return ""
	}
	if c.Agent.Model != "" {
		return c.Agent.Model
	}
	return c.Model
}

// AgentAllows reports whether an agent may ask for model by name.
func (c AICfg) AgentAllows(model string) bool {
	m := c.AgentModel()
	return m != "" && (model == m || slices.Contains(c.Agent.Models, model))
}

// AIFeatures turns single AI features off while AI is on.
type AIFeatures struct {
	Explain bool `json:"explain"`
	Draft   bool `json:"draft"`
	Palette bool `json:"palette"`
	Admin   bool `json:"admin"`
}

// MCPCfg configures the Model Context Protocol endpoint for agents.
type MCPCfg struct {
	Enabled bool `json:"enabled"`
	// PublicURL is the address agents and the person's browser reach the
	// gateway at, for approve links, the protected resource metadata, the
	// addresses in /llms.txt and the device login link. /llms.txt and the
	// device login use it even when MCP is off; when it is empty they use the
	// address the request came to. Default: urls.scheme://urls.uiHost when
	// uiHost is set.
	PublicURL string `json:"publicURL"`
	// OAuth lets an MCP client (Claude on the web, Claude Desktop) sign the
	// person in at auth.oidc's provider and call /mcp with the access token
	// it gets, besides a personal API token.
	OAuth MCPOAuthCfg `json:"oauth"`
}

// MCPOAuthCfg configures OAuth access tokens on /mcp. The tokens come from
// auth.oidc's issuer, the one people sign in at, so a token's subject is
// the same person as their browser session.
type MCPOAuthCfg struct {
	// Enabled advertises the issuer in the protected resource metadata and
	// accepts its access tokens on /mcp. Off by default.
	Enabled bool `json:"enabled"`
	// Audience is the value a token's aud must hold: the MCP endpoint's
	// own address (RFC 8707). A token for any other audience is refused.
	// Default: mcp.publicURL joined with /mcp.
	Audience string `json:"audience,omitempty"`
}

// ConnectorsCfg configures connectors: MCP servers of vendors (Slack,
// GitHub and so on) that platform admins add and people connect their own
// accounts to. Off by default. On, the gateway needs a sessions key that
// survives restarts (the connectors' secrets are sealed with it) and
// mcp.publicURL (the OAuth redirect address is built from it).
type ConnectorsCfg struct {
	Enabled bool `json:"enabled"`
	// InternalHosts are host names (no scheme or port) a connector may be
	// reached at over plain http and at a private address: in-cluster MCP
	// servers. Every other connector address must be https and public.
	InternalHosts []string `json:"internalHosts,omitempty"`
	// Policy is the rules every connector call is checked against.
	Policy ConnectorPolicyCfg `json:"policy"`
	// Jobs gates coding agents' plans for jobs that call connectors.
	Jobs ConnectorJobsCfg `json:"jobs"`
	// AppCalls gates apps that call connectors as the person using them.
	AppCalls ConnectorAppCallsCfg `json:"appCalls"`
}

// WorkflowsCfg turns on sharing workflows (#319): a person publishes a
// workflow folder to the workflows registry and colleagues install their
// own copy, which runs as them. Off by default: the routes answer 404.
type WorkflowsCfg struct {
	Enabled bool `json:"enabled"`
	// Registry is where published versions go, as Nebi bundles. Without
	// it publishing and installing answer 503.
	Registry WorkflowRegistryCfg `json:"registry"`
	// Imports is where workflows may be imported from.
	Imports WorkflowImportsCfg `json:"imports"`
	// Events lets an installed copy start when an event is delivered to
	// its signed web address; off by default.
	Events WorkflowEventsCfg `json:"events"`
}

// WorkflowEventsCfg turns on starting installed copies from events (#547):
// a copy whose version has the event trigger can have a signed web address
// its owner makes, and each event delivered there starts a run. Off by
// default: the address routes answer 404 and nothing is received. Needs
// workflows.enabled.
type WorkflowEventsCfg struct {
	Enabled bool `json:"enabled"`
	// RunsPerHour is how many runs events may start of one copy in any
	// hour; 0 means DefaultEventRunsPerHour.
	RunsPerHour int `json:"runsPerHour,omitempty"`
}

// DefaultEventRunsPerHour, and at most MaxEventRunsPerHour, runs events
// start of one copy in an hour.
const (
	DefaultEventRunsPerHour = 60
	MaxEventRunsPerHour     = 3600
)

// WorkflowImportsCfg bounds importing workflows from Git repositories and
// OCI registries: over https only, from public addresses only, except the
// hosts listed here.
type WorkflowImportsCfg struct {
	// AllowHosts are host names (no scheme, port or path) an import may
	// reach at a private or loopback address: a Git server or registry
	// inside the organization's network. Metadata addresses are never
	// reached.
	AllowHosts []string `json:"allowHosts,omitempty"`
}

// WorkflowRegistryCfg is the OCI registry shared workflows are pushed to
// and pulled from. With the Nebi integration on, name Nebi's default
// registry here: Nebi never hands out its registries' passwords, so
// Tapas pushes with an account of its own.
type WorkflowRegistryCfg struct {
	// URL is the registry's address with an optional namespace every
	// workflow repository goes under, such as
	// https://registry.example.com/tapas. An http address also needs
	// Insecure: the account and the files then cross the network in clear.
	URL      string `json:"url,omitempty"`
	Insecure bool   `json:"insecure,omitempty"`
	// CredentialsDir holds the files username and password, mounted from
	// a Secret by the chart; without them the registry is used anonymously.
	CredentialsDir string `json:"credentialsDir,omitempty"`
}

// DefaultWorkflowRegistryCredentialsDir is where the chart mounts the
// workflows registry's credentials.
const DefaultWorkflowRegistryCredentialsDir = "/etc/" + model.ProductName + "-workflows/registry"

// RegistryAccess is where the workflows registry is: its host (with
// port), the namespace under it, and whether it speaks plain HTTP.
type RegistryAccess struct {
	Host, Namespace string
	PlainHTTP       bool
}

// Set reports whether a registry is configured.
func (c WorkflowRegistryCfg) Set() bool { return c.URL != "" }

// ociName is a namespace segment as OCI repository names allow it.
var ociName = regexp.MustCompile(`^[a-z0-9]+((\.|_|__|-+)[a-z0-9]+)*$`)

// endpoint splits URL into host, namespace and plain HTTP, or says what is
// wrong with it. The message never repeats the address: it may hold a
// password.
func (c WorkflowRegistryCfg) endpoint() (host, namespace string, plainHTTP bool, err error) {
	u, perr := url.Parse(c.URL)
	switch {
	case perr != nil || u.Scheme != "http" && u.Scheme != "https":
		return "", "", false, errors.New("must be an http or https address")
	case u.Scheme == "http" && !c.Insecure:
		return "", "", false, errors.New("is plain http: set workflows.registry.insecure to send the account and files in clear (test registries only)")
	case u.User != nil:
		return "", "", false, errors.New("must not carry a user name or password: they come from the credentials Secret")
	case u.Host == "":
		return "", "", false, errors.New("needs a host")
	case u.RawQuery != "" || u.Fragment != "":
		return "", "", false, errors.New("must not have a query or a fragment")
	}
	namespace = strings.Trim(u.Path, "/")
	if namespace != "" {
		for _, seg := range strings.Split(namespace, "/") {
			if !ociName.MatchString(seg) {
				return "", "", false, fmt.Errorf("namespace segment %q is not a lower-case OCI repository name", seg)
			}
		}
	}
	return u.Host, namespace, u.Scheme == "http", nil
}

// Access is the registry's address. The account is not part of it: it is
// read at each use, by Credentials.
func (c WorkflowRegistryCfg) Access() (RegistryAccess, error) {
	host, ns, plain, err := c.endpoint()
	if err != nil {
		return RegistryAccess{}, fmt.Errorf("workflows.registry.url: %w", err)
	}
	return RegistryAccess{Host: host, Namespace: ns, PlainHTTP: plain}, nil
}

// maxCredentialBytes bounds one credentials file read.
const maxCredentialBytes = 1 << 20

// Credentials reads the account from CredentialsDir as it is now, so a
// Secret refreshed from outside Tapas (a registry token that expires) is
// used without a restart. The Secret is either a kubernetes.io/
// dockerconfigjson one (file .dockerconfigjson: the auths entry for the
// registry's host, by auth or by username and password), or the files
// username and password. Neither is anonymous access. No error repeats
// what the files hold.
func (c WorkflowRegistryCfg) Credentials() (username, password string, err error) {
	if c.CredentialsDir == "" {
		return "", "", nil
	}
	read := func(name string) ([]byte, bool, error) {
		f, err := os.Open(filepath.Join(c.CredentialsDir, name))
		if errors.Is(err, fs.ErrNotExist) {
			return nil, false, nil
		}
		if err != nil {
			return nil, false, fmt.Errorf("workflows.registry: %w", err)
		}
		defer f.Close()
		b, err := io.ReadAll(io.LimitReader(f, maxCredentialBytes+1))
		if err != nil {
			return nil, false, fmt.Errorf("workflows.registry: read %s: %w", name, err)
		}
		if len(b) > maxCredentialBytes {
			return nil, false, fmt.Errorf("workflows.registry: %s is over %d bytes", name, maxCredentialBytes)
		}
		return b, true, nil
	}
	if b, ok, err := read(".dockerconfigjson"); err != nil || ok {
		if err != nil {
			return "", "", err
		}
		host, _, _, err := c.endpoint()
		if err != nil {
			return "", "", fmt.Errorf("workflows.registry.url: %w", err)
		}
		return dockerConfigAccount(b, host)
	}
	u, _, err := read("username")
	if err != nil {
		return "", "", err
	}
	p, _, err := read("password")
	if err != nil {
		return "", "", err
	}
	username, password = strings.TrimSpace(string(u)), strings.TrimSpace(string(p))
	if (username == "") != (password == "") {
		return "", "", errors.New("workflows.registry: the credentials need both username and password")
	}
	return username, password, nil
}

// dockerConfigAccount is the account a Docker config file (the
// .dockerconfigjson of a kubernetes.io/dockerconfigjson Secret) holds for
// host. An entry's key may be the host or an address with a scheme and a
// path (https://host/v1/).
func dockerConfigAccount(b []byte, host string) (string, string, error) {
	var cfg struct {
		Auths map[string]struct {
			Auth     string `json:"auth"`
			Username string `json:"username"`
			Password string `json:"password"`
		} `json:"auths"`
	}
	if err := stdjson.Unmarshal(b, &cfg); err != nil {
		return "", "", errors.New("workflows.registry: .dockerconfigjson is not a Docker config file")
	}
	for key, e := range cfg.Auths {
		k := strings.TrimPrefix(strings.TrimPrefix(key, "https://"), "http://")
		if k, _, _ = strings.Cut(k, "/"); !strings.EqualFold(k, host) {
			continue
		}
		if e.Auth == "" {
			if e.Username == "" || e.Password == "" {
				return "", "", fmt.Errorf("workflows.registry: the .dockerconfigjson entry for %s has no auth, or no username and password", host)
			}
			return e.Username, e.Password, nil
		}
		raw, err := base64.StdEncoding.DecodeString(e.Auth)
		if err != nil {
			return "", "", fmt.Errorf("workflows.registry: the .dockerconfigjson entry for %s has an auth that is not base64", host)
		}
		u, p, ok := strings.Cut(string(raw), ":")
		if !ok || u == "" || p == "" {
			return "", "", fmt.Errorf("workflows.registry: the .dockerconfigjson entry for %s has an auth that is not user:password", host)
		}
		return u, p, nil
	}
	return "", "", fmt.Errorf("workflows.registry: .dockerconfigjson has no entry for %s", host)
}

// ConnectorJobsCfg gates the job-connectors plan action (Q88). Off by
// default: a proposal, and the approval of one already pending, is
// refused, saying so. Jobs whose calls were already approved keep running
// and calling under their grant. With connectors off it changes nothing:
// the action then says connectors are off.
type ConnectorJobsCfg struct {
	Enabled bool `json:"enabled"`
}

// ConnectorAppCallsCfg gates apps that call connectors as the person using
// them (#551). Off by default: proposing an app's call list, and approving
// one, is refused, saying so; the app proxy hands apps no identity, and
// every call an app makes is refused. With connectors off it changes
// nothing.
type ConnectorAppCallsCfg struct {
	Enabled bool `json:"enabled"`
}

// ConnectorPolicyCfg says where the connector policy's rules are.
type ConnectorPolicyCfg struct {
	// RulesDir is an absolute directory of Rego files (a ConfigMap mount in
	// the chart), read again when it changes. Required with connectors on:
	// with no rules loaded every connector call is denied.
	RulesDir string `json:"rulesDir,omitempty"`
}

// ChatCfg configures the chat with pi that Home opens on. On by default:
// a person chats when they may use a template of kind chat. Off, Home is
// the Apps page, GET /api/chat/status answers enabled: false, and every
// other /api/chat route answers 404.
type ChatCfg struct {
	Enabled *bool `json:"enabled,omitempty"`
	// StartOnHome starts a person's stopped chat app in the background when
	// they open Home, so pi is ready before their first message. It never
	// creates one. On by default; false waits for the first message.
	StartOnHome *bool `json:"startOnHome,omitempty"`
	// UploadBytes is the most one file uploaded in the chat's composer may
	// be. Zero is the default, 25 MiB.
	UploadBytes int64 `json:"uploadBytes,omitempty"`
}

// UploadLimit is UploadBytes with its default.
func (c ChatCfg) UploadLimit() int64 {
	if c.UploadBytes == 0 {
		return 25 << 20
	}
	return c.UploadBytes
}

// IsEnabled reports whether chat is on.
func (c ChatCfg) IsEnabled() bool { return c.Enabled == nil || *c.Enabled }

// StartsOnHome reports whether Home starts a stopped chat app.
func (c ChatCfg) StartsOnHome() bool { return c.StartOnHome == nil || *c.StartOnHome }

// SlackCfg lets a person ask their agent from a direct message to the
// organization's Slack app (POST /slack/events): the turn runs in their own
// chat, as them. Off by default; off, the endpoint answers 404. A sender is
// only ever the person whose connection to Connector was made with their
// Slack account in TeamID.
type SlackCfg struct {
	Enabled bool `json:"enabled"`
	// TeamID is the Slack workspace (T...) whose members may use it; an
	// event from any other workspace is ignored.
	TeamID string `json:"teamID,omitempty"`
	// Connector is the slug of the Slack connector people connect their
	// accounts with. Default slack.
	Connector string `json:"connector,omitempty"`
	// SigningSecretFile holds the Slack app's signing secret, which every
	// event is checked against. Read when events come, not at start: until
	// it is there, events are answered 503.
	SigningSecretFile string `json:"signingSecretFile,omitempty"`
	// BotTokenFile holds the Slack app's bot token (xoxb-), which posts the
	// replies. Read as SigningSecretFile is.
	BotTokenFile string `json:"botTokenFile,omitempty"`
}

var (
	slackTeamPattern = regexp.MustCompile(`^T[A-Z0-9]{2,30}$`)
	// slackSlugPattern is connectors.ValidSlug's.
	slackSlugPattern = regexp.MustCompile(`^[a-z][a-z0-9]{1,30}$`)
)

func (c SlackCfg) validate(p Platform, bad func(key, format string, a ...any)) {
	if !c.Enabled {
		return
	}
	if !p.Connectors.Enabled {
		bad("slack", "enabled needs connectors.enabled: a sender is found by their Slack connection")
	}
	if !p.Chat.IsEnabled() {
		bad("slack", "enabled needs chat.enabled: a message runs in the person's chat")
	}
	if !slackTeamPattern.MatchString(c.TeamID) {
		bad("slack.teamID", "%q is not a Slack workspace id such as T0123ABCD", c.TeamID)
	}
	if !slackSlugPattern.MatchString(c.Connector) {
		bad("slack.connector", "%q is not a connector slug such as slack", c.Connector)
	}
	// The files are not read here: they may appear later (a Secret created
	// after Slack was turned on), and the endpoint waits for them.
	if !filepath.IsAbs(c.SigningSecretFile) {
		bad("slack.signingSecretFile", "required with slack.enabled: the absolute path of the file holding the signing secret, which every event is checked against")
	}
	if !filepath.IsAbs(c.BotTokenFile) {
		bad("slack.botTokenFile", "required with slack.enabled: the absolute path of the file holding the bot token, which posts the replies")
	}
}

// GapReportsCfg configures Report a gap. On by default; off, the routes
// under /api/gaps answer 404 and the chat offers no report_gap tool.
type GapReportsCfg struct {
	// Enabled defaults to true (IsEnabled).
	Enabled *bool `json:"enabled,omitempty"`
	// Reviewers are the groups who read every report and its attachments
	// (the team that works on them), besides platform admins. Each such
	// read is audited.
	Reviewers RoleBinding `json:"reviewers"`
	// GitHub is the repository each report is filed in as an issue, by the
	// controller with the platform's token. No repository files none.
	GitHub GapGitHubCfg `json:"github"`
	// Slack is the channel each report is announced in, once filed when
	// GitHub is set. No channel announces none.
	Slack GapSlackCfg `json:"slack"`
	// Retention is how long reports are kept.
	Retention GapRetentionCfg `json:"retention"`
}

// IsEnabled reports whether Report a gap is on: unless turned off.
func (c GapReportsCfg) IsEnabled() bool { return c.Enabled == nil || *c.Enabled }

// GapRetentionCfg is how long gap reports are kept.
type GapRetentionCfg struct {
	// ClosedDays deletes a report, with its screenshots, chats and
	// updates, this many days after its GitHub issue was last closed; 0,
	// the default, keeps every report. A report never filed as an issue
	// is never closed, so it is kept.
	ClosedDays int `json:"closedDays,omitempty"`
}

// GapSlackCfg is where and how reports are announced in Slack.
type GapSlackCfg struct {
	// Channel is the channel's id (C... or G...), shown at the foot of the
	// channel's details in Slack; not its name, which the history the
	// controller reads before posting again does not take.
	Channel string `json:"channel,omitempty"`
	// BotTokenFile holds the Slack app's bot token (xoxb-), which may post
	// in Channel and read it (chat:write and channels:history, or
	// groups:history for a private channel, and the app invited there).
	// Required with Channel; read at each use.
	BotTokenFile string `json:"botTokenFile,omitempty"`
	// APIURL is Slack's Web API address, ending in a slash; empty is
	// https://slack.com/api/.
	APIURL string `json:"apiURL,omitempty"`
}

// GapGitHubCfg is where and how reports become GitHub issues.
type GapGitHubCfg struct {
	// Repository is owner/name.
	Repository string `json:"repository,omitempty"`
	// APIURL is the REST API address; empty is https://api.github.com.
	APIURL string `json:"apiURL,omitempty"`
	// TokenFile holds the platform's token, which may create issues in
	// Repository and read them. Required with Repository; read at each use.
	TokenFile string `json:"tokenFile,omitempty"`
	// Labels are put on every issue.
	Labels []string `json:"labels,omitempty"`
}

// slackChannelID is a Slack channel's id: C (public) or G (private), then
// capitals and digits.
var slackChannelID = regexp.MustCompile(`^[CG][A-Z0-9]{6,20}$`)

// gapRepository is a GitHub repository's owner/name.
var gapRepository = regexp.MustCompile(`^[A-Za-z0-9](?:[A-Za-z0-9-]{0,38})/[A-Za-z0-9._-]{1,100}$`)

// AgentsCfg configures coding-agent apps (templates of category agents).
type AgentsCfg struct {
	// AllowTrusted lets an owner, in the browser, let their coding agent act
	// with their own read-write access without asking, for up to a day at a
	// time. Default true; false refuses it everywhere and ends it where it is
	// on. A platform admin may also switch it off in Settings.
	AllowTrusted *bool `json:"allowTrusted,omitempty"`
}

// TrustedAllowed is AllowTrusted with its default.
func (c AgentsCfg) TrustedAllowed() bool { return c.AllowTrusted == nil || *c.AllowTrusted }

// BackupCfg is the backup bucket.
type BackupCfg struct {
	// S3 is the bucket every database backup is copied to and the home
	// folders are backed up to with restic; nil means none.
	S3 *S3Cfg `json:"s3,omitempty"`
}

// S3Cfg is an S3-compatible backup bucket. The chart renders it from the
// backupTarget values and mounts the files it names.
type S3Cfg struct {
	// Endpoint is the address with its scheme, such as
	// https://s3.eu-west-1.amazonaws.com or http://minio.minio.svc:9000.
	Endpoint string `json:"endpoint"`
	Bucket   string `json:"bucket"`
	Region   string `json:"region,omitempty"`
	// Prefix is the folder in the bucket the backups go under.
	Prefix string `json:"prefix,omitempty"`
	// BucketLookup is auto, dns or path.
	BucketLookup       string `json:"bucketLookup,omitempty"`
	InsecureSkipVerify bool   `json:"insecureSkipVerify,omitempty"`
	// CACertFile trusts the certificates in that file for the endpoint.
	CACertFile string `json:"caCertFile,omitempty"`
	// CredentialsDir holds the files access-key-id and secret-access-key;
	// PasswordFile the password every backup is encrypted with.
	CredentialsDir string `json:"credentialsDir,omitempty"`
	PasswordFile   string `json:"passwordFile,omitempty"`
	// Password, when set (the gateway and controller read it from its
	// Secret at start, --backup-password-secret), is used instead of
	// PasswordFile. Never read from or written to the file.
	Password string `json:"-"`
	// Homes is which backups of each home folder and shared folder are
	// kept. When backups run is the backup job's schedule (Jobs page).
	Homes HomeBackupCfg `json:"homes"`
}

// HomeBackupCfg is what is kept of the folders' backups.
type HomeBackupCfg struct {
	KeepDaily   int `json:"keepDaily,omitempty"`
	KeepWeekly  int `json:"keepWeekly,omitempty"`
	KeepMonthly int `json:"keepMonthly,omitempty"`
}

// Where the chart mounts the bucket's access key and the backup password.
const (
	DefaultS3CredentialsDir = "/etc/" + model.ProductName + "-backup/s3"
	DefaultS3PasswordFile   = "/etc/" + model.ProductName + "-backup/password/password"
)

func (c *S3Cfg) applyDefaults() {
	setStr(&c.Prefix, model.ProductName)
	setStr(&c.BucketLookup, "auto")
	setStr(&c.CredentialsDir, DefaultS3CredentialsDir)
	setStr(&c.PasswordFile, DefaultS3PasswordFile)
	h := &c.Homes
	if h.KeepDaily == 0 && h.KeepWeekly == 0 && h.KeepMonthly == 0 {
		h.KeepDaily, h.KeepWeekly, h.KeepMonthly = 7, 4, 6
	}
}

func (c *S3Cfg) validate(bad func(key, format string, a ...any)) {
	// The message never repeats the address: it may hold a password.
	if u, err := url.Parse(c.Endpoint); err != nil || u.Hostname() == "" || u.User != nil || u.Scheme != "http" && u.Scheme != "https" {
		bad("backup.s3.endpoint", "must be an http or https address with a host and no user name or password")
	}
	if c.Bucket == "" {
		bad("backup.s3.bucket", "required")
	}
	switch c.BucketLookup {
	case "auto", "dns", "path":
	default:
		bad("backup.s3.bucketLookup", "%q is not auto, dns or path", c.BucketLookup)
	}
	if h := c.Homes; h.KeepDaily < 0 || h.KeepWeekly < 0 || h.KeepMonthly < 0 {
		bad("backup.s3.homes", "keepDaily, keepWeekly and keepMonthly must not be negative")
	}
}

// Target reads the access key and the password from their files (the
// password from Password when that is set).
func (c S3Cfg) Target() (restic.Target, error) {
	read := func(file string) (string, error) {
		b, err := os.ReadFile(file)
		if err != nil {
			return "", fmt.Errorf("backup.s3: %w", err)
		}
		return strings.TrimSpace(string(b)), nil
	}
	t := restic.Target{
		Endpoint: c.Endpoint, Bucket: c.Bucket, Region: c.Region, Prefix: c.Prefix,
		BucketLookup: c.BucketLookup, InsecureTLS: c.InsecureSkipVerify, CACertFile: c.CACertFile,
	}
	var err error
	if t.AccessKeyID, err = read(filepath.Join(c.CredentialsDir, "access-key-id")); err != nil {
		return t, err
	}
	if t.SecretAccessKey, err = read(filepath.Join(c.CredentialsDir, "secret-access-key")); err != nil {
		return t, err
	}
	if c.Password != "" {
		t.Password = c.Password
		return t, nil
	}
	if t.Password, err = read(c.PasswordFile); err != nil {
		return t, err
	}
	return t, nil
}

// Keep is the homes' retention as restic's.
func (h HomeBackupCfg) Keep() restic.Keep {
	return restic.Keep{Daily: h.KeepDaily, Weekly: h.KeepWeekly, Monthly: h.KeepMonthly}
}

// SourceCfg configures apps that run from a Git repository.
type SourceCfg struct {
	// CloneImage is the git-sync image whose init container clones the
	// repository in the app's pod. Empty means apps from Git cannot start.
	CloneImage string `json:"cloneImage,omitempty"`
	// GitConfig is passed to every clone as git-sync's --git-config, in its
	// "section.key:value,section.key:value" form. Empty adds nothing. The
	// end-to-end tests use it to trust their in-cluster Git server's
	// self-signed certificate; do not turn off certificate checks in production.
	GitConfig string `json:"gitConfig,omitempty"`
	// Previews configures one preview app per open pull request.
	Previews PreviewsCfg `json:"previews"`
	// Editing lets owners share apps for editing ("can edit"); off by
	// default.
	Editing EditingCfg `json:"collaboration"`
}

// EditingCfg configures editors on apps (source.collaboration).
// While Enabled is false nobody can add an editor; ones added before
// keep their role until the owner takes them away.
type EditingCfg struct {
	Enabled bool `json:"enabled"`
}

// Defaults and limits of source.previews.
const (
	DefaultPreviewPoll = 2 * time.Minute
	MinPreviewPoll     = 30 * time.Second
	DefaultGitHubAPI   = "https://api.github.com"
)

// PreviewsCfg configures previews of pull requests (source.previews). While
// Enabled is false the controller does not look at pull requests and apps are
// not offered the setting.
type PreviewsCfg struct {
	Enabled bool `json:"enabled"`
	// PollInterval is how often each app's open pull requests are listed,
	// at least MinPreviewPoll.
	PollInterval metav1.Duration `json:"pollInterval"`
	// MaxPerApp caps the previews one app may ask for, 1 to model.MaxPreviewMax.
	MaxPerApp int32     `json:"maxPerApp"`
	GitHub    GitHubCfg `json:"github"`
}

// GitHubCfg is how the controller reaches GitHub.
type GitHubCfg struct {
	// APIURL is the REST API address.
	APIURL string `json:"apiURL,omitempty"`
	// TokenFile is a file holding a token the controller uses for public
	// repositories of apps whose owner pasted none; empty means anonymous
	// requests (a low hourly limit). Give it public-repository read access
	// only; private repositories are refused without the owner's own token.
	TokenFile string `json:"tokenFile,omitempty"`
}

// StorageCfg is the admin's storage settings. A probe and the move of homes
// are asked for at run time (javo storage, the admin API) and kept in the
// database; only their timeout and how long old claims are kept are set here.
type StorageCfg struct {
	Home          model.HomeStorageSpec   `json:"home"`
	SharedFolders model.SharedFoldersSpec `json:"sharedFolders"`
	Scratch       model.ScratchSpec       `json:"scratch"`
	// TeamStorage is the default allowance of each team namespace.
	TeamStorage    model.TeamStorageSpec `json:"teamStorage"`
	ClassOverrides []model.ClassOverride `json:"classOverrides,omitempty"`
	Probe          struct {
		Timeout *metav1.Duration `json:"timeout,omitempty"`
	} `json:"probe"`
	Migration struct {
		KeepOldFor *metav1.Duration `json:"keepOldFor,omitempty"`
	} `json:"migration"`
}

// Spec is the settings as a ClusterStorageSpec, without run-time requests.
func (c StorageCfg) Spec() model.ClusterStorageSpec {
	return model.ClusterStorageSpec{
		Home: c.Home, SharedFolders: c.SharedFolders, Scratch: c.Scratch, TeamStorage: c.TeamStorage,
		ClassOverrides: c.ClassOverrides,
		Probe:          model.ProbeSpec{Timeout: c.Probe.Timeout},
		Migration:      model.MigrationSpec{KeepOldFor: c.Migration.KeepOldFor},
	}
}

func (c *StorageCfg) applyDefaults() {
	s := c.Spec()
	s.ApplyDefaults()
	c.Home, c.SharedFolders, c.Scratch = s.Home, s.SharedFolders, s.Scratch
	c.Probe.Timeout, c.Migration.KeepOldFor = s.Probe.Timeout, s.Migration.KeepOldFor
}

// IdleStopCfg is the admin's policy for "Stop when idle": an app with a
// timeout is stopped after that many minutes without traffic through the
// gateway. authz.Decide applies it to every create and change.
type IdleStopCfg struct {
	// DefaultMinutes is what a new app gets when its creator picks nothing;
	// 0 is Off.
	DefaultMinutes int32 `json:"defaultMinutes"`
	// MinMinutes and MaxMinutes bound the timeout a person may pick.
	MinMinutes int32 `json:"minMinutes"`
	MaxMinutes int32 `json:"maxMinutes"`
	// AllowOff lets people turn the stop off; omitted means true. Platform
	// admins always may.
	AllowOff *bool `json:"allowOff,omitempty"`
}

// MayTurnOff reports whether people may set an app's idle stop to Off.
func (c IdleStopCfg) MayTurnOff() bool { return c.AllowOff == nil || *c.AllowOff }

// DefaultFor is what a new app gets when its creator picks nothing, given
// its template's own default (nil for none): that default kept inside the
// range (Off, where people may not turn the stop off, gives DefaultMinutes),
// else DefaultMinutes.
func (c IdleStopCfg) DefaultFor(template *int32) int32 {
	switch {
	case template == nil, *template == 0 && !c.MayTurnOff():
		return c.DefaultMinutes
	case *template == 0:
		return 0
	}
	return min(max(*template, c.MinMinutes), c.MaxMinutes)
}

// APICfg configures personal API tokens, the optional API docs page and
// the limits on what requests may hold.
type APICfg struct {
	Tokens TokensCfg    `json:"tokens"`
	Limits APILimitsCfg `json:"limits"`
	Docs   struct {
		// Enabled serves the Swagger UI page at /api/docs.
		Enabled bool `json:"enabled"`
	} `json:"docs"`
}

// APILimitsCfg bounds what one person, or everyone at once, may hold in the
// gateway. Zero values take the defaults (WithDefaults).
type APILimitsCfg struct {
	// StreamsPerPerson is how many followed logs (app, startup step and job
	// run logs) one person may have open at once. Default 8.
	StreamsPerPerson int `json:"streamsPerPerson"`
	// ThumbnailDecodes is how many uploaded pictures the gateway decodes at
	// once, for everyone; each may take up to 64 MB. Default 4.
	ThumbnailDecodes int `json:"thumbnailDecodes"`
	// BodyReadTimeout is how long a request to the API or sign-in may take
	// to send its body. Default 60s.
	BodyReadTimeout metav1.Duration `json:"bodyReadTimeout"`
	// UploadBytes is the most a folder upload (PUT /api/files/archive) may
	// unpack to, and the most its compressed body may be. Default 100 MiB.
	UploadBytes int64 `json:"uploadBytes"`
	// UploadFiles is the most entries (files, folders and any other tar
	// header) a folder upload may hold. Default 10000.
	UploadFiles int `json:"uploadFiles"`
	// UploadReadTimeout is how long a folder upload may take to send its
	// body, in place of BodyReadTimeout. Default 10m.
	UploadReadTimeout metav1.Duration `json:"uploadReadTimeout"`
}

// WithDefaults is l with every zero value set to its default.
func (l APILimitsCfg) WithDefaults() APILimitsCfg {
	if l.StreamsPerPerson == 0 {
		l.StreamsPerPerson = 8
	}
	if l.ThumbnailDecodes == 0 {
		l.ThumbnailDecodes = 4
	}
	setDur(&l.BodyReadTimeout, 60*time.Second)
	if l.UploadBytes == 0 {
		l.UploadBytes = 100 << 20
	}
	if l.UploadFiles == 0 {
		l.UploadFiles = 10000
	}
	setDur(&l.UploadReadTimeout, 10*time.Minute)
	return l
}

// TokensCfg limits personal API tokens.
type TokensCfg struct {
	// GroupsMaxAge is how long after the owner's last sign-in a token keeps
	// working; default 7 days. A token acts with the groups seen at that
	// sign-in, so a group the provider removed, or a person it removed,
	// cannot live on through a token for longer.
	GroupsMaxAge metav1.Duration `json:"groupsMaxAge"`
	// MaxLifetime is the longest expiry a new token may have; zero allows
	// tokens that never expire.
	MaxLifetime metav1.Duration `json:"maxLifetime"`
}

// ContainerImagesCfg says whether people may run an image of their choice,
// and from which registries.
type ContainerImagesCfg struct {
	// Enabled; omitted means true.
	Enabled *bool `json:"enabled,omitempty"`
	// AllowedRegistries are registry hosts (docker.io,
	// registry.example.com:5000) or host and path prefixes (ghcr.io/example);
	// empty allows any registry.
	AllowedRegistries []string `json:"allowedRegistries,omitempty"`
}

// IsEnabled reports whether people may run an image of their choice.
func (c ContainerImagesCfg) IsEnabled() bool { return c.Enabled == nil || *c.Enabled }

// Auth selects how people sign in.
type Auth struct {
	Local struct {
		Enabled bool `json:"enabled"`
	} `json:"local"`
	OIDC *OIDC `json:"oidc,omitempty"`
	// DeviceLogin is the sign-in of a coding agent that a person approves
	// in the browser (/llms.txt, /api/auth/device, the page /device).
	DeviceLogin DeviceLoginCfg `json:"deviceLogin"`
}

// DeviceLoginCfg turns the device login on or off.
type DeviceLoginCfg struct {
	// Enabled false serves no device login and no /llms.txt, which tells an
	// agent to start one: agents then use a token a person makes in
	// Settings. Default true.
	Enabled *bool `json:"enabled,omitempty"`
}

// IsEnabled is Enabled with its default.
func (c DeviceLoginCfg) IsEnabled() bool { return c.Enabled == nil || *c.Enabled }

// OIDC configures one OpenID Connect provider.
type OIDC struct {
	Issuer           string   `json:"issuer"`
	ClientID         string   `json:"clientID"`
	ClientSecretFile string   `json:"clientSecretFile,omitempty"`
	DisplayName      string   `json:"displayName,omitempty"`
	Scopes           []string `json:"scopes,omitempty"`
	// UsernameClaim names the display-name claim (default preferred_username).
	UsernameClaim string `json:"usernameClaim,omitempty"`
	// GroupsClaim is a dotted path to the groups claim (default groups).
	GroupsClaim string `json:"groupsClaim,omitempty"`
	// RolesClaim is a dotted path to a claim listing the provider's roles
	// (resource_access.<client>.roles); empty reads none.
	RolesClaim         string          `json:"rolesClaim,omitempty"`
	RevalidateInterval metav1.Duration `json:"revalidateInterval,omitempty"`
	OutageGrace        metav1.Duration `json:"outageGrace,omitempty"`
	// Dial maps host:port to host:port, for dev setups only.
	Dial map[string]string `json:"dial,omitempty"`
}

// Roles binds groups to roles. Empty Member.Groups means every signed-in
// person is a member.
type Roles struct {
	PlatformAdmin RoleBinding `json:"platformAdmin"`
	TemplateAdmin RoleBinding `json:"templateAdmin"`
	Member        RoleBinding `json:"member"`
}

// RoleBinding lists the groups that hold a role, verbatim as the IdP emits them.
type RoleBinding struct {
	Groups []string `json:"groups,omitempty"`
}

// URLs says where apps are served.
type URLs struct {
	Mode       string `json:"mode"` // path or subdomain
	UIHost     string `json:"uiHost,omitempty"`
	AppsHost   string `json:"appsHost,omitempty"`
	AppsDomain string `json:"appsDomain,omitempty"`
	Scheme     string `json:"scheme,omitempty"`
}

// Namespaces says where workspaces live.
type Namespaces struct {
	Mode   string `json:"mode"` // shared, per-user or per-team
	Shared string `json:"shared,omitempty"`
	Prefix string `json:"prefix,omitempty"`
	Teams  []Team `json:"teams,omitempty"`
}

// Team maps an IdP group to a namespace slug in per-team mode.
type Team struct {
	Group string `json:"group"`
	Slug  string `json:"slug"`
	// StorageLimit is the total storage the team's claims may request. Unset
	// means the default, storage.teamStorage.limit.
	StorageLimit *resource.Quantity `json:"storageLimit,omitempty"`
}

// The values of identity.uidMode.
const (
	UIDModeFixed     = "fixed"
	UIDModeAllocated = "allocated"
)

// IdentityCfg configures POSIX uid assignment.
type IdentityCfg struct {
	UIDMode  string  `json:"uidMode"` // fixed or allocated
	UIDRange IDRange `json:"uidRange"`
	// GIDRange is where groups get their gid, the first time a shared folder
	// of the group needs one. It must not overlap UIDRange.
	GIDRange IDRange `json:"gidRange"`
	// StaleAfter is how long since last login before a person shown in a
	// sharing list is marked no longer active (never auto-removed).
	StaleAfter metav1.Duration `json:"staleAfter"`
}

// IDRange is an inclusive range of POSIX ids.
type IDRange struct {
	First int64 `json:"first"`
	Last  int64 `json:"last"`
}

// SessionCfg configures sessions.
type SessionCfg struct {
	TTL metav1.Duration `json:"ttl"`
	// SweepEvery is how often each gateway deletes expired sessions.
	SweepEvery metav1.Duration `json:"sweepEvery"`
}

// SharingCfg configures sharing.
type SharingCfg struct {
	AllowOneHost bool `json:"allowOneHost"`
}

// Load reads, strictly decodes, defaults and validates the file at path.
func Load(path string) (Platform, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return Platform{}, fmt.Errorf("read config: %w", err)
	}
	return Parse(path, data)
}

// Parse strictly decodes, defaults and validates data, the content of a
// config file; name is what errors call it.
func Parse(name string, data []byte) (Platform, error) {
	var p Platform
	js, err := yaml.YAMLToJSON(data)
	if err != nil {
		return p, fmt.Errorf("parse %s: %w", name, err)
	}
	// sigs.k8s.io/json reports unknown fields with their full dotted path.
	strict, err := json.UnmarshalStrict(js, &p)
	if err != nil {
		return p, fmt.Errorf("decode %s: %w", name, err)
	}
	if len(strict) > 0 {
		return p, fmt.Errorf("decode %s: %w", name, errors.Join(strict...))
	}
	// What is set is only known before the defaults fill the rest in.
	misplaced := errors.Join(p.misplaced(), p.mirrorWithoutURL(), p.nodeWithoutLocation())
	p.applyDefaults()
	if err := errors.Join(misplaced, p.Validate()); err != nil {
		return p, fmt.Errorf("%s: %w", name, err)
	}
	return p, nil
}

// mirrorWithoutURL is an error when a trust bundle or an auth Secret
// is set and no mirror url is. It reads the file as written, before any
// default is filled in.
func (p Platform) mirrorWithoutURL() error {
	m := p.Environments.Mirror
	if m.URL != "" {
		return nil
	}
	var errs []error
	if m.TrustBundle != (TrustBundle{}) {
		errs = append(errs, errors.New("environments.mirror.trustBundle: is set without environments.mirror.url, so it means nothing"))
	}
	if m.AuthSecret != "" {
		errs = append(errs, errors.New("environments.mirror.authSecret: is set without environments.mirror.url, so it means nothing"))
	}
	return errors.Join(errs...)
}

// nodeWithoutLocation is an error when environments.node is set and the
// location is not node. It reads the file as written, before the location
// defaults to home.
func (p Platform) nodeWithoutLocation() error {
	e := p.Environments
	if e.Location != EnvironmentsNode && e.Node != (NodeEnvironments{}) {
		return errors.New("environments.node: is set but environments.location is not node, so it means nothing")
	}
	return nil
}

func (p *Platform) applyDefaults() {
	setStr(&p.Executor, ExecutorKubernetes)
	if p.Executor == ExecutorDocker {
		setStr(&p.Docker.Socket, DefaultDockerSocket)
		if p.Docker.ProxyPort == 0 {
			p.Docker.ProxyPort = DefaultProxyPort
		}
	}
	setStr(&p.URLs.Mode, "path")
	setStr(&p.Namespaces.Mode, "shared")
	setStr(&p.Namespaces.Shared, model.DefaultWorkspaceNamespace)
	setStr(&p.Namespaces.Prefix, model.ProductName)
	setStr(&p.Identity.UIDMode, UIDModeAllocated)
	if p.Identity.UIDRange.First == 0 && p.Identity.UIDRange.Last == 0 {
		p.Identity.UIDRange.First, p.Identity.UIDRange.Last = 100000, 199999
	}
	if p.Identity.GIDRange.First == 0 && p.Identity.GIDRange.Last == 0 {
		p.Identity.GIDRange.First, p.Identity.GIDRange.Last = 200000, 299999
	}
	p.Storage.applyDefaults()
	setStr(&p.Environments.Location, EnvironmentsHome)
	if p.Environments.Location == EnvironmentsNode && p.Environments.Node.SizeLimit == nil {
		v := resource.MustParse(DefaultEnvsSize)
		p.Environments.Node.SizeLimit = &v
	}
	if m := &p.Environments.Mirror; m.URL != "" {
		setStr(&m.TrustBundle.ConfigMap, DefaultTrustBundleConfigMap)
		setStr(&m.TrustBundle.Key, DefaultTrustBundleKey)
	}
	p.Branding.applyDefaults()
	p.Limits.applyDefaults()
	p.AgentTokens.applyDefaults()
	if p.AI.Identity == "" {
		p.AI.Identity = "shared"
	}
	if p.Backup.S3 != nil {
		p.Backup.S3.applyDefaults()
	}
	setDur(&p.Identity.StaleAfter, 90*24*time.Hour)
	setDur(&p.Sessions.TTL, 12*time.Hour)
	setDur(&p.Sessions.SweepEvery, 5*time.Minute)
	setDur(&p.API.Tokens.GroupsMaxAge, 7*24*time.Hour)
	p.API.Limits = p.API.Limits.WithDefaults()
	setDur(&p.AI.Timeout, 60*time.Second)
	setDur(&p.Memory.Timeout, 10*time.Second)
	setDur(&p.Memory.AddTimeout, 120*time.Second)
	setDur(&p.Memory.RecallTimeout, 2*time.Second)
	if p.Workflows.Registry.Set() {
		setStr(&p.Workflows.Registry.CredentialsDir, DefaultWorkflowRegistryCredentialsDir)
	}
	if p.Workflows.Events.RunsPerHour == 0 {
		p.Workflows.Events.RunsPerHour = DefaultEventRunsPerHour
	}
	setStr(&p.Memory.APIKeySecret.Name, "mem0-admin-key")
	setStr(&p.Memory.APIKeySecret.Key, "api-key")
	setDur(&p.Frames.Timeout, 10*time.Second)
	setStr(&p.Frames.Service, "frames")
	setStr(&p.Audit.Read.Service, "audit")
	if p.AI.DailyTokensPerUser == 0 {
		p.AI.DailyTokensPerUser = 200000
	}
	if p.AI.MaxInputRunes == 0 {
		p.AI.MaxInputRunes = 24000
	}
	setStr(&p.AI.Agent.Template, "pi")
	if p.AI.Agent.MaxRequestBytes == 0 {
		p.AI.Agent.MaxRequestBytes = 8 << 20
	}
	if p.AI.Agent.AppTools == "" {
		p.AI.Agent.AppTools = "deferred"
	}
	if p.IdleStop.MinMinutes == 0 {
		p.IdleStop.MinMinutes = 10
	}
	if p.IdleStop.MaxMinutes == 0 {
		p.IdleStop.MaxMinutes = 7 * 24 * 60
	}
	setDur(&p.Source.Previews.PollInterval, DefaultPreviewPoll)
	if p.Source.Previews.MaxPerApp == 0 {
		p.Source.Previews.MaxPerApp = model.MaxPreviewMax
	}
	setStr(&p.Source.Previews.GitHub.APIURL, DefaultGitHubAPI)
	if p.URLs.UIHost != "" {
		setStr(&p.MCP.PublicURL, p.URLs.URLScheme()+"://"+p.URLs.UIHost)
	}
	if p.MCP.OAuth.Enabled && p.MCP.PublicURL != "" {
		setStr(&p.MCP.OAuth.Audience, strings.TrimRight(p.MCP.PublicURL, "/")+"/mcp")
	}
	setStr(&p.Slack.Connector, "slack")
	if o := p.Auth.OIDC; o != nil {
		setStr(&o.UsernameClaim, "preferred_username")
		setStr(&o.GroupsClaim, "groups")
		setDur(&o.RevalidateInterval, 5*time.Minute)
		setDur(&o.OutageGrace, 15*time.Minute)
	}
}

func setStr(s *string, def string) {
	if *s == "" {
		*s = def
	}
}

func setDur(d *metav1.Duration, def time.Duration) {
	if d.Duration == 0 {
		d.Duration = def
	}
}

// Validate returns every problem joined, each naming its config key. The
// messages are for operators (logs, helm install), not end-user copy.
func (p Platform) Validate() error {
	var errs []error
	bad := func(key, format string, a ...any) {
		errs = append(errs, fmt.Errorf("%s: %s", key, fmt.Sprintf(format, a...)))
	}
	positive := func(key string, d metav1.Duration) {
		if d.Duration <= 0 {
			bad(key, "%s must be positive", d.Duration)
		}
	}
	positive("sessions.ttl", p.Sessions.TTL)
	positive("sessions.sweepEvery", p.Sessions.SweepEvery)
	positive("identity.staleAfter", p.Identity.StaleAfter)
	positive("api.tokens.groupsMaxAge", p.API.Tokens.GroupsMaxAge)
	if l := p.API.Limits; l.StreamsPerPerson < 1 {
		bad("api.limits.streamsPerPerson", "%d must be at least 1", l.StreamsPerPerson)
	}
	if l := p.API.Limits; l.ThumbnailDecodes < 1 {
		bad("api.limits.thumbnailDecodes", "%d must be at least 1", l.ThumbnailDecodes)
	}
	positive("api.limits.bodyReadTimeout", p.API.Limits.BodyReadTimeout)
	if l := p.API.Limits; l.UploadBytes < 1 {
		bad("api.limits.uploadBytes", "%d must be at least 1", l.UploadBytes)
	}
	if l := p.API.Limits; l.UploadFiles < 1 {
		bad("api.limits.uploadFiles", "%d must be at least 1", l.UploadFiles)
	}
	positive("api.limits.uploadReadTimeout", p.API.Limits.UploadReadTimeout)
	if p.Chat.UploadBytes < 0 {
		bad("chat.uploadBytes", "%d must be at least 1 (0 is the default, 25 MiB)", p.Chat.UploadBytes)
	}
	if p.API.Tokens.MaxLifetime.Duration < 0 {
		bad("api.tokens.maxLifetime", "%s must not be negative (zero allows tokens that never expire)", p.API.Tokens.MaxLifetime.Duration)
	}
	if is := p.IdleStop; is.MinMinutes < 1 {
		bad("idleStop.minMinutes", "%d must be at least 1", is.MinMinutes)
	} else if is.MaxMinutes < is.MinMinutes {
		bad("idleStop.maxMinutes", "%d is below minMinutes %d", is.MaxMinutes, is.MinMinutes)
	} else if is.DefaultMinutes == 0 && !is.MayTurnOff() {
		bad("idleStop.defaultMinutes", "0 (Off) needs allowOff: set a default between %d and %d", is.MinMinutes, is.MaxMinutes)
	} else if is.DefaultMinutes != 0 && (is.DefaultMinutes < is.MinMinutes || is.DefaultMinutes > is.MaxMinutes) {
		bad("idleStop.defaultMinutes", "%d is outside %d to %d (0 is Off)", is.DefaultMinutes, is.MinMinutes, is.MaxMinutes)
	}
	if p.Connectors.Enabled && p.MCP.PublicURL == "" {
		bad("connectors", "enabled needs mcp.publicURL (or urls.uiHost): the OAuth redirect address is built from it")
	}
	if p.Connectors.Enabled && !p.MCP.Enabled {
		bad("connectors", "enabled needs mcp.enabled: agents reach connectors only through the MCP endpoint")
	}
	if o := p.MCP.OAuth; o.Enabled {
		switch {
		case !p.MCP.Enabled:
			bad("mcp.oauth.enabled", "needs mcp.enabled: the tokens are for the MCP endpoint")
		case p.Auth.OIDC == nil:
			bad("mcp.oauth.enabled", "needs auth.oidc: the tokens come from the provider people sign in at")
		}
		if u, err := url.Parse(o.Audience); err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" || u.Fragment != "" || u.RawQuery != "" {
			bad("mcp.oauth.audience", "%q is not an absolute http or https address without a query or fragment (default: mcp.publicURL joined with /mcp)", o.Audience)
		}
	}
	if p.Connectors.Enabled && !filepath.IsAbs(p.Connectors.Policy.RulesDir) {
		bad("connectors.policy.rulesDir", "%q is not an absolute directory: connectors need the rules every call is checked against", p.Connectors.Policy.RulesDir)
	}
	p.Slack.validate(p, bad)
	for i, h := range p.Connectors.InternalHosts {
		if h == "" || strings.ContainsAny(h, ":/@?# \t") {
			bad(fmt.Sprintf("connectors.internalHosts[%d]", i), "%q is not a host name such as mcp-slack.tapas.svc (no scheme, port or path)", h)
		}
	}
	if p.AI.Enabled && (p.AI.Provider == "" || p.AI.Model == "") {
		bad("ai", "enabled needs ai.provider and ai.model")
	}
	switch p.AI.Agent.AppTools {
	case "", "hidden", "deferred", "direct":
	default:
		bad("ai.agent.appTools", "must be hidden, deferred or direct, got %q", p.AI.Agent.AppTools)
	}
	size := 0
	for _, name := range slices.Sorted(maps.Keys(p.AI.Agent.Skills)) {
		size += len(p.AI.Agent.Skills[name])
		if err := checkSkill(name, p.AI.Agent.Skills[name]); err != nil {
			bad(fmt.Sprintf("ai.agent.skills[%s]", name), "%v", err)
		}
	}
	if size > maxSkills {
		bad("ai.agent.skills", "%d bytes together, more than %d", size, maxSkills)
	}
	for _, id := range slices.Sorted(maps.Keys(p.AI.Agent.Limits)) {
		l, key := p.AI.Agent.Limits[id], fmt.Sprintf("ai.agent.limits[%s]", id)
		switch {
		case id == "" || strings.TrimSpace(id) != id || strings.ContainsFunc(id, unicode.IsControl):
			bad(key, "is not a model id")
		case l == (ModelLimits{}):
			bad(key, "sets neither contextWindow nor maxOutput")
		}
		if l.ContextWindow < 0 || l.ContextWindow > MaxContextWindow {
			bad(key+".contextWindow", "%d must be from 1 to %d tokens", l.ContextWindow, MaxContextWindow)
		}
		if l.MaxOutput < 0 || l.MaxOutput > MaxContextWindow || (l.ContextWindow > 0 && l.MaxOutput > l.ContextWindow) {
			bad(key+".maxOutput", "%d must be from 1 token to the context window", l.MaxOutput)
		}
	}
	if n := p.Nebi; n.Enabled {
		if u, err := url.Parse(n.URL); n.URL == "" || err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
			bad("nebi.url", "%q: enabled needs Nebi's http or https address", n.URL)
		}
		if p.Environments.PixiImage == "" {
			bad("environments.pixiImage", "required with nebi.enabled: an image with pixi on PATH installs the environments")
		}
		if p.Auth.OIDC == nil {
			bad("nebi", "enabled needs auth.oidc: Nebi is asked with the person's OIDC ID token")
		}
	}
	if r := p.Workflows.Registry; r.Set() {
		if _, _, _, err := r.endpoint(); err != nil {
			bad("workflows.registry.url", "%v", err)
		}
	}
	if e := p.Workflows.Events; e.Enabled && !p.Workflows.Enabled {
		bad("workflows.events.enabled", "needs workflows.enabled")
	}
	if n := p.Workflows.Events.RunsPerHour; n < 1 || n > MaxEventRunsPerHour {
		bad("workflows.events.runsPerHour", "must be 1 to %d", MaxEventRunsPerHour)
	}
	for i, h := range p.Workflows.Imports.AllowHosts {
		if h == "" || strings.ContainsAny(h, ":/@?# \t") {
			bad(fmt.Sprintf("workflows.imports.allowHosts[%d]", i), "%q is not a host name such as git.example.com (no scheme, port or path)", h)
		}
	}
	if m := p.Memory; m.Enabled {
		if u, err := url.Parse(m.URL); m.URL == "" || err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
			bad("memory.url", "enabled needs mem0's http or https address with a host (the value is not shown: it may hold a credential)")
		} else if u.User != nil {
			// Not echoed: the value may hold a password, and Go would send it to mem0 as Basic auth.
			bad("memory.url", "must not carry a user name or password: mem0's key comes from apiKeySecret")
		} else if strings.ContainsAny(m.URL, "?#") {
			bad("memory.url", "must be mem0's address only, without a query or fragment (the value is not shown: it may hold a token)")
		}
		positive("memory.timeout", m.Timeout)
		positive("memory.addTimeout", m.AddTimeout)
		positive("memory.recallTimeout", m.RecallTimeout)
		if n := m.APIKeySecret.Name; n != "" {
			if msgs := validation.IsDNS1123Subdomain(n); len(msgs) > 0 {
				bad("memory.apiKeySecret.name", "%q is not a valid Secret name: %s", n, strings.Join(msgs, "; "))
			}
		}
		if k := m.APIKeySecret.Key; k != "" {
			if msgs := validation.IsConfigMapKey(k); len(msgs) > 0 {
				bad("memory.apiKeySecret.key", "%q is not a valid Secret data key: %s", k, strings.Join(msgs, "; "))
			}
		}
		if ns := m.APIKeySecret.Namespace; ns == "" {
			bad("memory.apiKeySecret.namespace", "required with memory.enabled: the namespace of mem0's admin key Secret")
		} else if msgs := validation.IsDNS1123Label(ns); len(msgs) > 0 {
			bad("memory.apiKeySecret.namespace", "%q is not a valid namespace name: %s", ns, strings.Join(msgs, "; "))
		}
	}
	if sl := p.GapReports.Slack; sl.Channel != "" {
		if !slackChannelID.MatchString(sl.Channel) {
			bad("gapReports.slack.channel", "%q is not a channel id (C or G and capitals or digits, shown in the channel's details in Slack): a name cannot be read back to check for an earlier message", sl.Channel)
		}
		if !filepath.IsAbs(sl.BotTokenFile) {
			bad("gapReports.slack.botTokenFile", "required with gapReports.slack.channel: the absolute path of a file holding the Slack app's bot token")
		}
		if sl.APIURL != "" {
			if u, err := url.Parse(sl.APIURL); err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil {
				bad("gapReports.slack.apiURL", "must be an https address without a user name or password")
			}
		}
	}
	if p.GapReports.Retention.ClosedDays < 0 {
		bad("gapReports.retention.closedDays", "%d must be 0 (keep every report) or more", p.GapReports.Retention.ClosedDays)
	}
	if g := p.GapReports.GitHub; g.Repository != "" {
		if !gapRepository.MatchString(g.Repository) {
			bad("gapReports.github.repository", "%q is not owner/name", g.Repository)
		}
		if !filepath.IsAbs(g.TokenFile) {
			bad("gapReports.github.tokenFile", "required with gapReports.github.repository: the absolute path of a file holding the platform's token")
		}
		if g.APIURL != "" {
			if u, err := url.Parse(g.APIURL); err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil {
				bad("gapReports.github.apiURL", "must be an https address without a user name or password")
			}
		}
	}
	switch p.AI.Identity {
	case "shared":
	case "person":
		a := p.AI
		if a.Provider != "openai" {
			bad("ai.provider", "must be openai with ai.identity person: the pack's endpoint speaks the OpenAI format")
		}
		if a.BaseURL == "" {
			bad("ai.baseURL", "required with ai.identity person: it is the pack's internal endpoint")
		}
		if !p.AgentTokens.Enabled {
			bad("agentTokens.enabled", "required with ai.identity person: the pack is called with a token the broker mints")
		} else {
			found := false
			for _, s := range p.AgentTokens.Services {
				found = found || s.Name == a.Person.Service
			}
			if !found {
				bad("ai.person.service", "must name an entry of agentTokens.services: the broker mints the pack's token from it")
			}
		}
		if u, err := url.Parse(a.Person.KeyManagerURL); a.Person.KeyManagerURL == "" || err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
			bad("ai.person.keyManagerURL", "needs the key manager's http or https address with a host (the value is not shown: it may hold a credential)")
		} else if u.User != nil {
			bad("ai.person.keyManagerURL", "must not carry a user name or password")
		} else if strings.ContainsAny(a.Person.KeyManagerURL, "?#") {
			bad("ai.person.keyManagerURL", "must be the key manager's address only, without a query or fragment (the value is not shown: it may hold a token)")
		}
	default:
		bad("ai.identity", "must be shared or person, got %q", p.AI.Identity)
	}
	if f := p.Frames; f.Enabled {
		if u, err := url.Parse(f.URL); f.URL == "" || err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
			bad("frames.url", "enabled needs Frames' http or https address with a host (the value is not shown: it may hold a credential)")
		} else if u.User != nil {
			// Not echoed: the value may hold a password, and Go would send it to Frames as Basic auth.
			bad("frames.url", "must not carry a user name or password: Frames is called with the agent's token")
		} else if strings.ContainsAny(f.URL, "?#") {
			bad("frames.url", "must be Frames' address only, without a query or fragment (the value is not shown: it may hold a token)")
		}
		positive("frames.timeout", f.Timeout)
		if !p.Connectors.Enabled {
			bad("connectors.enabled", "required with frames.enabled: agents reach Frames as the built-in connector frames on Tapas's MCP endpoint")
		}
		if !p.AgentTokens.Enabled {
			bad("agentTokens.enabled", "required with frames.enabled: Frames is called with a token the broker mints")
		} else {
			found := false
			for _, s := range p.AgentTokens.Services {
				if s.Name != f.Service {
					continue
				}
				found = true
				if token.Scope(s.MinTokenScope) != token.ScopeRead {
					bad("agentTokens.services[].minTokenScope", "must be read for the service frames.service names: an agent with a read token may use Frames")
				}
			}
			if !found {
				bad("frames.service", "must name an entry of agentTokens.services: the broker mints Frames' token from it")
			}
		}
	}
	if !p.Auth.Local.Enabled && p.Auth.OIDC == nil {
		bad("auth", "no way to sign in: enable auth.local or configure auth.oidc")
	}
	if o := p.Auth.OIDC; o != nil {
		if o.Issuer == "" {
			bad("auth.oidc.issuer", "required")
		}
		if o.ClientID == "" {
			bad("auth.oidc.clientID", "required")
		}
		if p.URLs.UIHost == "" {
			bad("urls.uiHost", "required with auth.oidc: the sign-in redirect address is built from it, never from a request's Host header")
		}
		positive("auth.oidc.revalidateInterval", o.RevalidateInterval)
		positive("auth.oidc.outageGrace", o.OutageGrace)
		// A sign-in must not ask for an offline token: the browser's session
		// would keep it (Q92, Q99). The items are joined with spaces into the
		// request's scope, so a word inside an item counts too.
		if slices.Contains(strings.Fields(strings.Join(o.Scopes, " ")), "offline_access") {
			bad("auth.oidc.scopes", "must not list offline_access: a sign-in would keep an offline token in the browser's session; remove it")
		}
	}
	switch p.URLs.Mode {
	case "path":
		if p.URLs.AppsDomain != "" {
			bad("urls.appsDomain", "only applies when urls.mode is subdomain")
		}
	case "subdomain":
		if p.URLs.AppsDomain == "" {
			bad("urls.appsDomain", "required when urls.mode is subdomain")
		}
	default:
		bad("urls.mode", "%q is not path or subdomain", p.URLs.Mode)
	}
	if p.URLs.AppsOnOtherHost() && p.URLs.UIHost == "" {
		bad("urls.uiHost", "required when apps are served on another host: it is where people get a ticket to open an app")
	}
	if p.AppApprovals.Enabled && p.Sharing.AllowOneHost && !p.URLs.AppsOnOtherHost() {
		// A shared app's script on the UI's origin could decide a request
		// in the approver's browser, with their session.
		bad("appApprovals.enabled", "needs apps on a host of their own (urls.appsHost or urls.mode subdomain) while sharing.allowOneHost is on: an app on the UI's host could decide for the person opening it")
	}
	switch p.Namespaces.Mode {
	case "shared", "per-user":
	case "per-team":
		if len(p.Namespaces.Teams) == 0 {
			bad("namespaces.teams", "at least one team is required when namespaces.mode is per-team")
		}
	default:
		bad("namespaces.mode", "%q is not shared, per-user or per-team", p.Namespaces.Mode)
	}
	for i, t := range p.Namespaces.Teams {
		if msgs := validation.IsDNS1123Label(t.Slug); len(msgs) > 0 {
			bad(fmt.Sprintf("namespaces.teams[%d].slug", i), "%q: %s", t.Slug, strings.Join(msgs, "; "))
		}
	}
	switch p.Identity.UIDMode {
	case UIDModeFixed, UIDModeAllocated:
	default:
		bad("identity.uidMode", "%q is not fixed or allocated", p.Identity.UIDMode)
	}
	if r := p.Identity.UIDRange; r.First <= 0 || r.Last < r.First {
		bad("identity.uidRange", "first %d, last %d is not a positive ascending range", r.First, r.Last)
	}
	if r, u := p.Identity.GIDRange, p.Identity.UIDRange; r.First <= 0 || r.Last < r.First {
		bad("identity.gidRange", "first %d, last %d is not a positive ascending range", r.First, r.Last)
	} else if r.First <= u.Last && u.First <= r.Last {
		bad("identity.gidRange", "%d to %d overlaps identity.uidRange %d to %d", r.First, r.Last, u.First, u.Last)
	}
	spec := p.Storage.Spec()
	if err := spec.Validate(); err != nil {
		errs = append(errs, err)
	}
	switch p.Environments.Location {
	case EnvironmentsHome:
	case EnvironmentsNode:
		size := p.Environments.Node.SizeLimit
		if size == nil || size.Sign() <= 0 {
			bad("environments.node.sizeLimit", "must be positive")
		} else if sc := spec.Scratch; sc.SizeLimit != nil && sc.TmpSizeLimit != nil && sc.DiskLimit != nil {
			need := sc.SizeLimit.DeepCopy()
			need.Add(*sc.TmpSizeLimit)
			need.Add(*size)
			if sc.DiskLimit.Cmp(need) < 0 {
				bad("storage.scratch.diskLimit", "%s is less than sizeLimit plus tmpSizeLimit plus environments.node.sizeLimit (%s)", sc.DiskLimit.String(), need.String())
			}
		}
	default:
		bad("environments.location", "%q is not home or node", p.Environments.Location)
	}
	if m := p.Environments.Mirror; m.URL != "" {
		if err := validMirrorURL(m.URL); err != nil {
			bad("environments.mirror.url", "%v", err)
		}
		if errs := validation.IsDNS1123Subdomain(m.TrustBundle.ConfigMap); len(errs) > 0 {
			bad("environments.mirror.trustBundle.configMap", "%q is not a ConfigMap name: %s", m.TrustBundle.ConfigMap, strings.Join(errs, "; "))
		}
		if !trustKeyRe.MatchString(m.TrustBundle.Key) {
			bad("environments.mirror.trustBundle.key", "%q must be a ConfigMap key: letters, digits, '-', '_' or '.'", m.TrustBundle.Key)
		}
		if m.AuthSecret != "" {
			if errs := validation.IsDNS1123Subdomain(m.AuthSecret); len(errs) > 0 {
				bad("environments.mirror.authSecret", "%q is not a Secret name: %s", m.AuthSecret, strings.Join(errs, "; "))
			}
		}
	}
	if d := p.Source.Previews.PollInterval.Duration; d < MinPreviewPoll {
		bad("source.previews.pollInterval", "%s is below the minimum %s", d, MinPreviewPoll)
	}
	if n := p.Source.Previews.MaxPerApp; n < 1 || n > model.MaxPreviewMax {
		bad("source.previews.maxPerApp", "%d is not between 1 and %d", n, model.MaxPreviewMax)
	}
	// The message never repeats the address: it may hold a password.
	if u, err := url.Parse(p.Source.Previews.GitHub.APIURL); err != nil || u.Hostname() == "" || u.User != nil || u.Scheme != "http" && u.Scheme != "https" {
		bad("source.previews.github.apiURL", "must be an http or https address with a host and no user name or password")
	}
	if p.Backup.S3 != nil {
		p.Backup.S3.validate(bad)
	}
	p.Branding.validate(bad)
	p.Analytics.validate(bad)
	p.Limits.validate(bad)
	p.AgentTokens.validate(p.Auth.OIDC, bad)
	p.Audit.Export.validate(bad)
	p.Audit.Read.validate(p.AgentTokens, bad)
	p.validateExecutor(bad)
	if p.Limits.Namespace.IsSet() && p.Namespaces.Mode == "shared" {
		bad("limits.namespace", "only applies when namespaces.mode is per-user or per-team: in the shared namespace one quota would cap everyone together")
	}
	if n := p.Workloads.RuntimeClassName; n != "" {
		if msgs := validation.IsDNS1123Subdomain(n); len(msgs) > 0 {
			bad("workloads.runtimeClassName", "%q is not a RuntimeClass name: %s", n, strings.Join(msgs, "; "))
		}
	}
	for i, r := range p.ContainerImages.AllowedRegistries {
		if r == "" || strings.Contains(r, "://") || strings.ContainsAny(r, " \t\n") {
			bad(fmt.Sprintf("containerImages.allowedRegistries[%d]", i), "%q is not a registry host such as ghcr.io or a host and path such as ghcr.io/example", r)
		}
	}
	return errors.Join(errs...)
}

// AppsOnOtherHost is true when apps are not served from the UI's host. An
// empty AppsHost with no AppsDomain means apps share the UI host.
func (u URLs) AppsOnOtherHost() bool {
	return u.AppsDomain != "" || u.AppsHost != "" && u.AppsHost != u.UIHost
}

// UIInAppsDomain is true when the web UI's host is the apps' domain or a host
// inside it. An app could then be given the web UI's own host, so the web UI
// frames no app there (Home's app block) and no app names it as a framer.
func (u URLs) UIInAppsDomain() bool {
	if u.UIHost == "" || u.AppsDomain == "" {
		return false
	}
	ui, apps := strings.ToLower(u.UIHost), strings.ToLower(u.AppsDomain)
	return ui == apps || strings.HasSuffix(ui, "."+apps)
}

// SecureCookies is true when the gateway's cookies are Secure: always with
// https, and with http only when forced (--secure-cookies).
func (u URLs) SecureCookies(force bool) bool {
	return force || u.URLScheme() == "https"
}

// URLScheme is the scheme of absolute URLs: urls.scheme, https when unset.
func (u URLs) URLScheme() string {
	if u.Scheme == "" {
		return "https"
	}
	return u.Scheme
}

// validMirrorURL is an error unless raw is an oci or https url with a host,
// no user name or password, no query string or fragment, and no
// whitespace, quotes or control characters (it ends up in the install
// step's environment and in pixi's TOML config, which apps can read, so it
// must hold no secret; a token in the path cannot be told apart and is the
// admin's to keep out). The message never repeats the address: it may hold
// a password.
func validMirrorURL(raw string) error {
	for _, r := range raw {
		if unicode.IsSpace(r) || unicode.IsControl(r) || strings.ContainsRune("\"'`", r) {
			return errors.New("has a space, quote or control character")
		}
	}
	u, err := url.Parse(raw)
	if err != nil {
		return errors.New("is not a url")
	}
	if u.Scheme != "oci" && u.Scheme != "https" {
		return errors.New("must start with oci:// or https://")
	}
	if u.Host == "" {
		return errors.New("has no host")
	}
	if u.User != nil {
		return errors.New("must not have a user name or password")
	}
	if u.RawQuery != "" || u.ForceQuery || strings.ContainsRune(raw, '#') {
		return errors.New("must not have a query string (?) or fragment (#): apps can read the address, so it must hold no secret")
	}
	return nil
}
