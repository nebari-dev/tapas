// Package plans keeps proposed changes until their owner approves or turns
// them down. Rules, a model, the command palette and agents (MCP) all propose
// through it; nothing they propose changes anything until a signed-in person
// approves it in the browser.
package plans

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"log/slog"
	"time"

	"github.com/nebari-dev/javo/internal/actions"
	"github.com/nebari-dev/javo/internal/model"
	"github.com/nebari-dev/javo/internal/store"
)

// Sources of a plan. An agent's plans are "mcp:<client name>".
const (
	SourceRules       = "rules"
	SourceAIDiagnosis = "ai-diagnosis"
	SourcePalette     = "palette"
	SourceMCPPrefix   = "mcp:"
	// SourceEditor is a plan someone who can edit an app asked its owner
	// for (Requester.Person names them): publishing their draft.
	SourceEditor = "editor"
	// SourceApp is a write an app made as the person using it (#551): the
	// person's own plan. Requester.App, AppName and AppOwner name the app.
	SourceApp = "app"
)

// States. A plan stays Pending until it is approved, rejected or withdrawn:
// it does not expire. Applying is held while the change is made, so two
// approvals of one plan cannot both make it.
const (
	Pending  = store.PlanPending
	Applying = "applying"
	Applied  = store.PlanApplied
	Rejected = store.PlanRejected
	Failed   = store.PlanFailed
)

// KeepDecided is how long a decided plan is kept: its approve page still
// says what became of it, and the Activity page lists it. A pending plan is
// never deleted.
const KeepDecided = 30 * 24 * time.Hour

// MaxDecided is how many decided plans Decided lists at most.
const MaxDecided = 200

var (
	ErrNotFound = errors.New("plans: not found")
	// ErrDone is a plan no longer pending; Plan.State says what became of it.
	ErrDone = errors.New("plans: already decided")
)

// Plan is a proposed change. ID is the secret handle: it is shown once to
// the person who may approve it and stored only as a hash.
type Plan struct {
	ID     string `json:"id"`
	Owner  string `json:"-"`
	Source string `json:"source"`
	// RequestedBy is the credential that proposed the plan, as the gateway
	// knows it. Source is what the caller says about itself (an MCP client
	// names itself), so the approval page shows both.
	RequestedBy Requester       `json:"requestedBy"`
	State       string          `json:"state" enum:"pending,applying,applied,rejected,failed"`
	Planned     actions.Planned `json:"planned"`
	Error       string          `json:"error,omitempty"`
	// Message is the catalog text for a plan that can no longer be decided.
	Message   string    `json:"message,omitempty"`
	CreatedAt time.Time `json:"createdAt"`
	// DecidedAt is when it left pending; absent while it waits.
	DecidedAt *time.Time `json:"decidedAt,omitempty" doc:"When it was approved, turned down or failed; absent while it waits"`
	// ApproveURL is the page the owner approves the plan at, given when it
	// is proposed so an agent can print it.
	ApproveURL string `json:"approveURL,omitempty" doc:"The page where the owner approves or turns down this change"`
	// row is the stored id (the hash of the handle).
	row string
}

// Requester is the credential a plan was proposed with: an API token
// (Token, its name), an app's own token (App, the app's short name, with
// its display name and its template's kind) or a job's (Job). All empty is
// the person's own browser session.
type Requester struct {
	Token   string `json:"token,omitempty" doc:"Name of the API token that proposed the plan"`
	App     string `json:"app,omitempty" doc:"Short name of the app whose own token proposed the plan"`
	AppName string `json:"appName,omitempty" doc:"Display name of the app whose own token proposed the plan"`
	AppKind string `json:"appKind,omitempty" doc:"Kind of that app's template, such as pi or claude-code"`
	Job     bool   `json:"job,omitempty" doc:"A job's own token proposed the plan"`
	// Person is who asked when it is someone other than the plan's owner:
	// an editor of the owner's app.
	Person string `json:"person,omitempty" doc:"Identity name of the person who asked, when not the owner"`
	// PersonName is that person's display name when they asked.
	PersonName string `json:"personName,omitempty" doc:"Display name of the person who asked, when not the owner"`
	// AppOwner is the owner of App when it is someone else's app the plan's
	// owner was using (SourceApp).
	AppOwner string `json:"appOwner,omitempty" doc:"Identity name of the owner of the app, when the plan's owner was using someone else's app"`
	// AppOwnerName is that owner's display name when the app asked.
	AppOwnerName string `json:"appOwnerName,omitempty" doc:"Display name of the owner of the app, when the plan's owner was using someone else's app"`
	// AppID is the row id of App for a SourceApp plan, which the app's
	// waiting plans are counted by; kept beside the body, not in it.
	AppID string `json:"-"`
}

