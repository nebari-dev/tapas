// Package gaps serves "Report a gap": a person reports a bug or asks for a
// feature from inside Tapas, and reads back the reports they sent. A report
// is its reporter's own: nobody else lists or reads it here.
package gaps

import (
	"context"
	"crypto/rand"
	"errors"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/danielgtaylor/huma/v2"

	"github.com/nebari-dev/javo/internal/gateway/authn"
	"github.com/nebari-dev/javo/internal/gateway/problem"
	"github.com/nebari-dev/javo/internal/reasons"
	"github.com/nebari-dev/javo/internal/store"
)

// Route is where the report routes live.
const Route = "/api/gaps"

// The kinds of report.
const (
	KindBug     = "bug"
	KindFeature = "feature"
)

const (
	// MaxTitle is the most characters a report's title may have.
	MaxTitle = 200
	// MaxText is the most characters any other field may have.
	MaxText = 10000
	// PerDay is the most reports one person may send in 24 hours.
	PerDay = 20
)

// field is one text field of a kind of report.
type field struct {
	name     string
	required bool
	get      func(*GapReport) string
}

// fields are each kind's text fields; a field of another kind is refused.
var fields = map[string][]field{
	KindBug: {
		{"happened", true, func(r *GapReport) string { return r.Happened }},
		{"expected", true, func(r *GapReport) string { return r.Expected }},
		{"steps", false, func(r *GapReport) string { return r.Steps }},
	},
	KindFeature: {
		{"problem", true, func(r *GapReport) string { return r.Problem }},
		{"solution", false, func(r *GapReport) string { return r.Solution }},
		{"context", false, func(r *GapReport) string { return r.Context }},
	},
}

// API serves the report routes.
type API struct {
	DB *store.Store
	// Off is gapReports.enabled false: the status says so and every other
	// route answers 404.
	Off bool
	// Now is the clock; nil is time.Now.
	Now func() time.Time
}

// GapStatus is whether people may report gaps here.
type GapStatus struct {
	Enabled bool `json:"enabled" doc:"Report a gap is on"`
}

// GapReport is what a person sends: a bug (happened, expected, steps) or a
// feature request (problem, solution, context).
type GapReport struct {
	Kind     string `json:"kind" doc:"bug or feature"`
	Title    string `json:"title" doc:"One line, at most 200 characters"`
	Happened string `json:"happened,omitempty" doc:"Bug: what happened (required)"`
	Expected string `json:"expected,omitempty" doc:"Bug: what you expected (required)"`
	Steps    string `json:"steps,omitempty" doc:"Bug: the steps that make it happen"`
	Problem  string `json:"problem,omitempty" doc:"Feature: the problem it solves (required)"`
	Solution string `json:"solution,omitempty" doc:"Feature: the solution you propose"`
	Context  string `json:"context,omitempty" doc:"Feature: anything else that helps"`
}

// GapReportView is a stored report as its reporter reads it.
type GapReportView struct {
	ID        string    `json:"id"`
	Kind      string    `json:"kind" doc:"bug or feature"`
	Title     string    `json:"title"`
	Happened  string    `json:"happened,omitempty"`
	Expected  string    `json:"expected,omitempty"`
	Steps     string    `json:"steps,omitempty"`
	Problem   string    `json:"problem,omitempty"`
	Solution  string    `json:"solution,omitempty"`
	Context   string    `json:"context,omitempty"`
	CreatedAt time.Time `json:"createdAt"`
}

type idInput struct {
	ID string `path:"id" doc:"The report's id"`
}

