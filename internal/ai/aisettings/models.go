package aisettings

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/nebari-dev/javo/internal/model"
	"github.com/nebari-dev/javo/internal/reasons"
	"github.com/nebari-dev/javo/internal/store"
)

// Bounds of the models an admin may set and read.
const (
	// MaxModels is the most models the agents and the chat may use.
	MaxModels = 50
	// maxListed is the most models of a provider's list that are kept.
	maxListed = 5000
	// maxListBytes is the largest /models answer read.
	maxListBytes = 16 << 20
	// listFor is how long a provider's list is kept.
	listFor = 5 * time.Minute
	// listWait is the longest a provider may take to list its models.
	listWait = 15 * time.Second
)

// ModelsInput is the models an admin saves for the coding agents and the
// chat: the default Model, the others people may pick, and those of all of
// them that take images. A model listed twice, or the default again, counts
// once.
type ModelsInput struct {
	Model               string
	Models, ImageModels []string
}

// SaveModels stores in as the agent models in force, in place of the
// platform config's ai.agent.model, models and imageModels, and records
// actor and the names of the lists that changed on the audit log. The
// provider and key stay as they are. A refused field is a *FieldError.
func (l *Live) SaveModels(ctx context.Context, actor model.Actor, in ModelsInput) error {
	st, err := l.load(ctx)
	if err != nil {
		return err
	}
	if !st.agent {
		return &FieldError{"model", reasons.MsgAIModelsNoAgents}
	}
	if err := checkModels(in); err != nil {
		return err
	}
	set := model.NewAgentSet(in.Model, in.Models, in.ImageModels)
	was := agentSet(st.cfg)
	var changed []string
	if was.Model != set.Model {
		changed = append(changed, "model")
	}
	if !slices.Equal(was.More, set.More) {
		changed = append(changed, "models")
	}
	if !slices.Equal(was.Images, set.Images) {
		changed = append(changed, "imageModels")
	}
	if err := l.DB.AIAgentModels().Put(ctx, actor, store.AIAgentModels{Model: set.Model, Models: set.More, ImageModels: set.Images}, changed); err != nil {
		return fmt.Errorf("save the AI models: %w", err)
	}
	l.changed()
	return nil
}

// ResetModels removes the saved models: the platform config's apply again.
func (l *Live) ResetModels(ctx context.Context, actor model.Actor) error {
	if err := l.DB.AIAgentModels().Reset(ctx, actor); err != nil {
		return fmt.Errorf("reset the AI models: %w", err)
	}
	l.changed()
	return nil
}

// modelID reports whether m may name a model.
func modelID(m string) bool {
	return m != "" && strings.TrimSpace(m) == m && utf8.RuneCountInString(m) <= MaxModelRunes && !strings.ContainsFunc(m, unicode.IsControl)
}

func checkModels(in ModelsInput) error {
	if !modelID(in.Model) {
		return &FieldError{"model", reasons.MsgAIModelsModel}
	}
	if len(in.Models) >= MaxModels {
		return &FieldError{"models", reasons.MsgAIModelsTooMany}
	}
	for i, m := range in.Models {
		if !modelID(m) {
			return &FieldError{fmt.Sprintf("models[%d]", i), reasons.MsgAIModelsModel}
		}
	}
	for i, m := range in.ImageModels {
		if m != in.Model && !slices.Contains(in.Models, m) {
			return &FieldError{fmt.Sprintf("imageModels[%d]", i), reasons.MsgAIModelsImages}
		}
	}
	return nil
}

// ProviderModel is a model the provider lists: its id, whether it takes
// images as the provider says (nil: it does not say), and its context
// window and longest answer in tokens (0: it does not say).
type ProviderModel struct {
	ID        string
	Images    *bool
	Context   int
	MaxOutput int
}

// listing is the provider's models of one settings revision.
type listing struct {
	rev    string
	at     time.Time
	models []ProviderModel
}

// ErrNoAgents is the answer of ProviderModels while agents have no model.
var ErrNoAgents = errors.New("the coding agents have no endpoint")

// llamaCpp is the owned_by of a model a llama.cpp server lists.
const llamaCpp = "llamacpp"

// ProviderModels is the models the provider in force lists at /models,
// read with the key in force and the agents' client, and kept for a while.
// OpenRouter says which take images in architecture.input_modalities, and
// the token limits in context_length and top_provider.max_completion_tokens;
// a provider that does not say leaves Images nil and the limits 0. A
// llama.cpp server's context is meta.n_ctx, the window it serves a request
// with, when it lists one: its context_length is the window the model was
// trained with, which can be larger.
func (l *Live) ProviderModels(ctx context.Context) ([]ProviderModel, error) {
	st, err := l.load(ctx)
	if err != nil {
		return nil, err
	}
	if !st.agent {
		return nil, ErrNoAgents
	}
	l.mu.Lock()
	if c := l.listed; c != nil && c.rev == st.rev && time.Since(c.at) < listFor {
		l.mu.Unlock()
		return c.models, nil
	}
	l.mu.Unlock()
	up := st.upstream
	ctx, cancel := context.WithTimeout(ctx, listWait)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, up.Base()+"/models", nil)
	if err != nil {
		return nil, err
	}
	if up.APIKey != "" {
		req.Header.Set("Authorization", "Bearer "+up.APIKey)
	}
	resp, err := up.Client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("list the provider's models: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("list the provider's models: %s", resp.Status)
	}
	var body struct {
		Data []struct {
			ID           string `json:"id"`
			Architecture *struct {
				InputModalities []string `json:"input_modalities"`
			} `json:"architecture"`
			Context     *float64 `json:"context_length"`
			TopProvider *struct {
				MaxOutput *float64 `json:"max_completion_tokens"`
			} `json:"top_provider"`
			OwnedBy string `json:"owned_by"`
			Meta    *struct {
				Context *float64 `json:"n_ctx"`
			} `json:"meta"`
		} `json:"data"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, maxListBytes)).Decode(&body); err != nil {
		return nil, fmt.Errorf("read the provider's models: %w", err)
	}
	out := make([]ProviderModel, 0, min(len(body.Data), maxListed))
	for _, d := range body.Data {
		if !modelID(d.ID) || len(out) == maxListed {
			continue
		}
		m := ProviderModel{ID: d.ID, Context: tokens(d.Context)}
		if d.OwnedBy == llamaCpp && d.Meta != nil {
			m.Context = cmp.Or(tokens(d.Meta.Context), m.Context)
		}
		if d.TopProvider != nil {
			m.MaxOutput = tokens(d.TopProvider.MaxOutput)
		}
		if a := d.Architecture; a != nil && a.InputModalities != nil {
			images := slices.Contains(a.InputModalities, "image")
			m.Images = &images
		}
		out = append(out, m)
	}
	slices.SortFunc(out, func(a, b ProviderModel) int { return strings.Compare(a.ID, b.ID) })
	out = slices.CompactFunc(out, func(a, b ProviderModel) bool { return a.ID == b.ID })
	l.mu.Lock()
	l.listed = &listing{rev: st.rev, at: time.Now(), models: out}
	l.mu.Unlock()
	return out, nil
}

// tokens is a count of tokens a provider lists, or 0 when it gives none or
// a number that is no count.
func tokens(n *float64) int {
	if n == nil || *n < 1 || *n > math.MaxInt32 {
		return 0
	}
	return int(*n)
}
