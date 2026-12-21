// Package aisettings is the AI settings in force: the platform config's
// ai.provider, ai.baseURL, ai.model and key (JAVO_AI_API_KEY), with what a
// platform admin set in Admin > Models in their place. The model features,
// the coding agents' endpoint and the controller read it per call, so a
// change applies without a restart, on every gateway replica.
//
// The admin's key is sealed with Tink AEAD under the gateway's sessions key
// (the one key all replicas share, kept in a Kubernetes Secret, never in the
// database) and bound to this use, as the webhook secrets are. People's
// secrets use the HPKE keyset instead, whose private half only the
// controller holds; that does not fit here, because the gateway itself
// calls the model with the key. The key is never logged and never returned:
// only its last four characters are shown.
package aisettings

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/tink-crypto/tink-go/v2/tink"
	"go.opentelemetry.io/contrib/instrumentation/net/http/otelhttp"
	"go.opentelemetry.io/otel/propagation"

	"github.com/nebari-dev/javo/internal/ai"
	"github.com/nebari-dev/javo/internal/ai/agentproxy"
	"github.com/nebari-dev/javo/internal/ai/provider"
	"github.com/nebari-dev/javo/internal/config"
	"github.com/nebari-dev/javo/internal/httpx"
	"github.com/nebari-dev/javo/internal/model"
	"github.com/nebari-dev/javo/internal/reasons"
	"github.com/nebari-dev/javo/internal/store"
)

// Bounds of what an admin may set.
const (
	MaxKeyBytes     = 4096
	MaxModelRunes   = 200
	MaxBaseURLBytes = 512
)

// Where the key in force comes from (View.KeyFrom).
const (
	KeyFromSettings = "settings"
	KeyFromConfig   = "config"
	KeyFromNone     = "none"
)

// The config's ai.identity (View.Identity).
const (
	IdentityShared = "shared"
	IdentityPerson = "person"
)

// keyAD binds a sealed key to this use of the sessions key.
var keyAD = []byte("javo ai settings api key v1")

// Live is the AI settings in force. Config, ConfigKey, DB, Seal and Build
// are required.
type Live struct {
	// Config is the platform config's ai section, ConfigKey its key.
	Config    config.AICfg
	ConfigKey string
	DB        *store.Store
	// Seal seals and opens the admin's key: the gateway's sessions key.
	Seal tink.AEAD
	// Build makes the provider of a config (the registered adapters, behind
	// a circuit breaker).
	Build func(provider.Config) (provider.Provider, error)
	// Changed, when set, runs after each save or reset (the gateway runs
	// the new provider's self-test).
	Changed func()

	mu  sync.Mutex
	cur *state
	// listed is the provider's models of one revision (ProviderModels).
	listed *listing
}

// state is what one revision of the settings resolves to.
type state struct {
	rev string
	row *store.AISetting
	// models is the chat's models saved on Admin > Models; nil: the
	// config's.
	models *store.AIAgentModels
	// cfg is Config with the settings in place; key and keyFrom the key.
	cfg      config.AICfg
	key      string
	keyFrom  string
	backend  ai.Backend
	err      error
	upstream agentproxy.Upstream
	agent    bool
}

// Input is what an admin saves. The address is spoken to as an
// OpenAI-compatible server, whatever the platform config's provider. APIKey
// replaces the stored key; empty keeps it, unless RemoveKey.
type Input struct {
	BaseURL, Model string
	APIKey         string
	RemoveKey      bool
}

// FieldError is a refused field and why.
type FieldError struct {
	Field string
	Code  reasons.MessageCode
}

func (e *FieldError) Error() string { return e.Field + ": " + reasons.Msg(e.Code) }

