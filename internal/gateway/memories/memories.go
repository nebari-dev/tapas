// Package memories serves a person's long-term memories: they list what Tapas
// remembers about them, delete any of it, and save one the chat suggested.
// Nothing here is stored without the person asking for it.
package memories

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/danielgtaylor/huma/v2"

	"github.com/nebari-dev/javo/internal/gateway/authn"
	"github.com/nebari-dev/javo/internal/gateway/problem"
	"github.com/nebari-dev/javo/internal/gateway/ratelimit"
	"github.com/nebari-dev/javo/internal/memory"
	"github.com/nebari-dev/javo/internal/reasons"
)

const memoriesRoute = "/api/memories"

// Store is the memory service the routes read and change; *memory.Service
// satisfies it. Delete checks that the memory is the owner's, and Remember
// runs the write check.
type Store interface {
	List(ctx context.Context, owner string) ([]memory.Memory, error)
	Delete(ctx context.Context, owner, id string) error
	Search(ctx context.Context, owner, agent, query string, limit int) ([]memory.Memory, error)
	Remember(ctx context.Context, owner, text string) ([]memory.Memory, error)
}

// Suggester proposes what to remember from a message a person typed, as
// one short sentence, given what is already remembered; "" for nothing.
type Suggester func(ctx context.Context, person, text string, have []string) string

// Forgetter drops what the recall cache holds for a person, so a deleted
// memory is not recalled from the cache; *agentproxy.RecallCache satisfies it.
type Forgetter interface {
	Forget(owner string)
}

// API is the memories routes. A nil Memories means memory is off on this
// platform: the routes answer 404 and say so.
type API struct {
	Memories Store
	Cache    Forgetter
	// Suggest proposes memories; nil (AI off, or no agent model) suggests
	// nothing.
	Suggest Suggester
	// Limit holds back a person asking for suggestions too often; nil
	// is a limiter of its own.
	Limit *ratelimit.Buckets
}

// Suggestion bounds: the longest message a suggestion is asked for, how many
// of the closest memories go with it, and how often one person may ask.
const (
	maxSuggestRunes = 8000
	suggestHave     = 5
)

var suggestLimit = ratelimit.Spec{Every: 2 * time.Second, Burst: 5}

type suggestInput struct {
	Body struct {
		Text string `json:"text" maxLength:"100000" doc:"The message you typed in the chat"`
	}
}

type suggestOutput struct {
	Body struct {
		Memory string `json:"memory" doc:"What is worth remembering from the message, as one short sentence; empty when there is nothing"`
	}
}

type saveInput struct {
	Body struct {
		Text string `json:"text" minLength:"1" maxLength:"1000" doc:"The memory, stored as written"`
	}
}

type saveOutput struct {
	Body []MemoryView
}

// MemoryView is one memory as the page shows it.
type MemoryView struct {
	ID        string    `json:"id"`
	Text      string    `json:"text"`
	CreatedAt time.Time `json:"createdAt"`
	UpdatedAt time.Time `json:"updatedAt"`
}

type idInput struct {
	ID string `path:"id" doc:"The memory's id"`
}

// Register adds the memories routes.
func (a *API) Register(api huma.API) {
	if a.Limit == nil {
		a.Limit = ratelimit.NewBuckets()
	}
	tagged := func(op huma.Operation) huma.Operation {
		op.Tags = []string{"memories"}
		op.Errors = append(op.Errors, http.StatusUnauthorized, http.StatusForbidden, http.StatusNotFound, http.StatusBadGateway)
		return op
	}

	huma.Register(api, tagged(huma.Operation{
		OperationID: "listMemories", Method: http.MethodGet, Path: memoriesRoute,
		Summary:     "What Tapas remembers about you, newest first",
		Description: "404 when memory is off on this platform; 502 when the memory service cannot be reached.",
	}), func(ctx context.Context, _ *struct{}) (*struct{ Body []MemoryView }, error) {
		if err := authn.NoAppTokens(ctx); err != nil {
			return nil, err
		}
		if a.Memories == nil {
			return nil, off()
		}
		list, err := a.Memories.List(ctx, authn.User(ctx).ID)
		if err != nil {
			return nil, unreachable("memory.list_failed", authn.User(ctx).ID, err)
		}
		sort.SliceStable(list, func(i, j int) bool { return list[i].CreatedAt.After(list[j].CreatedAt) })
		out := &struct{ Body []MemoryView }{Body: make([]MemoryView, 0, len(list))}
		for _, m := range list {
			out.Body = append(out.Body, MemoryView{ID: m.ID, Text: m.Text, CreatedAt: m.CreatedAt, UpdatedAt: m.UpdatedAt})
		}
		return out, nil
	})

	huma.Register(api, tagged(huma.Operation{
		OperationID: "suggestMemory", Method: http.MethodPost, Path: suggestRoute,
		Summary: "Ask whether a chat message holds something worth remembering",
		Description: "Asks the admin's agent model, within your daily AI allowance, and stores nothing. The answer is empty " +
			"for a question or a one-off request, for a message that starts with \"remember:\" (the chat stores those itself), " +
			"for something you already have, while there is no agent model, and when the model fails. " +
			"404 when memory is off on this platform.",
	}), a.suggest)

	huma.Register(api, tagged(huma.Operation{
		OperationID: "saveMemory", Method: http.MethodPost, Path: memoriesRoute,
		Summary: "Save a memory as written (browser session only)",
		Description: "Only you, signed in in the browser, can save a memory. No API token can, not even a coding agent's " +
			"own, so this answers 403 to any token. 422 when the text holds a Social Security number.",
		DefaultStatus: http.StatusCreated,
		Security:      authn.SessionOnly,
		Errors:        []int{http.StatusUnprocessableEntity},
	}), a.save)

	huma.Register(api, tagged(huma.Operation{
		OperationID: "deleteMemory", Method: http.MethodDelete, Path: memoriesRoute + "/{id}",
		Summary: "Delete one of your memories (browser session only)",
		Description: "Only you, signed in in the browser, can delete a memory. No API token can, not even a " +
			"coding agent's own, so this answers 403 to any token. Another person's memory is a 404, the same as " +
			"one that does not exist.",
		DefaultStatus: http.StatusNoContent,
		Security:      authn.SessionOnly,
	}), func(ctx context.Context, in *idInput) (*struct{}, error) {
		if authn.NoTokens(ctx) != nil {
			return nil, problem.New(http.StatusForbidden, reasons.Msg(reasons.MsgMemoryDeleteSessionOnly))
		}
		if a.Memories == nil {
			return nil, off()
		}
		owner := authn.User(ctx).ID
		err := a.Memories.Delete(ctx, owner, in.ID)
		switch {
		case errors.Is(err, memory.ErrNotFound):
			return nil, problem.New(http.StatusNotFound, reasons.Msg(reasons.MsgMemoryNotFound))
		case err != nil:
			return nil, unreachable("memory.delete_failed", owner, err)
		}
		if a.Cache != nil {
			a.Cache.Forget(owner)
		}
		return nil, nil
	})
}

