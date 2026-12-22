package workflowrun

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/nebari-dev/javo/internal/auth/token"
	"github.com/nebari-dev/javo/internal/gateway/authn"
	"github.com/nebari-dev/javo/internal/gateway/problem"
	"github.com/nebari-dev/javo/internal/model"
	"github.com/nebari-dev/javo/internal/reasons"
	"github.com/nebari-dev/javo/internal/store"
)

// stateKey is what a state key may be: what a run names its own records
// by, never a path.
var stateKey = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:-]{0,127}$`)

// StateEntry is one key of a workflow's state.
type StateEntry struct {
	Key       string    `json:"key"`
	Value     any       `json:"value" doc:"The JSON value kept under the key"`
	Rev       int64     `json:"rev" doc:"How many times the key was written, from 1: give it back as rev to write only if nobody wrote it since"`
	UpdatedAt time.Time `json:"updatedAt"`
}

// StateKey is one key of a workflow's state, without its value.
type StateKey struct {
	Key       string    `json:"key"`
	Rev       int64     `json:"rev"`
	Size      int       `json:"size" doc:"The value's size in bytes, as JSON"`
	UpdatedAt time.Time `json:"updatedAt"`
}

func entryOf(e store.StateEntry) StateEntry {
	var v any
	_ = json.Unmarshal(e.Value, &v)
	return StateEntry{Key: e.Key, Value: v, Rev: e.Rev, UpdatedAt: e.UpdatedAt}
}

type stateListInput struct {
	Prefix string `query:"prefix" maxLength:"128" doc:"Only the keys that start with it"`
}

type stateListOutput struct {
	Body struct {
		Keys  []string   `json:"keys" nullable:"false" doc:"The keys, sorted"`
		Items []StateKey `json:"items" nullable:"false"`
	}
}

type stateKeyInput struct {
	Key string `path:"key" maxLength:"128"`
}

type stateSetInput struct {
	Key  string `path:"key" maxLength:"128"`
	Body struct {
		Value any    `json:"value" doc:"Any JSON value, at most 64 KiB"`
		Rev   *int64 `json:"rev,omitempty" minimum:"0" doc:"Write only if the key's revision is still this one (0: only if the key does not exist yet)"`
	}
}

type stateEntryOutput struct{ Body StateEntry }

type jobStateInput struct {
	Name string `path:"name" maxLength:"63"`
}

type jobStateOutput struct {
	Body struct {
		Items []StateEntry `json:"items" nullable:"false"`
	}
}

func (a *API) registerState(api huma.API, run func(huma.Operation) huma.Operation) {
	huma.Register(api, run(huma.Operation{
		OperationID: "listRunState", Method: http.MethodGet, Path: token.RunRoute + "/state",
		Summary: "The workflow's state keys (a workflow run only)",
	}), a.listState)
	huma.Register(api, run(huma.Operation{
		OperationID: "getRunState", Method: http.MethodGet, Path: token.RunRoute + "/state/{key}",
		Summary: "Read one key of the workflow's state (a workflow run only)",
		Errors:  []int{http.StatusNotFound},
	}), a.getState)
	huma.Register(api, run(huma.Operation{
		OperationID: "setRunState", Method: http.MethodPut, Path: token.RunRoute + "/state/{key}",
		Summary: "Write one key of the workflow's state (a workflow run only)",
		Errors:  []int{http.StatusConflict, http.StatusUnprocessableEntity, http.StatusRequestEntityTooLarge},
	}), a.setState)
	huma.Register(api, run(huma.Operation{
		OperationID: "deleteRunState", Method: http.MethodDelete, Path: token.RunRoute + "/state/{key}", DefaultStatus: http.StatusNoContent,
		Summary: "Delete one key of the workflow's state (a workflow run only)",
		Errors:  []int{http.StatusNotFound},
	}), a.deleteState)
	huma.Register(api, huma.Operation{
		OperationID: "listJobState", Method: http.MethodGet, Path: "/api/jobs/{name}/state", Tags: []string{"jobs"},
		Summary: "What your workflow keeps between its runs, read-only (browser only)", Security: authn.SessionOnly,
		Errors: []int{http.StatusUnauthorized, http.StatusNotFound},
	}, a.jobState)
}

func badKey(key string) error {
	if !stateKey.MatchString(key) {
		return problem.New(http.StatusUnprocessableEntity, reasons.Msg(reasons.MsgStateKeyInvalid))
	}
	return nil
}

// runJob is the job of the run token that made the request.
func (a *API) runJob(ctx context.Context) (model.Job, error) {
	job, _, err := a.caller(ctx, "")
	return job, err
}

func (a *API) listState(ctx context.Context, in *stateListInput) (*stateListOutput, error) {
	job, err := a.runJob(ctx)
	if err != nil {
		return nil, err
	}
	all, err := a.DB.State().List(ctx, job.ID)
	if err != nil {
		return nil, problem.Internal("list state", err)
	}
	out := &stateListOutput{}
	out.Body.Keys, out.Body.Items = []string{}, []StateKey{}
	for _, e := range all {
		if !strings.HasPrefix(e.Key, in.Prefix) {
			continue
		}
		out.Body.Keys = append(out.Body.Keys, e.Key)
		out.Body.Items = append(out.Body.Items, StateKey{Key: e.Key, Rev: e.Rev, Size: len(e.Value), UpdatedAt: e.UpdatedAt})
	}
	return out, nil
}

func (a *API) getState(ctx context.Context, in *stateKeyInput) (*stateEntryOutput, error) {
	job, err := a.runJob(ctx)
	if err != nil {
		return nil, err
	}
	if err := badKey(in.Key); err != nil {
		return nil, err
	}
	e, err := a.DB.State().Get(ctx, job.ID, in.Key)
	switch {
	case errors.Is(err, store.ErrNotFound):
		return nil, problem.New(http.StatusNotFound, reasons.Msg(reasons.MsgStateNotFound))
	case err != nil:
		return nil, problem.Internal("read state", err)
	}
	return &stateEntryOutput{Body: entryOf(e)}, nil
}

func (a *API) setState(ctx context.Context, in *stateSetInput) (*stateEntryOutput, error) {
	job, err := a.runJob(ctx)
	if err != nil {
		return nil, err
	}
	if err := badKey(in.Key); err != nil {
		return nil, err
	}
	value, err := json.Marshal(in.Body.Value)
	if err != nil || len(value) > store.MaxStateValue {
		return nil, problem.New(http.StatusUnprocessableEntity, reasons.Msg(reasons.MsgStateValueInvalid, store.MaxStateValue))
	}
	e, err := a.DB.State().Set(ctx, job.ID, in.Key, value, in.Body.Rev)
	switch {
	case errors.Is(err, store.ErrConflict):
		return nil, problem.New(http.StatusConflict, reasons.Msg(reasons.MsgStateChanged))
	case errors.Is(err, store.ErrLimit):
		return nil, problem.New(http.StatusRequestEntityTooLarge, reasons.Msg(reasons.MsgStateTooMuch, store.MaxStateKeys, store.MaxStateTotal))
	case err != nil:
		return nil, problem.Internal("write state", err)
	}
	return &stateEntryOutput{Body: entryOf(e)}, nil
}

func (a *API) deleteState(ctx context.Context, in *stateKeyInput) (*struct{}, error) {
	job, err := a.runJob(ctx)
	if err != nil {
		return nil, err
	}
	if err := badKey(in.Key); err != nil {
		return nil, err
	}
	switch err := a.DB.State().Delete(ctx, job.ID, in.Key); {
	case errors.Is(err, store.ErrNotFound):
		return nil, problem.New(http.StatusNotFound, reasons.Msg(reasons.MsgStateNotFound))
	case err != nil:
		return nil, problem.Internal("delete state", err)
	}
	return nil, nil
}

// jobState is the state of the caller's own job name: only its owner reads
// it, and nobody changes it here.
func (a *API) jobState(ctx context.Context, in *jobStateInput) (*jobStateOutput, error) {
	if authn.ViaToken(ctx) {
		return nil, problem.New(http.StatusForbidden, reasons.Msg(reasons.MsgJobStateSessionOnly))
	}
	u := authn.User(ctx)
	job, err := a.DB.Jobs().GetByOwnerName(ctx, u.ID, in.Name)
	switch {
	case errors.Is(err, store.ErrNotFound) || err == nil && !job.DeletedAt.IsZero():
		return nil, problem.New(http.StatusNotFound, reasons.Msg(reasons.MsgJobNotFound))
	case err != nil:
		return nil, problem.Internal("read the job", err)
	}
	all, err := a.DB.State().List(ctx, job.ID)
	if err != nil {
		return nil, problem.Internal("list state", err)
	}
	out := &jobStateOutput{}
	out.Body.Items = make([]StateEntry, len(all))
	for i, e := range all {
		out.Body.Items[i] = entryOf(e)
	}
	return out, nil
}
