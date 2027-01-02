package apps

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"path"
	"regexp"
	"strings"
	"unicode"

	"github.com/danielgtaylor/huma/v2"

	"github.com/nebari-dev/javo/internal/ai/provider"
	"github.com/nebari-dev/javo/internal/gateway/authn"
	"github.com/nebari-dev/javo/internal/gateway/problem"
	"github.com/nebari-dev/javo/internal/gateway/secrets"
	"github.com/nebari-dev/javo/internal/gateway/templates"
	"github.com/nebari-dev/javo/internal/model"
	"github.com/nebari-dev/javo/internal/naming"
	"github.com/nebari-dev/javo/internal/reasons"
	"github.com/nebari-dev/javo/internal/store"
)

// AgentConfig is what the coding-agent routes need of config.ai.agent.
type AgentConfig struct {
	// Model is the admin's agent model in force (config.AICfg.AgentModel
	// of the AI settings in force), read per request; it returns "" while
	// that is off, and nil is always off.
	Model func(ctx context.Context) string
	// More is the other models the admin allows (ai.agent.models).
	More []string
	// Images is the agent models that take images (ai.agent.imageModels);
	// in person mode, those of a person's models on it take images.
	Images []string
	// Set, when set, is the agent models in force read per request (the
	// AI settings, with the models saved on Admin > Models): it takes
	// the place of More and Images.
	Set func(ctx context.Context) model.AgentSet
	// Template is the template "Build with pi" starts.
	Template string
	// Person, set in person mode only, is the caller's own model list and
	// default model (the stored list without hidden ids, the default
	// first); it replaces Model and More for the status route and chat's
	// model check, and a stored own key is never used. Models is empty and
	// model "" for a person with no allowed model, and while the coding
	// agent switch is off. A broker refusal is provider.ErrAccessOff,
	// ErrAccessBlocked or ErrUnavailable. Nil is shared mode.
	Person func(ctx context.Context) (models []string, model string, err error)
}

func (c AgentConfig) model(ctx context.Context) string {
	if c.Model == nil {
		return ""
	}
	return c.Model(ctx)
}

// Models is the models a person on the admin's model may choose from: the
// agent model in force first, then More. Nil while that is off. In person
// mode it is the caller's own list (Person), nil when it cannot be read.
func (c AgentConfig) Models(ctx context.Context) []string {
	if c.Person != nil {
		models, _, err := c.Person(ctx)
		if err != nil {
			return nil
		}
		return models
	}
	return c.set(ctx).All()
}

// set is the agent models in force: Set's, or Model's with More and Images.
func (c AgentConfig) set(ctx context.Context) model.AgentSet {
	if c.Set != nil {
		return c.Set(ctx)
	}
	return model.NewAgentSet(c.model(ctx), c.More, c.Images)
}

// AgentStatus says where the caller's agents get their model.
type AgentStatus struct {
	Mode string `json:"mode" enum:"platform,own,login" doc:"platform: the admin's model, through the gateway; own: your key from Settings; login: neither, the agent asks you to sign in"`
	// Model and BaseURL are the model in effect; BaseURL only for own.
	Model   string `json:"model,omitempty"`
	BaseURL string `json:"baseURL,omitempty"`
	// Models is every model the admin allows, Model first; only for platform.
	Models []string `json:"models,omitempty" doc:"With mode platform: every model the admin allows, the default (model) first. Chat takes any of them with a message."`
	// ImageModels is those of Models that take images.
	ImageModels []string `json:"imageModels,omitempty" doc:"With mode platform: those of models that take images. Chat shows a message's images to them. A chat app started before the admin allowed images for a model treats it as text only until it restarts."`
	// KeyLast4 is the end of your stored key, when you stored one.
	KeyLast4 string `json:"keyLast4,omitempty"`
	// Template is the coding agent template, and Available whether you may use it.
	Template     string `json:"template"`
	TemplateName string `json:"templateName"`
	Available    bool   `json:"available"`
}

type agentStatusOutput struct{ Body AgentStatus }