// View is what an admin sees: the settings in force, where the key comes
// from, and the platform config's values.
type View struct {
	// Identity is the config's ai.identity: IdentityShared or
	// IdentityPerson.
	Identity string
	// Overridden is true while settings saved here are in force.
	Overridden               bool
	Provider, BaseURL, Model string
	// KeyStored is whether a key is stored here, KeyLast4 its end.
	KeyStored bool
	KeyLast4  string
	KeyFrom   string
	// ConfigProvider, ConfigBaseURL and ConfigModel are the platform
	// config's; ConfigKey whether it has a key.
	ConfigProvider, ConfigBaseURL, ConfigModel string
	ConfigKey                                  bool
	// AgentModels is the coding agents' and the chat's models in force,
	// the default first (model.AgentModels); ImageModels those of them that
	// take images. ModelsOverridden: they were saved on Admin > Models,
	// in place of the config's (ConfigAgentModels, ConfigImageModels).
	AgentModels, ImageModels             []string
	ModelsOverridden                     bool
	ConfigAgentModels, ConfigImageModels []string
	ModelsUpdatedAt                      time.Time
	UpdatedAt                            time.Time
}

// load returns the state of the stored revision, resolving it once per
// revision. The row is read on every call: another replica may have saved.
func (l *Live) load(ctx context.Context) (*state, error) {
	row, models, err := rows(ctx, l.DB)
	if err != nil {
		return nil, err
	}
	rev := revOf(row, models)
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.cur == nil || l.cur.rev != rev {
		l.cur = l.resolve(row, models)
	}
	return l.cur, nil
}

// rows reads the saved settings and models; nil for each not saved.
func rows(ctx context.Context, db *store.Store) (*store.AISetting, *store.AIAgentModels, error) {
	var row *store.AISetting
	r, err := db.AISettings().Get(ctx)
	switch {
	case errors.Is(err, store.ErrNotFound):
	case err != nil:
		return nil, nil, fmt.Errorf("read the AI settings: %w", err)
	default:
		row = &r
	}
	var models *store.AIAgentModels
	m, err := db.AIAgentModels().Get(ctx)
	switch {
	case errors.Is(err, store.ErrNotFound):
	case err != nil:
		return nil, nil, fmt.Errorf("read the AI models: %w", err)
	default:
		models = &m
	}
	return row, models, nil
}

// revOf is the revision of both rows: it changes when either does.
func revOf(row *store.AISetting, models *store.AIAgentModels) string {
	rev := ""
	if row != nil {
		rev = row.Rev
	}
	if models != nil {
		rev += "/" + models.Rev
	}
	return rev
}

// effective is c with the settings of row and the agent models of models in
// place; nil leaves that part alone. In person mode only the model of row
// applies: the address stays the config's (the pack's endpoint), which is
// where each person's token goes.
func effective(c config.AICfg, row *store.AISetting, models *store.AIAgentModels) config.AICfg {
	switch {
	case row == nil:
	case c.PersonMode():
		c.Model = row.Model
	default:
		c.Provider, c.BaseURL, c.Model = row.Provider, row.BaseURL, row.Model
	}
	if models != nil {
		c.Agent.Model, c.Agent.Models, c.Agent.ImageModels = models.Model, models.Models, models.ImageModels
	}
	return c
}

// agentSet is the agent models of c (model.NewAgentSet).
func agentSet(c config.AICfg) model.AgentSet {
	return model.NewAgentSet(c.AgentModel(), c.Agent.Models, c.Agent.ImageModels)
}

// sameEndpoint is whether settings for name at baseURL send to the server
// the config sends to, where the config's key may go.
func (l *Live) sameEndpoint(name, baseURL string) bool {
	return provider.SameServer(provider.Config{Provider: name, BaseURL: baseURL}, provider.Config{Provider: l.Config.Provider, BaseURL: l.Config.BaseURL})
}

