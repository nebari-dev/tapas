package admin

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/nebari-dev/javo/internal/ai/aisettings"
	"github.com/nebari-dev/javo/internal/gateway/authn"
	"github.com/nebari-dev/javo/internal/gateway/problem"
	"github.com/nebari-dev/javo/internal/reasons"
)

// AISettings is the AI settings page: the settings in force and the
// platform config's. It never holds a key, only the stored one's end.
type AISettings struct {
	Enabled    bool   `json:"enabled" doc:"ai.enabled in the platform config; false: AI is off and nothing here applies"`
	Identity   string `json:"identity,omitempty" enum:"shared,person" doc:"ai.identity in the platform config, absent while AI is off. shared: model calls use the key in force. person: each person calls the model with their own access, no key is used, and only the model may be changed here"`
	Overridden bool   `json:"overridden" doc:"Settings saved here are in force; false: the platform config's"`
	Provider   string `json:"provider,omitempty" doc:"The provider in force"`
	BaseURL    string `json:"baseURL,omitempty" doc:"The provider's address in force; empty is the provider's own"`
	Model      string `json:"model,omitempty" doc:"The model in force"`
	KeyStored  bool   `json:"keyStored" doc:"A key is stored here"`
	KeyLast4   string `json:"keyLast4,omitempty" doc:"The last four characters of the stored key"`
	KeyFrom    string `json:"keyFrom,omitempty" enum:"settings,config,none" doc:"Where the key in force comes from: stored here, the platform config's (sent only to its provider and address), or none"`
	Config     struct {
		Provider string `json:"provider"`
		BaseURL  string `json:"baseURL"`
		Model    string `json:"model"`
		Key      bool   `json:"key" doc:"The platform config has a key"`
	} `json:"config" doc:"The platform config's values, which apply when nothing is saved here"`
	Agent struct {
		Models      []string `json:"models" doc:"The coding agents' and the chat's models in force, the default first; empty while agents have no model here"`
		ImageModels []string `json:"imageModels" doc:"Those of models that take images"`
		Overridden  bool     `json:"overridden" doc:"The models were saved here (PUT /api/admin/ai/agent); false: the platform config's"`
		Config      struct {
			Models      []string `json:"models" doc:"ai.agent.model (or the model in force) then ai.agent.models"`
			ImageModels []string `json:"imageModels" doc:"ai.agent.imageModels among them"`
		} `json:"config" doc:"The platform config's models, which apply when none are saved here"`
		UpdatedAt *time.Time `json:"updatedAt,omitempty"`
	} `json:"agent" doc:"The models the coding agents and the chat use"`
	UpdatedAt *time.Time `json:"updatedAt,omitempty"`
}

type aiSettingsOutput struct{ Body AISettings }

type aiModelsInput struct {
	Body struct {
		Model       string   `json:"model" maxLength:"200" doc:"The default model: new conversations and coding agents start on it"`
		Models      []string `json:"models,omitempty" maxItems:"49" doc:"The other models people may pick in the chat, and agents may ask for"`
		ImageModels []string `json:"imageModels,omitempty" maxItems:"50" doc:"Those of model and models that take images: the chat sends them a message's images"`
	}
}

// ProviderModel is a model the provider lists.
type ProviderModel struct {
	ID     string `json:"id"`
	Images *bool  `json:"images,omitempty" doc:"Whether it takes images, as the provider says; absent when the provider does not say"`
}

type providerModelsOutput struct {
	CacheControl string `header:"Cache-Control"`
	Body         struct {
		Models []ProviderModel `json:"models" doc:"The provider's models, by id"`
		Error  string          `json:"error,omitempty" doc:"Why the provider's models could not be listed; models is empty then"`
	}
}

