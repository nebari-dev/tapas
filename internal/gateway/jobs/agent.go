package jobs

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"path"
	"slices"
	"strings"

	"github.com/danielgtaylor/huma/v2"

	"github.com/nebari-dev/javo/internal/chatbridge"
	"github.com/nebari-dev/javo/internal/files"
	"github.com/nebari-dev/javo/internal/gateway/storage"
	"github.com/nebari-dev/javo/internal/jobs/runner"
	"github.com/nebari-dev/javo/internal/model"
	"github.com/nebari-dev/javo/internal/reasons"
)

// RunMessage is a message of an agent step's conversation, as the chat
// shows one (an AI SDK UIMessage).
type RunMessage struct {
	ID    string           `json:"id"`
	Role  string           `json:"role" enum:"user,assistant"`
	Parts []map[string]any `json:"parts" doc:"The AI SDK's message parts: text, reasoning, step-start and dynamic-tool, as the chat's history has them; untrusted text"`
}

// RunAgent is what the run's agent steps said and did.
type RunAgent struct {
	Messages []RunMessage `json:"messages" doc:"Each pi session saved in the run folder's agent folder, in the order of their files, as the chat shows a conversation; empty for a run with none"`
}

type runAgentOutput struct{ Body RunAgent }

func (s *API) registerAgent(api huma.API, tagged func(huma.Operation) huma.Operation) {
	huma.Register(api, tagged(huma.Operation{
		OperationID: "getJobRunAgent", Method: http.MethodGet, Path: "/api/jobs/{name}/runs/{run}/agent",
		Summary:     "What a run's agent steps said and did, as the chat shows a conversation",
		Description: "An agent step that saves its pi session in the run folder's agent folder (pi --session-dir \"$JAVO_RUN_DIR/agent\") is shown here, read again while the run goes.",
		Errors:      []int{http.StatusNotFound},
	}), s.agent)
}

// agent reads the pi sessions an agent step saved in the run folder
// (runner.AgentDir) and translates them as the chat translates its history
// (chatbridge.SessionMessages). Only those who may read the run's log may
// read them.
func (s *API) agent(ctx context.Context, in *runInput) (*runAgentOutput, error) {
	job, err := s.authorized(ctx, in.Owner, in.Name)
	if err != nil {
		return nil, err
	}
	run, err := s.runOf(ctx, job, in.Run)
	if err != nil {
		return nil, err
	}
	out := &runAgentOutput{Body: RunAgent{Messages: []RunMessage{}}}
	if s.Homes == nil || run.Handle == "" || !isPathElement(run.Handle) {
		return out, nil
	}
	ctx = files.WithNamespace(ctx, job.Namespace)
	dir := path.Join(runner.RunsDir, job.Name, run.Handle, runner.AgentDir)
	listing, err := s.Homes.List(ctx, job.Owner, dir)
	switch {
	case errors.Is(err, files.ErrNotFound):
		return out, nil
	case err != nil:
		return nil, storage.HomeError(err, job.Owner, "list the run's agent sessions", dir, reasons.MsgLogsGone, reasons.MsgServerError)
	}
	var names []string
	for _, e := range listing.Entries {
		if !e.IsDir && strings.HasSuffix(e.Name, ".jsonl") && isPathElement(e.Name) {
			names = append(names, e.Name)
		}
	}
	slices.Sort(names)
	for i, name := range names {
		msgs, err := s.session(ctx, job, path.Join(dir, name))
		if err != nil {
			return nil, err
		}
		for _, m := range msgs {
			parts := make([]map[string]any, len(m.Parts))
			for j, p := range m.Parts {
				parts[j] = p
			}
			out.Body.Messages = append(out.Body.Messages, RunMessage{ID: fmt.Sprintf("s%d-%s", i, m.ID), Role: m.Role, Parts: parts})
		}
	}
	return out, nil
}

// session reads one saved session; one gone meanwhile has no messages.
func (s *API) session(ctx context.Context, job *model.Job, rel string) ([]chatbridge.Message, error) {
	rc, _, err := s.Homes.Open(ctx, job.Owner, rel)
	switch {
	case errors.Is(err, files.ErrNotFound):
		return nil, nil
	case errors.Is(err, files.ErrTooLarge):
		return nil, problemTooLarge()
	case err != nil:
		return nil, storage.HomeError(err, job.Owner, "open the run's agent session", rel, reasons.MsgLogsGone, reasons.MsgServerError)
	}
	defer rc.Close()
	msgs, err := chatbridge.SessionMessages(rc)
	if err != nil {
		return nil, fmt.Errorf("read the run's agent session: %w", err)
	}
	return msgs, nil
}

// isPathElement is a name that is one path element: not empty, "." or
// "..", with no separator.
func isPathElement(s string) bool {
	return s != "" && s != "." && s != ".." && !strings.ContainsAny(s, `/\`)
}