func (l *Live) resolve(row *store.AISetting, models *store.AIAgentModels) *state {
	st := &state{row: row, models: models, cfg: effective(l.Config, row, models), backend: ai.Backend{Rev: "config"}}
	st.rev = revOf(row, models)
	if row != nil {
		st.backend.Rev = row.Rev
	}
	person := l.Config.PersonMode()
	switch {
	case person:
		// Each call carries the person's own token: no key is ever sent,
		// neither the config's nor one stored in shared mode.
		st.keyFrom = KeyFromNone
	case row != nil && row.KeySealed != nil:
		if k, err := l.Seal.Decrypt(row.KeySealed, keyAD); err == nil {
			st.key, st.keyFrom = string(k), KeyFromSettings
			break
		}
		slog.Warn("the AI key saved in Admin > Models does not open with this gateway's sessions key; save it again", "rev", row.Rev)
		fallthrough
	default:
		if l.ConfigKey != "" && (row == nil || l.sameEndpoint(row.Provider, row.BaseURL)) {
			st.key, st.keyFrom = l.ConfigKey, KeyFromConfig
		} else {
			st.keyFrom = KeyFromNone
		}
	}
	// An address an admin typed in the UI connects only where the guard
	// allows; the config's is used as it always was, and person mode uses
	// only the config's.
	var client *http.Client
	if row != nil && !person {
		client = &http.Client{Transport: guardedTransport()}
	}
	st.backend.Model = st.cfg.Model
	st.backend.Provider, st.err = l.Build(provider.Config{
		Provider: st.cfg.Provider, Model: st.cfg.Model, BaseURL: st.cfg.BaseURL, APIKey: st.key,
		Timeout: st.cfg.Timeout.Duration, HTTPClient: client,
	})
	if set := agentSet(st.cfg); set.Model != "" {
		// In person mode each person's own list replaces the other agent models.
		more := set.More
		if person {
			more = nil
		}
		st.agent = true
		st.upstream = agentproxy.Upstream{BaseURL: st.cfg.BaseURL, APIKey: st.key, Model: set.Model, More: more, Client: agentClient(st.cfg.Timeout.Duration, client != nil)}
	}
	return st
}

// Backend is the provider and model the AI features call now.
func (l *Live) Backend(ctx context.Context) (ai.Backend, error) {
	st, err := l.load(ctx)
	if err != nil {
		return ai.Backend{}, err
	}
	return st.backend, st.err
}

// Overridden reports whether settings saved in Admin > Models are in force.
func (l *Live) Overridden(ctx context.Context) (bool, error) {
	st, err := l.load(ctx)
	return err == nil && st.row != nil, err
}

// Upstream is where the coding agents' requests go now; false while there
// is no agent model (config.AICfg.AgentModel of the settings in force).
func (l *Live) Upstream(ctx context.Context) (agentproxy.Upstream, bool) {
	st, err := l.load(ctx)
	if err != nil {
		slog.Error("read the AI settings", "err", err)
		return agentproxy.Upstream{}, false
	}
	return st.upstream, st.agent
}

// AgentModel is the coding agents' model now, "" while there is none.
func (l *Live) AgentModel(ctx context.Context) string {
	up, ok := l.Upstream(ctx)
	if !ok {
		return ""
	}
	return up.Model
}

// Agent is the agent models in force; Model "" while agents have none.
func (l *Live) Agent(ctx context.Context) model.AgentSet {
	st, err := l.load(ctx)
	if err != nil {
		slog.Error("read the AI settings", "err", err)
		return model.AgentSet{}
	}
	return agentSet(st.cfg)
}

// AgentModelsOf is the agent models in force for one that reads the
// settings but holds no key (the controller): c with the saved settings
// and models in place.
func AgentModelsOf(db *store.Store, c config.AICfg) func(context.Context) (model.AgentSet, error) {
	return func(ctx context.Context) (model.AgentSet, error) {
		row, models, err := rows(ctx, db)
		if err != nil {
			return model.AgentSet{}, err
		}
		return agentSet(effective(c, row, models)), nil
	}
}

// AgentModelOf is the coding agents' default model of AgentModelsOf.
func AgentModelOf(db *store.Store, c config.AICfg) func(context.Context) (string, error) {
	set := AgentModelsOf(db, c)
	return func(ctx context.Context) (string, error) {
		s, err := set(ctx)
		return s.Model, err
	}
}

