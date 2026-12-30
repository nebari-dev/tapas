// Package actions is the catalog of typed changes that diagnosis rules, a
// model, the command palette and agents may propose. A proposal becomes a
// plan (internal/plans) that a signed-in person approves, but for one that
// internal/consent has made at once.
package actions

// The ids of the app actions. A proposal names one of these.
const (
	Start   = "start"
	Stop    = "stop"
	Restart = "restart"
	Delete  = "delete"
	// Resize runs the app at another named size (param "size").
	Resize = "resize"
	// AttachSecret gives the app one of its owner's secrets as a variable
	// (params "secret" and "env", env defaulting to the secret's name).
	AttachSecret = "attach-secret"
	// DetachSecret takes the secret the app gets as variable "env" off it.
	DetachSecret = "detach-secret"
	// CreateApp creates a new app for the person who proposes it (target
	// the app's name as shown, params "template", "file", "size" and
	// "command", and the app's files as "files" and "filesBase64", written
	// once it is approved). It is hidden from the generic propose tools: an agent
	// proposes it through POST /api/plans or the MCP tool propose_plan.
	CreateApp = "create-app"
	// ConnectorCall is one call of a connector's tool that changes things
	// (target "<slug>__<tool>", param "arguments", the call's JSON object).
	// It is hidden: only the connectors' broker proposes it.
	ConnectorCall = "connector-call"
	// JobConnectors creates or changes a job together with the connector
	// calls it may make and the job rules that guard them (target the
	// job's short name, param "job", a JSON object). It is hidden from the
	// generic propose tools: a coding agent proposes it through
	// POST /api/plans or the MCP tool propose_plan.
	JobConnectors = "job-connectors"
	// ImportWorkflow imports a workflow from a Git repository's folder
	// (params "url", "ref", "path", and "task" for a folder without
	// workflow.yaml) or an OCI bundle (param "oci", pinned by digest) into
	// the person's shared workflows (target the workflow's name). It is
	// hidden from the generic propose tools: an agent proposes it through
	// POST /api/plans or the MCP tool propose_plan.
	ImportWorkflow = "import-workflow"
	// PublishDraft puts a draft of an app's code live (target the app's
	// short name, params "author", "draft" and "head", the commit looked
	// at). It is hidden from the generic propose tools: an editor's Publish
	// becomes one for the owner, and an agent proposes it through
	// POST /api/plans or the MCP tool propose_plan.
	PublishDraft = "publish-draft"
	// SkillChange adds, changes, removes, restores, keeps, or turns off or
	// on one of the person's skills (target the skill's folder in their
	// home, params "op", and "files", "remove" or "version" as the op
	// takes them). It is hidden from the generic propose tools: an agent
	// proposes it through POST /api/plans or the MCP tool propose_plan.
	SkillChange = "skill-change"
)

// Proposal names one catalog action, the object it targets (an app's short
// name and its owner) and its typed parameters. An empty Owner means the
// person who proposes it; a checked proposal (Planned) always names it, so a
// plan an admin makes for another person's app acts on that app.
type Proposal struct {
	Action string            `json:"action"`
	Target string            `json:"target"`
	Owner  string            `json:"owner,omitempty" maxLength:"253" doc:"Identity name of the app's owner; default the person proposing"`
	Params map[string]string `json:"params,omitempty"`
}

// WordsParam is the parameter of a ConnectorCall that says what the call
// does in the words of the agent that proposed it, for the person who
// approves it. It is shown and nothing else: what is sent is the call's
// arguments.
const WordsParam = "words"
