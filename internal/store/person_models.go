package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/nebari-dev/javo/internal/store/dbtime"
	"github.com/nebari-dev/javo/internal/store/sqlcgen"
)

// PersonModelList is one row of person_models: the model ids the key manager
// listed for a person, in its order, and when it did.
type PersonModelList struct {
	Person    string
	Models    []string
	FetchedAt time.Time
}

// PersonModels is the person_models table. Reading it never calls the key
// manager.
type PersonModels struct{ s *Store }

// PersonModels returns the person_models table.
func (s *Store) PersonModels() *PersonModels { return &PersonModels{s} }

// Put stores list, replacing the person's earlier row. Not audited.
func (p *PersonModels) Put(ctx context.Context, list PersonModelList) error {
	models := list.Models
	if models == nil {
		models = []string{}
	}
	raw, err := json.Marshal(models)
	if err != nil {
		return fmt.Errorf("encoding the model list: %w", err)
	}
	return p.s.inTx(ctx, func(q *sqlcgen.Queries) error {
		return q.UpsertPersonModels(ctx, sqlcgen.UpsertPersonModelsParams{
			Person: list.Person, Models: string(raw), FetchedAt: dbtime.From(list.FetchedAt),
		})
	})
}

// Get returns the person's list, or ErrNotFound.
func (p *PersonModels) Get(ctx context.Context, person string) (PersonModelList, error) {
	r, err := p.s.q.GetPersonModels(ctx, person)
	if errors.Is(err, sql.ErrNoRows) {
		return PersonModelList{}, ErrNotFound
	}
	if err != nil {
		return PersonModelList{}, err
	}
	var models []string
	if err := json.Unmarshal([]byte(r.Models), &models); err != nil {
		return PersonModelList{}, fmt.Errorf("decoding the model list of %s: %w", person, err)
	}
	return PersonModelList{Person: r.Person, Models: models, FetchedAt: r.FetchedAt.Time()}, nil
}

// Delete removes the person's row; none is fine. Not audited.
func (p *PersonModels) Delete(ctx context.Context, person string) error {
	return p.s.inTx(ctx, func(q *sqlcgen.Queries) error { return q.DeletePersonModels(ctx, person) })
}