// View is what the admin's settings page shows. It never holds the key.
func (l *Live) View(ctx context.Context) (View, error) {
	st, err := l.load(ctx)
	if err != nil {
		return View{}, err
	}
	v := View{
		Identity:   IdentityShared,
		Overridden: st.row != nil, Provider: st.cfg.Provider, BaseURL: st.cfg.BaseURL, Model: st.cfg.Model, KeyFrom: st.keyFrom,
		ConfigProvider: l.Config.Provider, ConfigBaseURL: l.Config.BaseURL, ConfigModel: l.Config.Model, ConfigKey: l.ConfigKey != "",
	}
	if l.Config.PersonMode() {
		v.Identity = IdentityPerson
	}
	set, conf := agentSet(st.cfg), agentSet(effective(l.Config, st.row, nil))
	v.AgentModels, v.ImageModels = set.All(), set.Images
	v.ConfigAgentModels, v.ConfigImageModels = conf.All(), conf.Images
	if st.models != nil {
		v.ModelsOverridden, v.ModelsUpdatedAt = true, st.models.UpdatedAt
	}
	if st.row != nil {
		v.KeyStored, v.KeyLast4, v.UpdatedAt = st.row.KeySealed != nil, st.row.KeyLast4, st.row.UpdatedAt
	}
	return v, nil
}

// Save validates in and stores it as the settings in force, recording actor
// and the names of the fields that changed on the audit log. A refused
// field is a *FieldError. In person mode only the model may change
// (saveModel).
func (l *Live) Save(ctx context.Context, actor model.Actor, in Input) error {
	if l.Config.PersonMode() {
		return l.saveModel(ctx, actor, in)
	}
	if err := check(in); err != nil {
		return err
	}
	var prev *store.AISetting
	r, err := l.DB.AISettings().Get(ctx)
	switch {
	case errors.Is(err, store.ErrNotFound):
	case err != nil:
		return fmt.Errorf("read the AI settings: %w", err)
	default:
		prev = &r
	}
	next := store.AISetting{Provider: provider.OpenAI, BaseURL: in.BaseURL, Model: in.Model}
	keyChanged := false
	switch {
	case in.APIKey != "":
		sealed, err := l.Seal.Encrypt([]byte(in.APIKey), keyAD)
		if err != nil {
			return fmt.Errorf("seal the AI key: %w", err)
		}
		next.KeySealed, next.KeyLast4, keyChanged = sealed, lastRunes(in.APIKey, 4), true
	case in.RemoveKey:
		keyChanged = prev != nil && prev.KeySealed != nil
	case prev != nil && prev.KeySealed != nil:
		// The stored key would be sent to the new address, where whoever
		// set it could read it.
		if !provider.SameServer(provider.Config{Provider: prev.Provider, BaseURL: prev.BaseURL}, provider.Config{Provider: next.Provider, BaseURL: next.BaseURL}) {
			return &FieldError{"apiKey", reasons.MsgKeyForNewAddress}
		}
		next.KeySealed, next.KeyLast4 = prev.KeySealed, prev.KeyLast4
	}
	was := effective(l.Config, prev, nil)
	var changed []string
	for _, f := range []struct {
		name     string
		old, new string
	}{{"provider", was.Provider, next.Provider}, {"baseURL", was.BaseURL, next.BaseURL}, {"model", was.Model, next.Model}} {
		if f.old != f.new {
			changed = append(changed, f.name)
		}
	}
	if keyChanged {
		changed = append(changed, "apiKey")
	}
	if err := l.DB.AISettings().Put(ctx, actor, next, changed); err != nil {
		return fmt.Errorf("save the AI settings: %w", err)
	}
	l.changed()
	return nil
}

