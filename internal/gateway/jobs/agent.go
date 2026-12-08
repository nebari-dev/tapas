package jobs

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"github.com/nebari-dev/javo/internal/actions"
	"github.com/nebari-dev/javo/internal/gateway/problem"
	"github.com/nebari-dev/javo/internal/model"
	"github.com/nebari-dev/javo/internal/reasons"
)

// A job of engine agent runs its agent block: a headless coding agent run
// on the platform model, with the connector tools of its grant. The block
// is one of the things a job holds (held.go): only the owner sets it, on
// create, with PUT /api/jobs/{name}/agent, or by approving the plan action
// set-job-agent a coding agent proposes, which may set the grant with it.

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

type jobAgentInput struct {
	Name  string `path:"name" maxLength:"63"`
	Owner string `query:"owner" maxLength:"253" doc:"Identity name of the job's owner; default the caller"`
	Body  struct {
		Agent JobAgentBody `json:"agent" doc:"What the job's coding agent is asked on every run; replaces the block before"`
	}
}

func (s *API) setAgent(ctx context.Context, in *jobAgentInput) (*jobOutput, error) {
	agent := agentOf(&in.Body.Agent)
	return s.setHeldRoute(ctx, in.Owner, in.Name, agentRule, func(*model.Job) (heldChange, error) {
		return heldChange{apply: func(sp *model.JobSpec) { sp.Agent = agent }}, nil
	})
}

// agentInfo describes set-job-agent.
var agentInfo = actions.Info{ID: actions.SetJobAgent, Summary: reasons.Msg(reasons.MsgActionSetJobAgentInfo),
	Params: []actions.Param{
		{Name: "agent", Doc: `a JSON object {"prompt": what the agent is asked on every run, "folder": where it works relative to the home folder, "skills": [skill files relative to the home folder], "maxTokens": the tokens one run may use, 0 for the default}`},
		{Name: "connectors", Doc: `optional: a JSON list of {"connector": short name, "tools": [tool names]}, each tool one the admin set to read, set with the agent; [] takes the grant away, absent leaves it as it is`},
	}}

// agentChange is the change set-job-agent asks for: the agent block, and
// the grant when param connectors is given, made together. The summary and
// changes show the prompt, folder, skills, token cap, the use of the
// platform model and the tools.
func (s *API) agentChange(ctx context.Context, job *model.Job, params map[string]string) (heldChange, error) {
	var body JobAgentBody
	dec := json.NewDecoder(bytes.NewReader([]byte(params["agent"])))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&body); err != nil {
		return heldChange{}, problem.New(http.StatusUnprocessableEntity, reasons.Msg(reasons.MsgJobAgentParamInvalid))
	}
	agent := agentOf(&body)
	grant := job.Spec.Connectors
	var changes []actions.Change
	if raw, ok := params["connectors"]; ok {
		var err error
		if grant, err = s.paramGrant(ctx, raw, reasons.MsgJobAgentParamInvalid); err != nil {
			return heldChange{}, err
		}
		changes = grantChanges(job.Spec.Connectors, grant)
	}
	was := job.Spec.Agent
	if was == nil {
		was = &model.JobAgent{}
	}
	platform := func(a *model.JobAgent) string {
		if a.Prompt == "" {
			return ""
		}
		return reasons.Msg(reasons.MsgJobAgentPlatformModel)
	}
	changes = append([]actions.Change{
		{Field: "prompt", From: was.Prompt, To: agent.Prompt},
		{Field: "folder", From: folderWords(was), To: folderWords(agent)},
		{Field: "skills", From: skillWords(was), To: skillWords(agent)},
		{Field: "maxTokens", From: capWords(was), To: capWords(agent)},
		{Field: "model", From: platform(was), To: platform(agent)},
	}, changes...)
	tools := reasons.Msg(reasons.MsgJobAgentNoTools)
	if len(grant) > 0 {
		tools = grantWords(grant)
	}
	summary := reasons.Msg(reasons.MsgActionSetJobAgent, cmp.Or(job.Spec.DisplayName, job.Name), job.Spec.Template, scheduleWords(job.Spec.Schedule),
		agent.Prompt, folderWords(agent), skillWords(agent), cmp.Or(agent.MaxTokens, model.DefaultAgentMaxTokens), tools)
	apply := func(sp *model.JobSpec) { sp.Agent, sp.Connectors = agent, grant }
	if job.Spec.Engine != model.JobEngineAgent {
		// A job the coding agent made itself becomes an agent job: its
		// template must run agents, and what it ran before goes.
		tpl, err := s.DB.Templates().Get(ctx, job.Spec.Template)
		if err != nil || tpl.Spec.Jobs == nil || !slices.Contains(tpl.Spec.Jobs.Engines, model.JobEngineAgent) {
			return heldChange{}, problem.New(http.StatusUnprocessableEntity, reasons.Msg(reasons.MsgJobAgentEngineMissing, job.Spec.Template))
		}
		changes = append([]actions.Change{{Field: "engine", From: job.Spec.Engine, To: model.JobEngineAgent}}, changes...)
		apply = func(sp *model.JobSpec) {
			sp.Engine, sp.Command, sp.Source, sp.Kernel = model.JobEngineAgent, nil, model.JobSource{}, ""
			sp.Agent, sp.Connectors = agent, grant
		}
	}
	return heldChange{apply: apply, summary: summary, changes: changes}, nil
}

func folderWords(a *model.JobAgent) string {
	if a.Prompt != "" && a.Folder == "" {
		return reasons.Msg(reasons.MsgJobAgentHomeFolder)
	}
	return a.Folder
}

func skillWords(a *model.JobAgent) string {
	if a.Prompt != "" && len(a.Skills) == 0 {
		return reasons.Msg(reasons.MsgJobAgentNoSkills)
	}
	return strings.Join(a.Skills, ", ")
}

func capWords(a *model.JobAgent) string {
	if a.Prompt == "" {
		return ""
	}
	return strconv.FormatInt(cmp.Or(a.MaxTokens, model.DefaultAgentMaxTokens), 10)
}
