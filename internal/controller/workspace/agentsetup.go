package workspace

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"time"

	"github.com/nebari-dev/javo/internal/activity"
	"github.com/nebari-dev/javo/internal/model"
)

// agentMark is what a chat app's agent is set up from when its pod starts
// (workload.Fingerprint.Agent). chat-start.sh runs pi-setup.mjs once, at
// the pod's start, and the bridge starts pi for each conversation from what
// it wrote: which of Tapas's tools pi shows the model (mcp.json), its
// models and its system prompt. The guide is a file the pod mounts once. A
// running pod keeps all of it: the platform's files are copied in from
// RunnerImage when the pod starts, and the settings pi-setup reads are its
// variables (the agent's model and the others it may use, MCP, the app
// tools' exposure, Frames). So the mark covers those, and the guides this
// controller ships. A change replaces the pod once nobody uses it
// (agentWait), and the next conversation is set up the new way.
//
// Only a chat, and what answers in a Slack channel, is marked: every turn there goes through the gateway, which
// records it as use, so the controller can tell when none runs. A terminal
// agent (pi, Claude Code) runs in tmux whether or not anyone is connected,
// so replacing its pod could cut off a turn; it is set up again when it
// next starts. "" for any other app.
func (r *Reconciler) agentMark(tpl *model.Template, agent agentModel, frames bool) string {
	if tpl.Spec.Kind != chatKind && tpl.Spec.Kind != model.KindChannel {
		return ""
	}
	setup := []any{
		r.RunnerImage.Ref, string(apiGuide), string(framesGuide),
		agent.mode, agent.model, agent.baseURL, agent.more, agent.images,
		r.MCP, r.AppTools, frames,
	}
	if len(r.Skills) > 0 {
		setup = append(setup, r.Skills)
	}
	b, _ := json.Marshal(setup)
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:8])
}

// agentQuiet is how long a chat goes unused before its pod is replaced for
// a new agent setup. A reply that runs counts as use at every flush of the
// gateways' activity (a stream open to it, or the chat asked whether one
// runs), so a chat unused this long runs none; and the bridge has stopped
// pi for every conversation unused for 10 minutes (chatbridge.Config.Idle),
// so the next message starts pi anew either way.
const agentQuiet = 10*time.Minute + activity.FlushEvery

// agentWait is how much longer app's pod must wait at now before it may be
// replaced for a new agent setup: zero once nobody has used it for
// agentQuiet.
func agentWait(app *model.App, now time.Time) time.Duration {
	if wait := agentQuiet - now.Sub(app.LastActiveAt); wait > 0 {
		return wait + time.Second
	}
	return 0
}