type aiSettingsInput struct {
	Body struct {
		BaseURL   string `json:"baseURL,omitempty" maxLength:"512" doc:"https address of an OpenAI-compatible API; empty is OpenAI's own"`
		Model     string `json:"model" maxLength:"200"`
		APIKey    string `json:"apiKey,omitempty" maxLength:"4096" doc:"Write-only: replaces the stored key; leave out to keep it, which only works while baseURL stays on the same server (scheme, host and port)"`
		RemoveKey bool   `json:"removeKey,omitempty" doc:"Remove the stored key"`
	}
}

func (a *API) registerAI(api huma.API) {
	authn.RegisterAdmin(api, a.Roles, huma.Operation{
		OperationID: "adminGetAISettings", Method: http.MethodGet, Path: "/api/admin/ai",
		Summary: "The AI settings in force (platform admins)",
	}, func(ctx context.Context, _ *struct{}) (*aiSettingsOutput, error) {
		return a.aiView(ctx)
	})

	authn.RegisterAdmin(api, a.Roles, huma.Operation{
		OperationID: "adminSetAISettings", Method: http.MethodPut, Path: "/api/admin/ai",
		Summary:     "Set the AI address, model and key (platform admins)",
		Description: "The address is spoken to as an OpenAI-compatible server. Used in place of the platform config's at once, by every AI feature and the coding agents' endpoint. The key is stored encrypted and shown again only as its last four characters. Each change is on the audit log, without the key.",
		Errors:      []int{http.StatusConflict, http.StatusUnprocessableEntity},
	}, func(ctx context.Context, in *aiSettingsInput) (*aiSettingsOutput, error) {
		if a.AI == nil {
			return nil, problem.New(http.StatusConflict, reasons.Msg(reasons.MsgAISettingsOff))
		}
		b := in.Body
		err := a.AI.Save(ctx, authn.Actor(ctx), aisettings.Input{
			BaseURL: b.BaseURL, Model: b.Model, APIKey: b.APIKey, RemoveKey: b.RemoveKey,
		})
		var fe *aisettings.FieldError
		switch {
		case errors.As(err, &fe):
			return nil, problem.FieldError(fe.Field, fe.Code)
		case err != nil:
			return nil, problem.Internal("save the AI settings", err)
		}
		return a.aiView(ctx)
	})

	authn.RegisterAdmin(api, a.Roles, huma.Operation{
		OperationID: "adminSetAIModels", Method: http.MethodPut, Path: "/api/admin/ai/agent",
		Summary:     "Set the chat's and the coding agents' models (platform admins)",
		Description: "Used in place of the platform config's ai.agent.model, ai.agent.models and ai.agent.imageModels, while the provider and key stay as they are. The chat and the gateway use a change at once; an agent app gets it when it restarts. Each change is on the audit log.",
		Errors:      []int{http.StatusConflict, http.StatusUnprocessableEntity},
	}, func(ctx context.Context, in *aiModelsInput) (*aiSettingsOutput, error) {
		if a.AI == nil {
			return nil, problem.New(http.StatusConflict, reasons.Msg(reasons.MsgAISettingsOff))
		}
		b := in.Body
		err := a.AI.SaveModels(ctx, authn.Actor(ctx), aisettings.ModelsInput{Model: b.Model, Models: b.Models, ImageModels: b.ImageModels})
		var fe *aisettings.FieldError
		switch {
		case errors.As(err, &fe):
			return nil, problem.FieldError(fe.Field, fe.Code)
		case err != nil:
			return nil, problem.Internal("save the AI models", err)
		}
		return a.aiView(ctx)
	})

	authn.RegisterAdmin(api, a.Roles, huma.Operation{
		OperationID: "adminResetAIModels", Method: http.MethodDelete, Path: "/api/admin/ai/agent",
		Summary:       "Go back to the platform config's chat models (platform admins)",
		DefaultStatus: http.StatusNoContent, Errors: []int{http.StatusConflict},
	}, func(ctx context.Context, _ *struct{}) (*struct{}, error) {
		if a.AI == nil {
			return nil, problem.New(http.StatusConflict, reasons.Msg(reasons.MsgAISettingsOff))
		}
		if err := a.AI.ResetModels(ctx, authn.Actor(ctx)); err != nil {
			return nil, problem.Internal("reset the AI models", err)
		}
		return nil, nil
	})

	authn.RegisterAdmin(api, a.Roles, huma.Operation{
		OperationID: "adminListProviderModels", Method: http.MethodGet, Path: "/api/admin/ai/models",
		Summary:     "The models the provider in force lists (platform admins)",
		Description: "Read from the provider's /models with the key in force, and kept for five minutes. A provider that does not answer is said in error, with no models.",
		Errors:      []int{http.StatusConflict},
	}, func(ctx context.Context, _ *struct{}) (*providerModelsOutput, error) {
		if a.AI == nil {
			return nil, problem.New(http.StatusConflict, reasons.Msg(reasons.MsgAISettingsOff))
		}
		out := &providerModelsOutput{CacheControl: "no-store"}
		out.Body.Models = []ProviderModel{}
		list, err := a.AI.ProviderModels(ctx)
		switch {
		case errors.Is(err, aisettings.ErrNoAgents):
			out.Body.Error = reasons.Msg(reasons.MsgAIModelsNoAgents)
		case err != nil:
			slog.Warn("list the provider's models", "err", err)
			out.Body.Error = reasons.Msg(reasons.MsgAIModelsNoList)
		}
		for _, m := range list {
			out.Body.Models = append(out.Body.Models, ProviderModel{ID: m.ID, Images: m.Images})
		}
		return out, nil
	})

	authn.RegisterAdmin(api, a.Roles, huma.Operation{
		OperationID: "adminResetAISettings", Method: http.MethodDelete, Path: "/api/admin/ai",
		Summary:       "Go back to the platform config's AI settings (platform admins)",
		DefaultStatus: http.StatusNoContent, Errors: []int{http.StatusConflict},
	}, func(ctx context.Context, _ *struct{}) (*struct{}, error) {
		if a.AI == nil {
			return nil, problem.New(http.StatusConflict, reasons.Msg(reasons.MsgAISettingsOff))
		}
		if err := a.AI.Reset(ctx, authn.Actor(ctx)); err != nil {
			return nil, problem.Internal("reset the AI settings", err)
		}
		return nil, nil
	})
}

