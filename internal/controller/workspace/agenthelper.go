package workspace

import (
	"slices"

	"github.com/nebari-dev/javo/internal/agenthelper"
	"github.com/nebari-dev/javo/internal/model"
	"github.com/nebari-dev/javo/internal/podspec"
	"github.com/nebari-dev/javo/internal/workload"
)

const (
	// AgentHelperContainer is the native sidecar of a coding agent's pod
	// that holds its API token and model key (internal/agenthelper).
	AgentHelperContainer = "agent-helper"

	// agentHelperDir holds the helper's socket, in both containers.
	agentHelperDir    = "/run/javo-agent"
	agentHelperSocket = agentHelperDir + "/api.sock"
	agentHelperAddr   = "127.0.0.1:7690"
	// agentHelperModelURL is the model's base URL the agent is given.
	agentHelperModelURL = "http://" + agentHelperAddr + agenthelper.ModelPrefix
	agentHelperVolume   = "agent-helper"

	// envAPISocket tells javo-api to call the API through the helper.
	envAPISocket = "JAVO_API_SOCKET"
	// envMCPURL is the helper's address of Tapas's MCP endpoint, for an
	// agent's MCP config: Claude Code reads the address, and pi-setup takes
	// the variable being set as the helper serving /mcp.
	envMCPURL = "JAVO_MCP_URL"
	// envCodeURL is where the agent's git reaches, through the helper, the
	// code of the apps its person may edit (CodePath on the gateway).
	envCodeURL         = "JAVO_CODE_URL"
	agentHelperCodeURL = "http://" + agentHelperAddr + "/api/code"
	// envAppTools is how the agent reaches Tapas's own app tools on the
	// MCP server (ai.agent.appTools): pi-setup.mjs applies it.
	envAppTools = "JAVO_AGENT_APP_TOOLS"
	// agentHelperMCPURL holds no credential: the helper adds the token.
	agentHelperMCPURL = "http://" + agentHelperAddr + agenthelper.MCPPath
)

// HelperMCPEnv and HelperMCPURL are the variable, and its value, through
// which a main container that has the agent helper finds Tapas's MCP
// endpoint behind it: an agent app's (addAgentHelper) and a job run's.
const (
	HelperMCPEnv = envMCPURL
	HelperMCPURL = agentHelperMCPURL
)

// The model variables an agent app gets (addAgent, addAgentHelper), which
// a job run that uses a model gets the same way: the helper holds the key
// and the real base URL; the main container gets the mode, the model, the
// other models and HelperModelURL.
const (
	AgentModeEnv    = envAgentMode
	AgentModelEnv   = envAgentModel
	AgentModelsEnv  = envAgentModels
	AgentBaseURLEnv = envAgentBaseURL
	AgentKeyEnv     = envAgentKey
	HelperModelURL  = agentHelperModelURL
)

// addAgentHelper keeps a coding agent's credentials (a template of
// model.CategoryAgents) out of its main unit: the API token (JAVO_TOKEN)
// and the model key (JAVO_AGENT_KEY, the app's token on the platform's model
// or the owner's own key) move to a step that stays, running the platform's
// image (runner), which adds them to the calls it forwards. The agent gets
// JAVO_API_SOCKET, the helper's socket for javo-api, and the helper's local
// address as its model's base URL; the real one goes to the helper. When the
// helper holds the API token and the platform serves its MCP endpoint (mcp),
// the agent also gets JAVO_MCP_URL, the helper's address of Tapas's MCP
// endpoint (its owner's connectors, Frames among them), and with it
// JAVO_AGENT_APP_TOOLS, appTools, how pi reaches Tapas's own app tools there
// (ai.agent.appTools; none when empty); it is set only where
// the helper is added, so an agent never lists a server that is not there. It runs
// after the steps that set those variables. An agent with neither
// credential, and every other template, is left as it is.
func addAgentHelper(s *workload.Spec, t *model.Template, runner podspec.Image, mcp bool, appTools string) {
	if t.Spec.Category != model.CategoryAgents {
		return
	}
	app := &s.Main
	held := func(e workload.Env) bool {
		return e.Name == envToken || e.Name == envAgentKey || e.Name == envAgentBaseURL
	}
	var moved, copied []workload.Env
	for _, e := range app.Env {
		switch {
		case held(e):
			moved = append(moved, e)
		case e.Name == envURL || e.Name == envInternalURL:
			copied = append(copied, e)
		}
	}
	isBaseURL := func(e workload.Env) bool { return e.Name == envAgentBaseURL }
	if !slices.ContainsFunc(moved, func(e workload.Env) bool { return !isBaseURL(e) }) {
		return
	}
	app.Env = slices.DeleteFunc(app.Env, held)
	app.SetEnv(workload.Env{Name: envAPISocket, Value: agentHelperSocket})
	if slices.ContainsFunc(moved, isBaseURL) {
		app.SetEnv(workload.Env{Name: envAgentBaseURL, Value: agentHelperModelURL})
	}
	if holdsToken := slices.ContainsFunc(moved, func(e workload.Env) bool { return e.Name == envToken }); holdsToken {
		// git reaches the code of the apps the person edits through the
		// helper, which adds the token.
		app.SetEnv(workload.Env{Name: envCodeURL, Value: agentHelperCodeURL})
		if mcp {
			app.SetEnv(workload.Env{Name: envMCPURL, Value: agentHelperMCPURL})
			if appTools != "" {
				app.SetEnv(workload.Env{Name: envAppTools, Value: appTools})
			}
		}
	}

	s.Pull(runner.PullSecrets)
	unit, vol, mount := HelperUnit(runner, append(copied, moved...))
	s.Volumes = append(s.Volumes, vol)
	s.Steps = append(s.Steps, unit)
	app.Mounts = append(app.Mounts, mount)
}

// HelperUnit is the agent-helper native sidecar, running the platform's
// image (runner) with env, and the volume that holds its socket. The mount
// is the read-only one for the pod's main container, which talks to the
// helper. args are added to the helper's own flags. A coding agent's pod and
// a job run's pod share it.
func HelperUnit(runner podspec.Image, env []workload.Env, args ...string) (workload.Unit, workload.Volume, workload.Mount) {
	javo := "/" + model.ProductName
	unit := workload.Unit{
		Name: AgentHelperContainer, Image: runner.Ref, ReadOnlyRoot: true, Stays: true,
		Command: append([]string{javo, "agent-helper", "--socket", agentHelperSocket, "--listen", agentHelperAddr}, args...),
		Env:     slices.Clone(env),
		Mounts:  []workload.Mount{{Volume: agentHelperVolume, Path: agentHelperDir}},
		// The main container starts once the helper answers, so its first call works.
		Ready: &workload.Check{Exec: []string{javo, "agent-helper", "--check", "--socket", agentHelperSocket}, Tries: 30},
	}
	return unit, workload.Volume{Name: agentHelperVolume}, workload.Mount{Volume: agentHelperVolume, Path: agentHelperDir, ReadOnly: true}
}