// body is a plan's stored body: the planned change and who asked. A body
// stored before RequestedBy existed reads with it empty.
type body struct {
	actions.Planned
	RequestedBy Requester `json:"requestedBy"`
}

// Service stores plans in the database.
type Service struct {
	DB  *store.Store
	Now func() time.Time
}

func (s *Service) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

// StoredID is the id the plan with handle id is stored, and audited, under.
// The handle itself is a secret: it approves the plan.
func StoredID(id string) string { return key(id) }

// StoredID is the id p is stored by (the hash of its handle), which
// WhenStored and ApplyingID give too.
func (p Plan) StoredID() string { return p.row }

// applyingKey holds, in the context Approve gives apply, the stored id of
// the plan being applied.
type applyingKey struct{}

// ApplyingID is the stored id of the plan whose change ctx is making; "" when
// ctx is not the apply of an approval.
func ApplyingID(ctx context.Context) string {
	id, _ := ctx.Value(applyingKey{}).(string)
	return id
}

// storedKey holds, in the context a change is planned in, what to do once
// Create has tried to store it.
type storedKey struct{}

type whenStored struct {
	fn func(id string, err error) error
}

// Proposing is ctx for planning a change that Create then stores in it: the
// action may ask, with WhenStored, to be told how storing ended.
func Proposing(ctx context.Context) context.Context {
	return context.WithValue(ctx, storedKey{}, &whenStored{})
}

// WhenStored has Create, in ctx from Proposing, call fn once it has tried
// to store the plan: with the stored id, or with why it was not stored.
// When fn fails for a stored plan, the plan fails and Create answers fn's
// error. False when ctx is not from Proposing: nothing will call fn.
func WhenStored(ctx context.Context, fn func(id string, err error) error) bool {
	w, ok := ctx.Value(storedKey{}).(*whenStored)
	if ok {
		w.fn = fn
	}
	return ok
}

func key(id string) string {
	sum := sha256.Sum256([]byte(id))
	return hex.EncodeToString(sum[:])
}

// Create stores p for owner and returns it with its new id.
func (s *Service) Create(ctx context.Context, owner, source string, by Requester, p actions.Planned) (Plan, error) {
	raw := make([]byte, 16)
	if _, err := rand.Read(raw); err != nil {
		return Plan{}, err
	}
	out := Plan{ID: base64.RawURLEncoding.EncodeToString(raw), Owner: owner, Source: source, RequestedBy: by, State: Pending,
		Planned: p, CreatedAt: s.now()}
	data, err := json.Marshal(body{Planned: p, RequestedBy: by})
	if err != nil {
		return Plan{}, err
	}
	err = s.DB.Plans().Create(ctx, store.Plan{ID: key(out.ID), Owner: owner, Source: source, State: Pending,
		Body: data, CreatedAt: out.CreatedAt, App: by.AppID})
	if w, ok := ctx.Value(storedKey{}).(*whenStored); ok && w.fn != nil {
		if ferr := w.fn(key(out.ID), err); ferr != nil && err == nil {
			// Stored, but what was asked on storing failed: never approvable.
			if _, err := s.DB.Plans().Withdraw(context.WithoutCancel(ctx), model.Actor{Person: owner}, key(out.ID), ferr.Error()); err != nil {
				slog.Error("fail a plan stored without its record", "err", err)
			}
			return Plan{}, ferr
		}
	}
	return out, err
}