func (a *API) aiView(ctx context.Context) (*aiSettingsOutput, error) {
	out := &aiSettingsOutput{}
	if a.AI == nil {
		return out, nil
	}
	v, err := a.AI.View(ctx)
	if err != nil {
		return nil, problem.Internal("read the AI settings", err)
	}
	b := &out.Body
	b.Identity = v.Identity
	b.Enabled, b.Overridden, b.Provider, b.BaseURL, b.Model = true, v.Overridden, v.Provider, v.BaseURL, v.Model
	b.KeyStored, b.KeyLast4, b.KeyFrom = v.KeyStored, v.KeyLast4, v.KeyFrom
	b.Config.Provider, b.Config.BaseURL, b.Config.Model, b.Config.Key = v.ConfigProvider, v.ConfigBaseURL, v.ConfigModel, v.ConfigKey
	b.Agent.Models, b.Agent.ImageModels = nonNil(v.AgentModels), nonNil(v.ImageModels)
	b.Agent.Overridden = v.ModelsOverridden
	b.Agent.Config.Models, b.Agent.Config.ImageModels = nonNil(v.ConfigAgentModels), nonNil(v.ConfigImageModels)
	if !v.ModelsUpdatedAt.IsZero() {
		b.Agent.UpdatedAt = &v.ModelsUpdatedAt
	}
	if !v.UpdatedAt.IsZero() {
		b.UpdatedAt = &v.UpdatedAt
	}
	return out, nil
}

// nonNil is list, or an empty list for none, so the field is always an array.
func nonNil(list []string) []string {
	if list == nil {
		return []string{}
	}
	return list
}
