package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/nebari-dev/javo/internal/model"
	"github.com/nebari-dev/javo/internal/store/dbtime"
	"github.com/nebari-dev/javo/internal/store/sqlcgen"
)

// GapReport is one row of gap_reports: a bug or a feature request a person
// reported from inside Tapas. Details holds the kind's fields, as the
// gateway checked them; the store keeps whatever it is given.
type GapReport struct {
	ID, Reporter, Kind, Title string
	Details                   map[string]string
	CreatedAt                 time.Time
}

// gapReportKind names a report in the audit log.
const gapReportKind = "gap-report"

// GapReports is the gap_reports table.
type GapReports struct{ s *Store }

// GapReports returns the gap_reports table.
func (s *Store) GapReports() *GapReports { return &GapReports{s} }

// Create stores r unless its reporter already has max reports created at or
// after since, which is ErrLimit. The count and the insert run under the
// reporter's write lock, so two at once cannot both pass. It is audited as
// gap_report.create.
func (g *GapReports) Create(ctx context.Context, actor model.Actor, r GapReport, max int, since time.Time) error {
	details := r.Details
	if details == nil {
		details = map[string]string{}
	}
	raw, err := json.Marshal(details)
	if err != nil {
		return fmt.Errorf("encoding the report's details: %w", err)
	}
	return g.s.mutatePerson(ctx, actor, r.Reporter, func(q *sqlcgen.Queries) (effect, error) {
		n, err := q.CountGapReportsSince(ctx, sqlcgen.CountGapReportsSinceParams{Reporter: r.Reporter, CreatedAt: dbtime.From(since)})
		if err != nil {
			return effect{}, err
		}
		if n >= int64(max) {
			return effect{}, ErrLimit
		}
		if err := q.InsertGapReport(ctx, sqlcgen.InsertGapReportParams{
			ID: r.ID, Reporter: r.Reporter, Kind: r.Kind, Title: r.Title, Details: string(raw), CreatedAt: dbtime.From(r.CreatedAt),
		}); err != nil {
			return effect{}, err
		}
		return effect{audit: &auditRow{action: "gap_report.create", kind: gapReportKind, id: r.ID, owner: r.Reporter,
			detail: map[string]string{"kind": r.Kind}}}, nil
	})
}

// Get returns the report with this id, or ErrNotFound.
func (g *GapReports) Get(ctx context.Context, id string) (GapReport, error) {
	r, err := g.s.q.GetGapReport(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return GapReport{}, ErrNotFound
	}
	if err != nil {
		return GapReport{}, err
	}
	return gapReportOf(r)
}

// ListByReporter returns reporter's reports, newest first.
func (g *GapReports) ListByReporter(ctx context.Context, reporter string) ([]GapReport, error) {
	rows, err := g.s.q.ListGapReportsByReporter(ctx, reporter)
	if err != nil {
		return nil, err
	}
	out := make([]GapReport, 0, len(rows))
	for _, r := range rows {
		rep, err := gapReportOf(r)
		if err != nil {
			return nil, err
		}
		out = append(out, rep)
	}
	return out, nil
}

func gapReportOf(r sqlcgen.GapReport) (GapReport, error) {
	var details map[string]string
	if err := json.Unmarshal([]byte(r.Details), &details); err != nil {
		return GapReport{}, fmt.Errorf("decoding the details of gap report %s: %w", r.ID, err)
	}
	return GapReport{ID: r.ID, Reporter: r.Reporter, Kind: r.Kind, Title: r.Title, Details: details, CreatedAt: r.CreatedAt.Time()}, nil
}

// DeleteFor deletes every report of reporter (their account is being
// removed), with what is attached to them, and returns how many. Issues
// filed on GitHub stay there. It is audited as gap_report.delete_all.
func (g *GapReports) DeleteFor(ctx context.Context, actor model.Actor, reporter string) (int64, error) {
	var n int64
	err := g.s.mutate(ctx, actor, func(q *sqlcgen.Queries) (effect, error) {
		var err error
		if n, err = q.DeleteGapReportsByReporter(ctx, reporter); err != nil {
			return effect{}, err
		}
		return effect{audit: &auditRow{action: "gap_report.delete_all", kind: gapReportKind, owner: reporter, detail: map[string]int64{"count": n}}}, nil
	})
	return n, err
}