type agentSettingsInput struct {
	Body struct {
		BaseURL string `json:"baseURL" maxLength:"512" doc:"https address of an OpenAI-compatible API, such as https://openrouter.ai/api/v1"`
		Model   string `json:"model" maxLength:"200" doc:"The model, such as anthropic/claude-sonnet-5.5"`
		APIKey  string `json:"apiKey,omitempty" maxLength:"4096" doc:"Write-only; leave out to keep the stored key, which only works while baseURL stays on the same server"`
	}
}

type agentBuildInput struct {
	Body struct {
		Request string `json:"request" maxLength:"16000" doc:"What to build or do, in your words; the agent gets it as its first prompt"`
	}
}

const agentKeyNote = "Your own AI agent key, set in Settings > Model. Only your coding-agent apps get it."

func (s *Workspaces) registerAgent(api huma.API) {
	tag := []string{"ai"}
	huma.Register(api, huma.Operation{
		OperationID: "getAgentStatus", Method: http.MethodGet, Path: "/api/ai/agent",
		Summary: "Where your coding agents get their model", Tags: tag, Errors: []int{http.StatusUnauthorized, http.StatusForbidden, http.StatusServiceUnavailable},
	}, func(ctx context.Context, _ *struct{}) (*agentStatusOutput, error) {
		st, err := s.agentStatus(ctx)
		return &agentStatusOutput{Body: st}, err
	})

	huma.Register(api, huma.Operation{
		OperationID: "setAgentSettings", Method: http.MethodPut, Path: "/api/ai/agent/settings",
		Summary:     "Use your own model and key for your coding agents",
		Description: "Used while the admin gives no agent model. The key is stored encrypted, shown again only as its last four characters, and given only to your coding-agent apps. A change of the address to another server (scheme, host or port) needs the key again.",
		Tags:        tag, Errors: []int{http.StatusUnauthorized, http.StatusForbidden, http.StatusUnprocessableEntity, http.StatusServiceUnavailable},
	}, func(ctx context.Context, in *agentSettingsInput) (*agentStatusOutput, error) {
		if err := personOnly(ctx); err != nil {
			return nil, err
		}
		b := in.Body
		u := authn.User(ctx)
		if pu, err := url.Parse(b.BaseURL); err != nil || pu.Scheme != "https" || pu.Host == "" || pu.User != nil {
			return nil, problem.FieldError("baseURL", reasons.MsgAgentBaseURLInvalid)
		}
		if m := strings.TrimSpace(b.Model); m == "" || m != b.Model || strings.ContainsFunc(m, unicode.IsControl) {
			return nil, problem.FieldError("model", reasons.MsgAgentModelInvalid)
		}
		prev, err := s.db.AgentSettings().Get(ctx, u.ID)
		if err != nil && !errors.Is(err, store.ErrNotFound) {
			return nil, problem.Internal("read agent settings", err)
		}
		last4 := prev.KeyLast4
		if b.APIKey == "" {
			if _, err := s.db.Secrets().Get(ctx, u.ID, model.AgentKeySecret); err != nil {
				return nil, problem.FieldError("apiKey", reasons.MsgAgentKeyRequired)
			}
			// Or whoever holds the session could have the key sent to a
			// server of theirs.
			if !provider.SameServer(provider.Config{BaseURL: prev.BaseURL}, provider.Config{BaseURL: b.BaseURL}) {
				return nil, problem.FieldError("apiKey", reasons.MsgKeyForNewAddress)
			}
		} else {
			if err := secrets.Put(ctx, s.db, authn.Actor(ctx), u.ID, model.AgentKeySecret, agentKeyNote, b.APIKey); err != nil {
				return nil, err
			}
			last4 = lastRunes(b.APIKey, 4)
		}
		if err := s.db.AgentSettings().Put(ctx, store.AgentSetting{Owner: u.ID, BaseURL: b.BaseURL, Model: b.Model, KeyLast4: last4}); err != nil {
			return nil, problem.Internal("save agent settings", err)
		}
		st, err := s.agentStatus(ctx)
		return &agentStatusOutput{Body: st}, err
	})

	huma.Register(api, huma.Operation{
		OperationID: "deleteAgentSettings", Method: http.MethodDelete, Path: "/api/ai/agent/settings",
		Summary: "Stop using your own model and key for your coding agents", Tags: tag, DefaultStatus: http.StatusNoContent,
		Errors: []int{http.StatusUnauthorized, http.StatusForbidden},
	}, func(ctx context.Context, _ *struct{}) (*struct{}, error) {
		if err := personOnly(ctx); err != nil {
			return nil, err
		}
		u := authn.User(ctx)
		if err := s.db.AgentSettings().Delete(ctx, u.ID); err != nil {
			return nil, problem.Internal("delete agent settings", err)
		}
		if err := s.db.Secrets().Delete(ctx, authn.Actor(ctx), u.ID, model.AgentKeySecret); err != nil && !errors.Is(err, store.ErrNotFound) {
			return nil, problem.Internal("delete the agent key", err)
		}
		return nil, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "buildWithAgent", Method: http.MethodPost, Path: "/api/ai/agent/build",
		Summary:     "Start a coding-agent app on a request",
		Description: "Makes a new app of the coding agent template, named after the request, that starts with the request as its first prompt, in the home folder or in the folder the request names when it exists.",
		Tags:        tag, DefaultStatus: http.StatusCreated,
		Errors: []int{http.StatusUnauthorized, http.StatusForbidden, http.StatusConflict, http.StatusUnprocessableEntity, http.StatusServiceUnavailable},
	}, s.buildWithAgent)
}

