package model

import "slices"

// Where a coding-agent app's model comes from (TemplateSpec.AgentModel), in
// order of precedence: the admin's model through the gateway, the owner's own
// key, or none, and the agent asks its owner to sign in (pi's /login).
const (
	AgentModePlatform = "platform"
	AgentModeOwn      = "own"
	AgentModeLogin    = "login"
)

// AgentModels is the models an agent on the admin's model may use: first,
// the agent model, then the others the admin allows (ai.agent.models), each
// once. Nil while there is no agent model.
func AgentModels(first string, more []string) []string {
	if first == "" {
		return nil
	}
	out := []string{first}
	for _, m := range more {
		if m != "" && !slices.Contains(out, m) {
			out = append(out, m)
		}
	}
	return out
}

// AgentImageModels is those of models (AgentModels) that take images, as the
// admin marked them (ai.agent.imageModels), in the order of models. A name
// the agent may not use is left out. Nil when there are none.
func AgentImageModels(models, image []string) []string {
	var out []string
	for _, m := range models {
		if slices.Contains(image, m) {
			out = append(out, m)
		}
	}
	return out
}

// AgentKeySecret is the name of the secret that holds a person's own agent
// key. JAVO_ names are the platform's, so a person cannot make or bind one
// by hand; only Settings > AI agent writes it and only their agent apps get it.
const AgentKeySecret = ProductEnvPrefix + "AGENT_KEY"

// AgentMode is where the agents of a person get their model: platform while
// the admin's agent model is on (platformModel not empty), own while the
// person stored a key, login otherwise.
func AgentMode(platformModel string, ownKey bool) string {
	switch {
	case platformModel != "":
		return AgentModePlatform
	case ownKey:
		return AgentModeOwn
	}
	return AgentModeLogin
}
