// Package followups serves a person's meeting follow-ups: work a meeting
// left someone to do, with who owns it and when it is due
// (nebari-dev/tapas#316). The person, or an agent working for them, adds an
// item; only the person reads the list and marks an item done.
package followups

import (
	"context"
	"crypto/rand"
	"errors"
	"net/http"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/nebari-dev/javo/internal/gateway/authn"
	"github.com/nebari-dev/javo/internal/gateway/problem"
	"github.com/nebari-dev/javo/internal/reasons"
	"github.com/nebari-dev/javo/internal/store"
)

const route = "/api/follow-ups"

// dateLayout is the form of an item's due date.
const dateLayout = time.DateOnly

// API is the follow-up routes. With Enabled false (followUps.enabled off)
// every route answers 404 and says so.
type API struct {
	DB      *store.Store
	Enabled bool
	Now     func() time.Time
}

// FollowUp is one item as the API shows it.
type FollowUp struct {
	ID        string     `json:"id"`
	Title     string     `json:"title"`
	Owner     string     `json:"owner" doc:"Who does it, as the meeting named them: a name or an address"`
	Due       string     `json:"due" doc:"The date it is due, YYYY-MM-DD"`
	Meeting   string     `json:"meeting,omitempty" doc:"The title of the meeting it came from"`
	MeetingID string     `json:"meetingId,omitempty" doc:"The calendar event id of that meeting"`
	State     string     `json:"state" enum:"open,done"`
	CreatedAt time.Time  `json:"createdAt"`
	DoneAt    *time.Time `json:"doneAt,omitempty"`
}

type createInput struct {
	Body struct {
		Title     string `json:"title" minLength:"1" maxLength:"200"`
		Owner     string `json:"owner" minLength:"1" maxLength:"120" doc:"Who does it: a name or an address"`
		Due       string `json:"due" doc:"The date it is due, YYYY-MM-DD"`
		Meeting   string `json:"meeting,omitempty" maxLength:"200" doc:"The title of the meeting it came from"`
		MeetingID string `json:"meetingId,omitempty" maxLength:"1024" doc:"The calendar event id of that meeting"`
	}
}

type idInput struct {
	ID string `path:"id" maxLength:"64"`
}

type itemOutput struct{ Body FollowUp }

// Register adds the follow-up routes.
func (a *API) Register(api huma.API) {
	tagged := func(op huma.Operation) huma.Operation {
		op.Tags = []string{"follow-ups"}
		op.Errors = append(op.Errors, http.StatusUnauthorized, http.StatusForbidden, http.StatusNotFound)
		return op
	}

	huma.Register(api, tagged(huma.Operation{
		OperationID: "listFollowUps", Method: http.MethodGet, Path: route,
		Summary:     "Your meeting follow-ups: open ones first, soonest due first, then the ones done",
		Description: "404 when meeting follow-ups are off on this platform. Not for an app's or job's own token.",
	}), func(ctx context.Context, _ *struct{}) (*struct{ Body []FollowUp }, error) {
		if err := a.personOnly(ctx); err != nil {
			return nil, err
		}
		rows, err := a.DB.FollowUps().List(ctx, authn.User(ctx).ID)
		if err != nil {
			return nil, problem.Internal("list follow-ups", err)
		}
		out := make([]FollowUp, 0, len(rows))
		for _, r := range rows {
			out = append(out, view(r))
		}
		return &struct{ Body []FollowUp }{Body: out}, nil
	})

	huma.Register(api, tagged(huma.Operation{
		OperationID: "createFollowUp", Method: http.MethodPost, Path: route, DefaultStatus: http.StatusCreated,
		Summary:     "Add a follow-up to your list",
		Description: "404 when meeting follow-ups are off on this platform; 409 past the cap of open items.",
		Errors:      []int{http.StatusConflict, http.StatusUnprocessableEntity},
	}), func(ctx context.Context, in *createInput) (*itemOutput, error) {
		if !a.Enabled {
			return nil, off()
		}
		if _, err := time.Parse(dateLayout, in.Body.Due); err != nil {
			return nil, problem.Fields(problem.Field{Name: "due", Msg: "Give the date as YYYY-MM-DD."})
		}
		f := store.FollowUp{
			ID: rand.Text(), Person: authn.User(ctx).ID, Title: in.Body.Title, Owner: in.Body.Owner, Due: in.Body.Due,
			Meeting: in.Body.Meeting, MeetingID: in.Body.MeetingID, State: store.FollowUpOpen, CreatedAt: a.now(),
		}
		if err := a.DB.FollowUps().Create(ctx, f); err != nil {
			return nil, problem.Internal("add a follow-up", err)
		}
		return &itemOutput{Body: view(f)}, nil
	})

	huma.Register(api, tagged(huma.Operation{
		OperationID: "finishFollowUp", Method: http.MethodPost, Path: route + "/{id}/done",
		Summary:     "Mark one of your follow-ups done",
		Description: "404 when meeting follow-ups are off on this platform or the item is not yours. Not for an app's or job's own token.",
	}), func(ctx context.Context, in *idInput) (*itemOutput, error) {
		if err := a.personOnly(ctx); err != nil {
			return nil, err
		}
		person := authn.User(ctx).ID
		err := a.DB.FollowUps().Done(ctx, person, in.ID, a.now())
		if errors.Is(err, store.ErrNotFound) {
			return nil, problem.New(http.StatusNotFound, reasons.Msg(reasons.MsgFollowUpNotFound))
		}
		if err != nil {
			return nil, problem.Internal("finish a follow-up", err)
		}
		f, err := a.DB.FollowUps().Get(ctx, person, in.ID)
		if err != nil {
			return nil, problem.Internal("read a follow-up", err)
		}
		return &itemOutput{Body: view(f)}, nil
	})
}

// personOnly refuses the routes while off, and an app's or job's own token:
// an app may be shared, and the people it is shared with would read the
// person's meetings through it.
func (a *API) personOnly(ctx context.Context) error {
	if !a.Enabled {
		return off()
	}
	if authn.NoAppTokens(ctx) != nil {
		return problem.New(http.StatusForbidden, reasons.Msg(reasons.MsgFollowUpsListPersonOnly))
	}
	return nil
}

func (a *API) now() time.Time {
	if a.Now != nil {
		return a.Now()
	}
	return time.Now()
}

func off() error {
	return problem.New(http.StatusNotFound, reasons.Msg(reasons.MsgFollowUpsOff))
}

func view(f store.FollowUp) FollowUp {
	out := FollowUp{
		ID: f.ID, Title: f.Title, Owner: f.Owner, Due: f.Due, Meeting: f.Meeting, MeetingID: f.MeetingID,
		State: f.State, CreatedAt: f.CreatedAt,
	}
	if !f.DoneAt.IsZero() {
		at := f.DoneAt
		out.DoneAt = &at
	}
	return out
}