// personOnly refuses an app's or a job's own token (the middleware already
// does): a person, in the browser or with a personal token, makes these
// choices, never a workload.
func personOnly(ctx context.Context) error {
	if authn.NoAppTokens(ctx) != nil {
		return problem.New(http.StatusForbidden, reasons.Msg(reasons.MsgAgentBrowserOnly))
	}
	return nil
}

func lastRunes(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return ""
	}
	return string(r[len(r)-n:])
}

// OwnSignInOnly reports whether the caller's agents have no model but one they
// signed in to themselves in the agent: none of the platform's, and no key of
// theirs. Where each person has a list of models of their own (Agent.Person),
// that list cannot be read for them here, and it is false.
func (s *Workspaces) OwnSignInOnly(ctx context.Context) (bool, error) {
	if s.cfg.Agent.Person != nil {
		return false, nil
	}
	st, err := s.agentStatus(ctx)
	return err == nil && st.Mode == model.AgentModeLogin, err
}

func (s *Workspaces) agentStatus(ctx context.Context) (AgentStatus, error) {
	u := authn.User(ctx)
	c := s.cfg.Agent
	st := AgentStatus{Template: c.Template}
	if t, err := templates.Usable(ctx, s.db.Templates(), s.Roles, u, c.Template); err == nil && t.Spec.AgentModel {
		st.Available, st.TemplateName = true, t.Spec.DisplayName
	}
	if c.Person != nil {
		// Person mode: the person's own list; their stored key is never used.
		models, def, err := c.Person(ctx)
		switch {
		case errors.Is(err, authn.ErrNoModelCaller):
			// An app's token without the model capability has no person's
			// list to ask for: refused as the other personal choices are.
			return st, problem.New(http.StatusForbidden, reasons.Msg(reasons.MsgAgentBrowserOnly))
		case errors.Is(err, provider.ErrAccessBlocked):
			// The model proxy's refusals, in its words; never "sign in
			// again" for a person an admin blocked.
			return st, problem.New(http.StatusForbidden, reasons.Msg(reasons.MsgAIAccessBlocked))
		case errors.Is(err, provider.ErrAccessOff):
			// They must sign in again: that is mode login, not a 401, which
			// would read as their Tapas session ending.
			models, def, err = nil, "", nil
		case errors.Is(err, provider.ErrUnavailable):
			return st, problem.New(http.StatusServiceUnavailable, reasons.Msg(reasons.MsgAIAccessUnavailable))
		case err != nil:
			return st, problem.Internal("read the person's models", err)
		}
		st.Mode = model.AgentModeLogin
		if def != "" {
			st.Mode, st.Model, st.Models = model.AgentModePlatform, def, models
			// The key manager does not say which models take images:
			// ai.agent.imageModels does.
			st.ImageModels = model.AgentImageModels(models, c.Images)
		}
		if own, err := s.db.AgentSettings().Get(ctx, u.ID); err == nil {
			st.KeyLast4 = own.KeyLast4
		} else if !errors.Is(err, store.ErrNotFound) {
			return st, problem.Internal("read agent settings", err)
		}
		return st, nil
	}
	own, err := s.db.AgentSettings().Get(ctx, u.ID)
	switch {
	case errors.Is(err, store.ErrNotFound):
	case err != nil:
		return st, problem.Internal("read agent settings", err)
	default:
		if _, kerr := s.db.Secrets().Get(ctx, u.ID, model.AgentKeySecret); kerr != nil {
			own = store.AgentSetting{}
		}
	}
	platform := c.set(ctx)
	st.Mode = model.AgentMode(platform.Model, own.Owner != "")
	switch st.Mode {
	case model.AgentModePlatform:
		st.Model, st.Models, st.ImageModels = platform.Model, platform.All(), platform.Images
	case model.AgentModeOwn:
		st.Model, st.BaseURL = own.Model, own.BaseURL
	}
	st.KeyLast4 = own.KeyLast4
	return st, nil
}