// saveModel is Save in person mode: an address, when one is given, must be
// the config's (left out, it is the config's), and no key may be pasted or
// removed, each refused as a *FieldError; the model is saved. The rest of a
// row saved in shared mode is kept untouched (and unused here), so going back
// to shared mode loses nothing.
func (l *Live) saveModel(ctx context.Context, actor model.Actor, in Input) error {
	if in.BaseURL != "" && in.BaseURL != l.Config.BaseURL {
		return &FieldError{"baseURL", reasons.MsgAISettingsModelOnly}
	}
	if in.APIKey != "" || in.RemoveKey {
		return &FieldError{"apiKey", reasons.MsgAISettingsModelOnly}
	}
	if err := check(Input{Model: in.Model}); err != nil {
		return err
	}
	var prev *store.AISetting
	next := store.AISetting{Provider: provider.OpenAI, BaseURL: l.Config.BaseURL}
	r, err := l.DB.AISettings().Get(ctx)
	switch {
	case errors.Is(err, store.ErrNotFound):
	case err != nil:
		return fmt.Errorf("read the AI settings: %w", err)
	default:
		prev, next = &r, r
	}
	var changed []string
	if effective(l.Config, prev, nil).Model != in.Model {
		changed = []string{"model"}
	}
	next.Model = in.Model
	if err := l.DB.AISettings().Put(ctx, actor, next, changed); err != nil {
		return fmt.Errorf("save the AI settings: %w", err)
	}
	l.changed()
	return nil
}

// Reset removes the saved settings: the platform config applies again.
func (l *Live) Reset(ctx context.Context, actor model.Actor) error {
	if err := l.DB.AISettings().Reset(ctx, actor); err != nil {
		return fmt.Errorf("reset the AI settings: %w", err)
	}
	l.changed()
	return nil
}

func (l *Live) changed() {
	if l.Changed != nil {
		l.Changed()
	}
}

func check(in Input) error {
	if code := checkBaseURL(in.BaseURL); code != "" {
		return &FieldError{"baseURL", code}
	}
	m := in.Model
	if m == "" || strings.TrimSpace(m) != m || utf8.RuneCountInString(m) > MaxModelRunes || strings.ContainsFunc(m, unicode.IsControl) {
		return &FieldError{"model", reasons.MsgAISettingsModel}
	}
	if in.APIKey != "" && in.RemoveKey {
		return &FieldError{"apiKey", reasons.MsgAISettingsKeyOrRemove}
	}
	if len(in.APIKey) > MaxKeyBytes || strings.ContainsFunc(in.APIKey, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }) {
		return &FieldError{"apiKey", reasons.MsgAISettingsKey}
	}
	return nil
}

// checkBaseURL refuses an address that is not https, carries credentials,
// a query or a fragment, or names a link-local or cloud metadata host;
// empty is the provider's own address.
func checkBaseURL(s string) reasons.MessageCode {
	if s == "" {
		return ""
	}
	u, err := url.Parse(s)
	if err != nil || len(s) > MaxBaseURLBytes || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || u.Opaque != "" {
		return reasons.MsgAISettingsBaseURL
	}
	host := u.Hostname()
	if httpx.MetadataHost(host) {
		return reasons.MsgAISettingsBaseURLHost
	}
	if ip, err := netip.ParseAddr(host); err == nil && httpx.Blocked(ip) {
		return reasons.MsgAISettingsBaseURLHost
	}
	return ""
}

// guardedTransport is the default transport whose connections never reach a
// link-local, unspecified or metadata address (httpx.Guard).
func guardedTransport() *http.Transport { return httpx.Guard{}.Transport() }

// agentClient waits at most the longer of timeout and five minutes for a
// provider's first answer byte; a streamed answer then takes as long as it
// takes, until the agent hangs up. guard keeps it off blocked addresses.
// Each call is a client span that sends the provider the W3C trace context
// (traceparent, tracestate) and nothing else of the trace: never baggage,
// which may name the caller.
func agentClient(timeout time.Duration, guard bool) *http.Client {
	t := http.DefaultTransport.(*http.Transport).Clone()
	if guard {
		t = guardedTransport()
	}
	t.ResponseHeaderTimeout = max(timeout, 5*time.Minute)
	return &http.Client{Transport: otelhttp.NewTransport(t, otelhttp.WithPropagators(propagation.TraceContext{}))}
}

func lastRunes(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return ""
	}
	return string(r[len(r)-n:])
}