// Get returns owner's plan id. Another person's plan is ErrNotFound, the
// same as a missing one. id is the handle given at Create or the one
// Pending lists (the stored hash); either works only for the plan's owner.
func (s *Service) Get(ctx context.Context, owner, id string) (Plan, error) {
	r, err := s.row(ctx, id)
	switch {
	case errors.Is(err, store.ErrNotFound):
		return Plan{}, ErrNotFound
	case err != nil:
		return Plan{}, err
	case r.Owner != owner:
		return Plan{}, ErrNotFound
	}
	return planOf(id, r)
}

// row is the stored plan that id names: by the hash of the handle given at
// Create, else by the stored id itself (a handle Pending listed).
func (s *Service) row(ctx context.Context, id string) (store.Plan, error) {
	r, err := s.DB.Plans().Get(ctx, key(id))
	if errors.Is(err, store.ErrNotFound) && isKey(id) {
		return s.DB.Plans().Get(ctx, id)
	}
	return r, err
}

func isKey(id string) bool {
	b, err := hex.DecodeString(id)
	return err == nil && len(b) == sha256.Size
}

// Pending lists owner's plans waiting for a decision, oldest first. Each
// one's ID is its stored id, a handle that works for its owner only.
func (s *Service) Pending(ctx context.Context, owner string) ([]Plan, error) {
	rows, err := s.DB.Plans().Pending(ctx, owner)
	if err != nil {
		return nil, err
	}
	out := make([]Plan, 0, len(rows))
	for _, r := range rows {
		p, err := planOf(r.ID, r)
		if err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, nil
}

// Decided lists owner's plans decided in the last KeepDecided, the newest
// decision first, at most MaxDecided. Each one's ID is its stored id, as
// Pending gives it.
func (s *Service) Decided(ctx context.Context, owner string) ([]Plan, error) {
	rows, err := s.DB.Plans().Decided(ctx, owner, s.now().Add(-KeepDecided), MaxDecided)
	if err != nil {
		return nil, err
	}
	out := make([]Plan, 0, len(rows))
	for _, r := range rows {
		p, err := planOf(r.ID, r)
		if err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, nil
}

func planOf(id string, r store.Plan) (Plan, error) {
	out := Plan{ID: id, Owner: r.Owner, Source: r.Source, State: r.State, Error: r.Error, CreatedAt: r.CreatedAt, row: r.ID}
	if !r.DecidedAt.IsZero() {
		at := r.DecidedAt
		out.DecidedAt = &at
	}
	var b body
	if err := json.Unmarshal(r.Body, &b); err != nil {
		return Plan{}, err
	}
	out.Planned, out.RequestedBy = b.Planned, b.RequestedBy
	// What a call is shown to send is read from what applying it sends, so
	// the two cannot differ, whichever version stored the plan.
	if out.Planned.Action == actions.ConnectorCall {
		if changes, ok := actions.CallChanges(out.Planned.Params[actions.ArgumentsParam]); ok {
			out.Planned.Changes = changes
		}
	}
	return out, nil
}

// Audit names the object a plan acts on, for the audit row of its decision.
type Audit = store.PlanAudit

// Approve runs apply once for owner's pending plan id: it claims the plan
// (a second approval gets ErrDone), calls apply, and records the outcome,
// audited with the plan's source. When apply fails, the plan is Failed and
// apply's error is returned. The plan, which its owner alone reads, keeps
// what the error has for them (OwnerText) when that is more than its text;
// the audit row keeps the text.
func (s *Service) Approve(ctx context.Context, actor model.Actor, owner, id string, a Audit, apply func(context.Context, actions.Proposal) error) (Plan, error) {
	p, err := s.Get(ctx, owner, id)
	if err != nil {
		return Plan{}, err
	}
	if p.State != Pending {
		return p, ErrDone
	}
	if _, err := s.DB.Plans().Transition(ctx, actor, p.row, Pending, Applying, "", Audit{}); errors.Is(err, store.ErrConflict) {
		p, _ = s.Get(ctx, owner, id)
		return p, ErrDone
	} else if err != nil {
		return Plan{}, err
	}
	a.Detail = decisionDetail(a.Detail, p)
	if applyErr := apply(context.WithValue(ctx, applyingKey{}, p.row), p.Planned.Proposal); applyErr != nil {
		kept := applyErr.Error()
		var more interface{ OwnerText() string }
		if errors.As(applyErr, &more) && more.OwnerText() != "" {
			kept, a.Error = more.OwnerText(), applyErr.Error()
		}
		if _, err := s.DB.Plans().Transition(ctx, actor, p.row, Applying, Failed, kept, a); err != nil {
			slog.Error("record failed plan", "err", err)
		}
		return s.after(ctx, owner, id), applyErr
	}
	if _, err := s.DB.Plans().Transition(ctx, actor, p.row, Applying, Applied, "", a); err != nil {
		return Plan{}, err
	}
	return s.after(ctx, owner, id), nil
}

// Reject turns down owner's pending plan id.
func (s *Service) Reject(ctx context.Context, actor model.Actor, owner, id string, a Audit) (Plan, error) {
	p, err := s.Get(ctx, owner, id)
	if err != nil {
		return Plan{}, err
	}
	if p.State != Pending {
		return p, ErrDone
	}
	a.Detail = decisionDetail(a.Detail, p)
	if _, err := s.DB.Plans().Transition(ctx, actor, p.row, Pending, Rejected, "", a); errors.Is(err, store.ErrConflict) {
		p, _ = s.Get(ctx, owner, id)
		return p, ErrDone
	} else if err != nil {
		return Plan{}, err
	}
	return s.after(ctx, owner, id), nil
}

// Withdraw ends owner's pending plan id as Failed with reason, when whoever
// asked for it no longer waits for the decision. A plan already decided or
// gone is left as it is. It is not audited and Decided leaves it out:
// nothing was decided.
func (s *Service) Withdraw(ctx context.Context, owner, id, reason string) error {
	_, err := s.WithdrawPending(ctx, owner, id, reason)
	return err
}

// WithdrawPending is Withdraw, and reports whether the plan still waited.
func (s *Service) WithdrawPending(ctx context.Context, owner, id, reason string) (bool, error) {
	p, err := s.Get(ctx, owner, id)
	if errors.Is(err, ErrNotFound) || err == nil && p.State != Pending {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	_, err = s.DB.Plans().Withdraw(ctx, model.Actor{Person: owner}, p.row, reason)
	if errors.Is(err, store.ErrConflict) {
		return false, nil
	}
	return err == nil, err
}

func (s *Service) after(ctx context.Context, owner, id string) Plan {
	p, err := s.Get(ctx, owner, id)
	if err != nil {
		slog.Error("read plan", "err", err)
	}
	return p
}

// decisionDetail is the audit detail of deciding p: d, p's summary and who
// proposed it (requestedBy), which the row keeps after p is deleted.
func decisionDetail(d map[string]string, p Plan) map[string]string {
	out := map[string]string{"summary": p.Planned.Summary, "requested_by": requestedBy(p.RequestedBy)}
	for k, v := range d {
		out[k] = v
	}
	return out
}

// requestedBy is the credential that proposed a plan, in one word:
// "app:<short name>", "token:<name>", "job", "person:<identity name>", or
// "session" for the owner in the browser.
func requestedBy(r Requester) string {
	switch {
	case r.App != "":
		return "app:" + r.App
	case r.Token != "":
		return "token:" + r.Token
	case r.Job:
		return "job"
	case r.Person != "":
		return "person:" + r.Person
	}
	return "session"
}

// RunJanitor deletes plans decided more than KeepDecided ago every interval
// until ctx ends. Pending plans are left alone.
func (s *Service) RunJanitor(ctx context.Context, every time.Duration) {
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			if _, err := s.DB.Plans().Sweep(ctx, s.now().Add(-KeepDecided)); err != nil {
				slog.Error("sweep plans", "err", err)
			}
		}
	}
}
