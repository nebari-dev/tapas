package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"github.com/nebari-dev/javo/internal/model"
	"github.com/nebari-dev/javo/internal/store/dbtime"
	"github.com/nebari-dev/javo/internal/store/sqlcgen"
)

// AIAgentModels is the models of the chat and the coding agents a platform
// admin set, used in place of the platform config's ai.agent.model,
// ai.agent.models and ai.agent.imageModels: the default Model, the other
// Models people may pick, and the ImageModels among them that take images.
// Rev is new on every write.
type AIAgentModels struct {
	Model               string
	Models, ImageModels []string
	Rev                 string
	UpdatedAt           time.Time
}

// AIAgentModelsTable is the ai_agent_models table: one row or none.
type AIAgentModelsTable struct{ s *Store }

// AIAgentModels returns the ai_agent_models table.
func (s *Store) AIAgentModels() *AIAgentModelsTable { return &AIAgentModelsTable{s} }

// aiModelsName names the row on the audit log.
const aiModelsName = "ai-models"

// Put replaces the models with m under a new revision, and records actor
// and the names of the fields that changed (never a value) on the audit log.
func (x *AIAgentModelsTable) Put(ctx context.Context, actor model.Actor, m AIAgentModels, changed []string) error {
	models, err := json.Marshal(nonNilList(m.Models))
	if err != nil {
		return err
	}
	images, err := json.Marshal(nonNilList(m.ImageModels))
	if err != nil {
		return err
	}
	return x.s.mutate(ctx, actor, func(q *sqlcgen.Queries) (effect, error) {
		err := q.UpsertAIAgentModels(ctx, sqlcgen.UpsertAIAgentModelsParams{
			Model: m.Model, Models: string(models), ImageModels: string(images), Rev: newID(), UpdatedAt: dbtime.From(now()),
		})
		return effect{audit: &auditRow{action: "ai.models.update", kind: aiSettingsKind, name: aiModelsName,
			detail: map[string][]string{"fields": changed}}}, err
	})
}

// Get returns the models, or ErrNotFound when the admin set none.
func (x *AIAgentModelsTable) Get(ctx context.Context) (AIAgentModels, error) {
	r, err := x.s.q.GetAIAgentModels(ctx)
	if errors.Is(err, sql.ErrNoRows) {
		return AIAgentModels{}, ErrNotFound
	}
	if err != nil {
		return AIAgentModels{}, err
	}
	out := AIAgentModels{Model: r.Model, Rev: r.Rev, UpdatedAt: r.UpdatedAt.Time()}
	if err := json.Unmarshal([]byte(r.Models), &out.Models); err != nil {
		return AIAgentModels{}, err
	}
	if err := json.Unmarshal([]byte(r.ImageModels), &out.ImageModels); err != nil {
		return AIAgentModels{}, err
	}
	return out, nil
}

// Reset removes the models, so the platform config's apply again, and
// records it on the audit log; none stored is fine and records nothing.
func (x *AIAgentModelsTable) Reset(ctx context.Context, actor model.Actor) error {
	return x.s.mutate(ctx, actor, func(q *sqlcgen.Queries) (effect, error) {
		n, err := q.DeleteAIAgentModels(ctx)
		if err != nil || n == 0 {
			return effect{}, err
		}
		return effect{audit: &auditRow{action: "ai.models.reset", kind: aiSettingsKind, name: aiModelsName}}, nil
	})
}

func nonNilList(l []string) []string {
	if l == nil {
		return []string{}
	}
	return l
}
