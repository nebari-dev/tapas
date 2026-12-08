package jobs

import (
	"github.com/nebari-dev/javo/internal/model"
)

// A job of engine agent runs its agent block: a headless coding agent run
// on the platform model, with the connector tools of its grant. The block
// is held like the grant: only the owner sets it, on create, with
// PUT /api/jobs/{name}/agent, or by approving the plan action set-job-agent
// a coding agent proposes.

// JobAgentBody is a job's agent block as the API takes and shows it.
type JobAgentBody struct {
	Prompt    string   `json:"prompt" minLength:"1" maxLength:"8000" doc:"What the agent is asked on every run"`
	Folder    string   `json:"folder,omitempty" maxLength:"4096" doc:"Where it works, relative to the home folder; empty is the home folder"`
	Skills    []string `json:"skills,omitempty" maxItems:"16" doc:"Skill files it is given, each relative to the home folder"`
	MaxTokens int64    `json:"maxTokens,omitempty" minimum:"0" maximum:"2000000" doc:"The tokens, input and output, one run may use; 0 is the default, 200000"`
}

// agentOf is the block a body asks for, as the model holds it; nil for none.
func agentOf(b *JobAgentBody) *model.JobAgent {
	if b == nil {
		return nil
	}
	return &model.JobAgent{Prompt: b.Prompt, Folder: b.Folder, Skills: b.Skills, MaxTokens: b.MaxTokens}
}

// agentView is the block a job holds as the API shows it; nil for none.
func agentView(a *model.JobAgent) *JobAgentBody {
	if a == nil {
		return nil
	}
	return &JobAgentBody{Prompt: a.Prompt, Folder: a.Folder, Skills: a.Skills, MaxTokens: a.MaxTokens}
}
