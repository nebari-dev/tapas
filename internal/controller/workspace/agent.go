package workspace

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"strings"

	"github.com/nebari-dev/javo/internal/ai/agentproxy"
	"github.com/nebari-dev/javo/internal/controller/secretenv"
	"github.com/nebari-dev/javo/internal/model"
	"github.com/nebari-dev/javo/internal/store"
	"github.com/nebari-dev/javo/internal/workload"
)

// The variables a coding-agent app (a template with agentModel) gets, for
// its start script to set the agent up (pod/files/agents/pi-setup.mjs).
const (
	envAgentMode  = "JAVO_AGENT_MODE"
	envAgentModel = "JAVO_AGENT_MODEL"
	// envAgentModels is the other models the admin allows, a JSON array of
	// names; set only on the admin's model, and only when there are any.
	envAgentModels = "JAVO_AGENT_MODELS"
	// envAgentImageModels is the models the agent may use that take images,
	// a JSON array of names; set only on the admin's model, and only when
	// there are any.
	envAgentImageModels = "JAVO_AGENT_IMAGE_MODELS"
	envAgentBaseURL     = "JAVO_AGENT_BASE_URL"
	envAgentKey         = secretenv.AgentKeyEnv
	envAgentPrompt      = "JAVO_AGENT_PROMPT"
)

// agentModel is where a coding-agent app of owner gets its model
// (model.AgentMode): the admin's through the gateway, else the owner's own
// setting and key, which is returned sealed for the app's Secret.
type agentModel struct {
	mode, model, baseURL string
	// more is the other models the admin allows (mode platform).
	more []string
	// images is the models it may use that take images (mode platform;
	// in person mode, those of the owner's on ai.agent.imageModels).
	images []string
	key    *store.SealedBinding
}

func (r *Reconciler) agentModelOf(ctx context.Context, app *model.App, tpl *model.Template) (agentModel, error) {
	if !tpl.Spec.AgentModel {
		return agentModel{}, nil
	}
	if r.PersonModels != nil {
		// Person mode: the owner's own list; no admin model, no own key.
		models, def, err := r.PersonModels(ctx, app.Owner)
		if err != nil {
			return agentModel{}, err
		}
		if def == "" {
			// No allowed model (every id hidden, or none listed): as the
			// gateway's status says, the agent asks its owner to sign in.
			return agentModel{mode: model.AgentModeLogin}, nil
		}
		base := cmp.Or(r.APIInternalURL, r.APIURL)
		m := agentModel{mode: model.AgentModePlatform, model: def, baseURL: strings.TrimRight(base, "/") + agentproxy.Route,
			more:   model.AgentModels(def, models)[1:],
			images: model.AgentImageModels(model.AgentModels(def, models), r.PersonImageModels)}
		return m, nil
	}
	var platform model.AgentSet
	if r.Agent != nil {
		set, err := r.Agent(ctx)
		if err != nil {
			return agentModel{}, err
		}
		platform = set
	}
	if platform.Model != "" {
		base := cmp.Or(r.APIInternalURL, r.APIURL)
		return agentModel{mode: model.AgentModePlatform, model: platform.Model, baseURL: strings.TrimRight(base, "/") + agentproxy.Route,
			more: platform.More, images: platform.Images}, nil
	}
	if app.Channel != "" {
		// The key is a secret of the person's, which a channel's app never has.
		return agentModel{mode: model.AgentModeLogin}, nil
	}
	own, err := r.Store.AgentSettings().Get(ctx, app.Owner)
	switch {
	case errors.Is(err, store.ErrNotFound):
		return agentModel{mode: model.AgentModeLogin}, nil
	case err != nil:
		return agentModel{}, err
	}
	sec, err := r.Store.Secrets().Get(ctx, app.Owner, model.AgentKeySecret)
	switch {
	case errors.Is(err, store.ErrNotFound):
		return agentModel{mode: model.AgentModeLogin}, nil
	case err != nil:
		return agentModel{}, err
	}
	sealed, err := r.Store.Secrets().Sealed(ctx, sec.ID)
	if err != nil {
		return agentModel{}, err
	}
	return agentModel{mode: model.AgentModeOwn, model: own.Model, baseURL: own.BaseURL,
		key: &store.SealedBinding{Env: envAgentKey, Secret: sec, Ciphertext: sealed}}, nil
}

// addAgent gives the main unit of a coding agent (a template with
// agentModel) its model and first prompt. On the platform's model the key
// is the app's own API token; the owner's own key comes with the app's
// other secrets (addAppSecrets).
func addAgent(s *workload.Spec, ws *model.App, t *model.Template, m agentModel, hasToken bool) {
	if !t.Spec.AgentModel {
		return
	}
	c := &s.Main
	c.Env = append(c.Env, workload.Env{Name: envAgentMode, Value: m.mode})
	if m.mode != model.AgentModeLogin {
		c.Env = append(c.Env, workload.Env{Name: envAgentModel, Value: m.model}, workload.Env{Name: envAgentBaseURL, Value: m.baseURL})
	}
	if len(m.more) > 0 {
		if list, err := json.Marshal(m.more); err == nil {
			c.Env = append(c.Env, workload.Env{Name: envAgentModels, Value: string(list)})
		}
	}
	if len(m.images) > 0 {
		if list, err := json.Marshal(m.images); err == nil {
			c.Env = append(c.Env, workload.Env{Name: envAgentImageModels, Value: string(list)})
		}
	}
	if m.mode == model.AgentModePlatform && hasToken {
		c.Env = append(c.Env, workload.Env{Name: envAgentKey, From: &workload.SecretRef{Bundle: APITokenSecretName(s.Ref.Name), Key: APITokenKey}})
	}
	if prompt := model.PrintableText(ws.AgentPrompt); prompt != "" {
		c.Env = append(c.Env, workload.Env{Name: envAgentPrompt, Value: prompt})
	}
}