// Register adds the report routes.
func (a *API) Register(api huma.API) {
	tagged := func(op huma.Operation) huma.Operation {
		op.Tags = []string{"gaps"}
		op.Errors = append(op.Errors, http.StatusUnauthorized, http.StatusForbidden, http.StatusNotFound)
		return op
	}

	huma.Register(api, tagged(huma.Operation{
		OperationID: "getGapStatus", Method: http.MethodGet, Path: Route + "/status",
		Summary: "Whether you may report a gap here",
	}), func(ctx context.Context, _ *struct{}) (*struct{ Body GapStatus }, error) {
		if err := authn.NoAppTokens(ctx); err != nil {
			return nil, err
		}
		return &struct{ Body GapStatus }{GapStatus{Enabled: !a.Off}}, nil
	})

	huma.Register(api, tagged(huma.Operation{
		OperationID: "createGapReport", Method: http.MethodPost, Path: Route,
		Summary: "Report a bug or ask for a feature (browser session only)",
		Description: "A bug needs happened and expected; a feature request needs problem. A field of the other " +
			"kind is refused. 429 after 20 reports in 24 hours. 404 while Report a gap is off.",
		DefaultStatus: http.StatusCreated,
		Security:      authn.SessionOnly,
		Errors:        []int{http.StatusUnprocessableEntity, http.StatusTooManyRequests},
	}), func(ctx context.Context, in *struct{ Body GapReport }) (*struct{ Body GapReportView }, error) {
		if authn.NoTokens(ctx) != nil {
			return nil, problem.New(http.StatusForbidden, reasons.Msg(reasons.MsgGapReportSessionOnly))
		}
		if a.Off {
			return nil, off()
		}
		r, err := check(in.Body)
		if err != nil {
			return nil, err
		}
		// The store keeps milliseconds: the answer says what a read gives back.
		now := a.now().Truncate(time.Millisecond)
		row := store.GapReport{ID: strings.ToLower(rand.Text()), Reporter: authn.User(ctx).ID, Kind: r.Kind, Title: r.Title,
			Details: detailsOf(&r), CreatedAt: now}
		switch err := a.DB.GapReports().Create(ctx, authn.Actor(ctx), row, PerDay, now.Add(-24*time.Hour)); {
		case errors.Is(err, store.ErrLimit):
			return nil, problem.New(http.StatusTooManyRequests, reasons.Msg(reasons.MsgGapReportTooMany, PerDay))
		case err != nil:
			return nil, problem.Internal("gap_report.create_failed", err)
		}
		return &struct{ Body GapReportView }{viewOf(row)}, nil
	})

	huma.Register(api, tagged(huma.Operation{
		OperationID: "listGapReports", Method: http.MethodGet, Path: Route,
		Summary: "The reports you sent, newest first",
	}), func(ctx context.Context, _ *struct{}) (*struct{ Body []GapReportView }, error) {
		if err := authn.NoAppTokens(ctx); err != nil {
			return nil, err
		}
		if a.Off {
			return nil, off()
		}
		rows, err := a.DB.GapReports().ListByReporter(ctx, authn.User(ctx).ID)
		if err != nil {
			return nil, problem.Internal("gap_report.list_failed", err)
		}
		out := &struct{ Body []GapReportView }{Body: make([]GapReportView, 0, len(rows))}
		for _, r := range rows {
			out.Body = append(out.Body, viewOf(r))
		}
		return out, nil
	})

	huma.Register(api, tagged(huma.Operation{
		OperationID: "getGapReport", Method: http.MethodGet, Path: Route + "/{id}",
		Summary:     "One report you sent",
		Description: "Another person's report is a 404, the same as one that does not exist.",
	}), func(ctx context.Context, in *idInput) (*struct{ Body GapReportView }, error) {
		if err := authn.NoAppTokens(ctx); err != nil {
			return nil, err
		}
		if a.Off {
			return nil, off()
		}
		r, err := a.DB.GapReports().Get(ctx, in.ID)
		switch {
		case errors.Is(err, store.ErrNotFound) || (err == nil && r.Reporter != authn.User(ctx).ID):
			return nil, problem.New(http.StatusNotFound, reasons.Msg(reasons.MsgGapReportNotFound))
		case err != nil:
			return nil, problem.Internal("gap_report.get_failed", err)
		}
		return &struct{ Body GapReportView }{viewOf(r)}, nil
	})
}

func (a *API) now() time.Time {
	if a.Now != nil {
		return a.Now()
	}
	return time.Now()
}

func off() error {
	return problem.New(http.StatusNotFound, reasons.Msg(reasons.MsgGapReportsOff))
}

// check trims r's fields and answers 422 naming every field that is wrong
// for its kind: missing, too long, or another kind's.
func check(r GapReport) (GapReport, error) {
	trim := func(s *string) { *s = strings.TrimSpace(*s) }
	for _, s := range []*string{&r.Kind, &r.Title, &r.Happened, &r.Expected, &r.Steps, &r.Problem, &r.Solution, &r.Context} {
		trim(s)
	}
	if _, ok := fields[r.Kind]; !ok {
		return r, problem.FieldError("kind", reasons.MsgGapKindInvalid)
	}
	var errs []problem.Field
	if r.Title == "" || utf8.RuneCountInString(r.Title) > MaxTitle {
		errs = append(errs, problem.Field{Name: "title", Msg: reasons.Msg(reasons.MsgGapTitleInvalid, MaxTitle)})
	}
	for _, kind := range []string{KindBug, KindFeature} {
		for _, f := range fields[kind] {
			v := f.get(&r)
			switch {
			case kind != r.Kind && v != "":
				errs = append(errs, problem.Field{Name: f.name, Msg: reasons.Msg(reasons.MsgGapFieldNotForKind)})
			case kind != r.Kind:
			case f.required && v == "":
				errs = append(errs, problem.Field{Name: f.name, Msg: reasons.Msg(reasons.MsgGapFieldMissing)})
			case utf8.RuneCountInString(v) > MaxText:
				errs = append(errs, problem.Field{Name: f.name, Msg: reasons.Msg(reasons.MsgGapFieldTooLong, MaxText)})
			}
		}
	}
	if len(errs) > 0 {
		return r, problem.Fields(errs...)
	}
	return r, nil
}

// detailsOf is r's own kind's fields that are set, by name.
func detailsOf(r *GapReport) map[string]string {
	out := map[string]string{}
	for _, f := range fields[r.Kind] {
		if v := f.get(r); v != "" {
			out[f.name] = v
		}
	}
	return out
}

func viewOf(r store.GapReport) GapReportView {
	d := r.Details
	return GapReportView{
		ID: r.ID, Kind: r.Kind, Title: r.Title, CreatedAt: r.CreatedAt,
		Happened: d["happened"], Expected: d["expected"], Steps: d["steps"],
		Problem: d["problem"], Solution: d["solution"], Context: d["context"],
	}
}