// homePath finds a home folder path in a request: ~/a/b or /home/user/a/b.
var homePath = regexp.MustCompile(`(?:^|[\s"'(])(?:~|/home/user)/([^\s"'()]+)`)

// agentFolder is the first folder of the home that request names and that
// exists, relative to the home; "" for none.
func (s *Workspaces) agentFolder(ctx context.Context, owner, request string) string {
	if s.homes == nil {
		return ""
	}
	for _, m := range homePath.FindAllStringSubmatch(request, 3) {
		p, ok := templates.CleanFile(strings.TrimRight(m[1], ".,;:!?/"))
		if !ok || p == "" {
			continue
		}
		parent, name := path.Split(p)
		l, err := s.homes.List(ctx, owner, strings.TrimSuffix(parent, "/"))
		if err != nil {
			continue
		}
		for _, e := range l.Entries {
			if e.Name == name && e.IsDir {
				return p
			}
		}
	}
	return ""
}

// agentTitle is the name of an app built on request: the title the
// admin's agent model gives, when AI is on and it answers in time, else
// naming.PromptTitle.
func (s *Workspaces) agentTitle(ctx context.Context, person, request string) string {
	if s.cfg.AI != nil {
		if t := s.cfg.AI.Title(ctx, person, s.cfg.Agent.model(ctx), request); t != "" {
			if _, err := naming.WorkspaceName(t); err == nil {
				return t
			}
		}
	}
	return naming.PromptTitle(request)
}

func (s *Workspaces) buildWithAgent(ctx context.Context, in *agentBuildInput) (*workspaceOutput, error) {
	if err := personOnly(ctx); err != nil {
		return nil, err
	}
	u := authn.User(ctx)
	// Control characters are refused; characters nobody sees are dropped.
	req := strings.TrimSpace(in.Body.Request)
	if (&model.App{AgentPrompt: req}).ValidateAgentPrompt() != nil {
		return nil, problem.FieldError("request", reasons.MsgAgentRequestInvalid)
	}
	if req = strings.TrimSpace(model.PrintableText(req)); req == "" {
		return nil, problem.FieldError("request", reasons.MsgAgentRequestInvalid)
	}
	t, err := templates.Usable(ctx, s.db.Templates(), s.Roles, u, s.cfg.Agent.Template)
	if err != nil || !t.Spec.AgentModel {
		return nil, problem.New(http.StatusForbidden, reasons.Msg(reasons.MsgAgentUnavailable))
	}
	base := s.agentTitle(ctx, u.ID, req)
	folder := s.agentFolder(ctx, u.ID, req)
	for n := 1; n <= templates.MaxSampleNames; n++ {
		out, err := s.createFor(ctx, u, appRequest{displayName: templates.SampleName(base, n), template: t.Name, file: folder, agentPrompt: req})
		var taken nameTaken
		if errors.As(err, &taken) {
			continue
		}
		return out, err
	}
	return nil, problem.New(http.StatusConflict, reasons.Msg(reasons.MsgSampleNameTaken))
}