const suggestRoute = "/api/ai/memory/suggest"

func (a *API) suggest(ctx context.Context, in *suggestInput) (*suggestOutput, error) {
	if err := authn.NoAppTokens(ctx); err != nil {
		return nil, err
	}
	if a.Memories == nil {
		return nil, off()
	}
	out := &suggestOutput{}
	text := strings.TrimSpace(in.Body.Text)
	if a.Suggest == nil || text == "" || utf8.RuneCountInString(text) > maxSuggestRunes {
		return out, nil
	}
	if _, ok := memory.ExplicitRemember(text); ok {
		return out, nil
	}
	owner := authn.User(ctx).ID
	if _, ok := a.Limit.Take(ratelimit.Bucket{Key: "memory-suggest/" + owner, Spec: suggestLimit}); !ok {
		return out, nil
	}
	// The memories closest to the message go with it, so the model does not
	// propose one the person has. Without them it could, so ask nothing.
	near, err := a.Memories.Search(ctx, owner, "", text, suggestHave)
	if err != nil {
		slog.Warn("memory.suggest_search_failed", "user", owner, "err", err)
		return out, nil
	}
	have := make([]string, 0, len(near))
	for _, m := range near {
		have = append(have, m.Text)
	}
	out.Body.Memory = a.Suggest(ctx, owner, text, have)
	return out, nil
}

func (a *API) save(ctx context.Context, in *saveInput) (*saveOutput, error) {
	if authn.NoTokens(ctx) != nil {
		return nil, problem.New(http.StatusForbidden, reasons.Msg(reasons.MsgMemorySaveSessionOnly))
	}
	if a.Memories == nil {
		return nil, off()
	}
	owner := authn.User(ctx).ID
	text := strings.TrimSpace(in.Body.Text)
	if text == "" {
		return nil, problem.FieldError("text", reasons.MsgInvalidRequest)
	}
	got, err := a.Memories.Remember(ctx, owner, text)
	switch {
	case errors.Is(err, memory.ErrWriteRefused):
		slog.Info("memory.write_refused", "user", owner, "reason", "ssn")
		return nil, problem.FieldError("text", reasons.MsgMemorySaveRefused)
	case err != nil:
		return nil, unreachable("memory.save_failed", owner, err)
	}
	slog.Info("memory.saved", "user", owner, "count", len(got))
	if a.Cache != nil {
		a.Cache.Forget(owner)
	}
	out := &saveOutput{Body: make([]MemoryView, 0, len(got))}
	for _, m := range got {
		out.Body = append(out.Body, MemoryView{ID: m.ID, Text: m.Text, CreatedAt: m.CreatedAt, UpdatedAt: m.UpdatedAt})
	}
	return out, nil
}

func off() error {
	return problem.New(http.StatusNotFound, reasons.Msg(reasons.MsgMemoryOff))
}

// unreachable logs event with the person's id and the memory service's error
// here and answers with the catalog's 502 title alone, so the error text never
// reaches the body.
func unreachable(event, user string, err error) error {
	slog.Warn(event, "user", user, "err", err)
	return problem.New(http.StatusBadGateway, reasons.Msg(reasons.MsgMemoryUnreachable))
}
