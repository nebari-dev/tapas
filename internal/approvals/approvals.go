// Package approvals keeps the business decisions apps ask people to make:
// an app names who must decide, in steps, and learns the outcome. Approving
// changes nothing in Tapas; the app runs its own workflow. Agent plans, which
// apply a Tapas action for their owner, are internal/plans.
package approvals

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/nebari-dev/javo/internal/authz"
	"github.com/nebari-dev/javo/internal/model"
	"github.com/nebari-dev/javo/internal/reasons"
	"github.com/nebari-dev/javo/internal/store"
)

// States of a request.
const (
	Pending   = store.ApprovalPending
	Approved  = store.ApprovalApproved
	Declined  = store.ApprovalDeclined
	Expired   = store.ApprovalExpired
	Cancelled = store.ApprovalCancelled
)

// Decisions on a step.
const (
	Approve = "approve"
	Decline = "decline"
)

// Limits of a request.
const (
	DefaultExpiry     = 7 * 24 * time.Hour
	MinExpiry         = time.Minute
	MaxExpiry         = 30 * 24 * time.Hour
	MaxSteps          = 5
	MaxApprovers      = 10
	MaxTitle          = 200
	MaxDetails        = 8000
	MaxComment        = 2000
	MaxRef            = 200
	MaxGroup          = 200
	MaxCallbackPath   = 200
	DefaultMaxPending = 200
	// DefaultMaxPendingPerOwner caps the pending requests of all the apps of
	// one owner together.
	DefaultMaxPendingPerOwner = 1000
	// DefaultMaxWaiting is the most requests an inbox lists, the oldest,
	// and WaitingPerOwner the most of them from one app owner's apps, so no
	// owner can crowd the others out.
	DefaultMaxWaiting = 200
	WaitingPerOwner   = 20
	// KeepEnded is how long a request is kept after it ends, so its app can
	// still read the outcome.
	KeepEnded = 30 * 24 * time.Hour
)

var (
	// ErrNotFound is a request that does not exist or that the caller may
	// not see: the two answer alike.
	ErrNotFound = errors.New("approvals: not found")
	// ErrDone is a request no longer pending (or past its expiry).
	ErrDone = errors.New("approvals: already ended")
	// ErrNotYourTurn is a person named on the request but not on the step
	// waiting for a decision.
	ErrNotYourTurn = errors.New("approvals: not this person's step")
	// ErrStepDecided is an approver of a step another approver decided
	// first; the request is still pending, at a later step.
	ErrStepDecided = errors.New("approvals: another approver decided this step first")
	// ErrOwnRequest is the person the app named as asking: they may not
	// decide their own request.
	ErrOwnRequest = errors.New("approvals: the requester cannot decide")
	// ErrTooMany is an app, or its owner's apps together, at the cap of
	// pending requests.
	ErrTooMany = errors.New("approvals: too many pending requests")
	// ErrDecidedAStep is a person who decided an earlier step of the
	// request: one person decides at most one step.
	ErrDecidedAStep = errors.New("approvals: this person decided a step already")
)

// InvalidError is a request the app sent that cannot be stored: Field is
// the body field at fault, Code and Args its catalog message.
type InvalidError struct {
	Field string
	Code  reasons.MessageCode
	Args  []any
}

func (e *InvalidError) Error() string {
	return "approvals: " + e.Field + ": " + reasons.Msg(e.Code, e.Args...)
}

func invalid(field string, code reasons.MessageCode, args ...any) error {
	return &InvalidError{Field: field, Code: code, Args: args}
}

// App is the app whose own token asks: Name is its object name, Short the
// name people see.
type App struct {
	Namespace, Name, Short, Owner, DisplayName string
}

// Approver names who may decide a step: a person (their Tapas id) or a
// provider group. Exactly one is set.
type Approver struct {
	Person      string `json:"person,omitempty" maxLength:"200" doc:"A person's Tapas id, as the X-Tapas-Id header gives it"`
	Group       string `json:"group,omitempty" maxLength:"200" doc:"A group from the identity provider, as in X-Tapas-Groups"`
	DisplayName string `json:"displayName,omitempty" readOnly:"true" doc:"The person's name, when the request was made"`
}

// NewApprovalStep is one step of a new request: any one of its approvers decides it.
type NewApprovalStep struct {
	Approvers []Approver `json:"approvers" maxItems:"10"`
}

// NewApprovalRequest is what an app asks for.
type NewApprovalRequest struct {
	Title            string            `json:"title" maxLength:"200" doc:"What is to be decided, in a line"`
	Details          string            `json:"details,omitempty" maxLength:"8000" doc:"Plain text the approvers read; never rendered as HTML"`
	RequestedBy      string            `json:"requestedBy,omitempty" maxLength:"200" doc:"Tapas id of the person who asked, as the app says (X-Tapas-Id); they may not decide"`
	Steps            []NewApprovalStep `json:"steps" maxItems:"5" doc:"In order; each step is decided by any one of its approvers"`
	ExpiresInSeconds int               `json:"expiresInSeconds,omitempty" doc:"From 60 seconds to 30 days; default 7 days"`
	CallbackPath     string            `json:"callbackPath,omitempty" maxLength:"200" doc:"A path on this app that Tapas POSTs to after every change; a nudge to read the request again, not proof"`
	ExternalRef      string            `json:"externalRef,omitempty" maxLength:"200" doc:"The app's own reference, returned as given"`
}

// ApprovalDecision is what one person decided on a step.
type ApprovalDecision struct {
	Decision string    `json:"decision" enum:"approve,decline"`
	By       string    `json:"by" doc:"Tapas id of who decided"`
	ByName   string    `json:"byName,omitempty"`
	Comment  string    `json:"comment,omitempty"`
	At       time.Time `json:"at"`
}

// ApprovalStep is one step of a request, with its decision once made.
type ApprovalStep struct {
	Approvers []Approver        `json:"approvers"`
	Decision  *ApprovalDecision `json:"decision,omitempty"`
}

// ApprovalPerson is a person as a request shows them.
type ApprovalPerson struct {
	ID          string `json:"id"`
	DisplayName string `json:"displayName,omitempty"`
}

// ApprovalApp is the app that asked, as a request shows it.
type ApprovalApp struct {
	Name        string `json:"name" doc:"The app's short name"`
	DisplayName string `json:"displayName,omitempty"`
	Owner       string `json:"owner" doc:"Tapas id of the app's owner"`
	OwnerName   string `json:"ownerName,omitempty" doc:"The owner's name, when the request was made"`
}

// ApprovalRequest is a request as the API shows it.
type ApprovalRequest struct {
	ID          string          `json:"id"`
	State       string          `json:"state" enum:"pending,approved,declined,expired,cancelled"`
	Step        int             `json:"step" doc:"The step waiting for a decision"`
	Title       string          `json:"title"`
	Details     string          `json:"details,omitempty"`
	ExternalRef string          `json:"externalRef,omitempty"`
	App         ApprovalApp     `json:"app"`
	RequestedBy *ApprovalPerson `json:"requestedBy,omitempty" doc:"Who asked, as the app says"`
	Steps       []ApprovalStep  `json:"steps"`
	CreatedAt   time.Time       `json:"createdAt"`
	ExpiresAt   time.Time       `json:"expiresAt"`
	DecidedAt   time.Time       `json:"decidedAt,omitzero"`
	// row is the stored request, for the rules that read it.
	row store.ApprovalRequest
}

// People finds a person by their Tapas id; *store.People satisfies it.
type People interface {
	ByName(ctx context.Context, name string) (model.Person, error)
}

// Service keeps approval requests in the database.
type Service struct {
	DB     *store.Store
	People People
	Now    func() time.Time
	// MaxPending caps the pending requests of one app, MaxPendingPerOwner
	// those of all of one owner's apps, and MaxWaiting how many an inbox
	// lists; 0 means the Default of each.
	MaxPending, MaxPendingPerOwner int64
	MaxWaiting                     int
}

func orDefault[T int | int64](v, d T) T {
	if v > 0 {
		return v
	}
	return d
}

func (s *Service) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

// Create stores the request in for app, audited as actor.
func (s *Service) Create(ctx context.Context, actor model.Actor, app App, in NewApprovalRequest) (ApprovalRequest, error) {
	steps, approvers, err := s.check(ctx, &in)
	if err != nil {
		return ApprovalRequest{}, err
	}
	var requesterName string
	if in.RequestedBy != "" {
		p, err := s.person(ctx, "requestedBy", in.RequestedBy)
		if err != nil {
			return ApprovalRequest{}, err
		}
		requesterName = nameOf(p)
	}
	var ownerName string
	if p, err := s.People.ByName(ctx, app.Owner); err == nil {
		ownerName = nameOf(p)
	}
	expiry := DefaultExpiry
	if in.ExpiresInSeconds != 0 {
		expiry = time.Duration(in.ExpiresInSeconds) * time.Second
	}
	raw := make([]byte, 16)
	if _, err := rand.Read(raw); err != nil {
		return ApprovalRequest{}, err
	}
	body, err := json.Marshal(steps)
	if err != nil {
		return ApprovalRequest{}, err
	}
	at := s.now()
	row := store.ApprovalRequest{
		ID: base64.RawURLEncoding.EncodeToString(raw), AppNamespace: app.Namespace, AppName: app.Name, AppShort: app.Short,
		AppOwner: app.Owner, AppDisplay: app.DisplayName, AppOwnerName: ownerName, Requester: in.RequestedBy, RequesterName: requesterName,
		Title: in.Title, Details: in.Details, ExternalRef: in.ExternalRef, CallbackPath: in.CallbackPath,
		State: Pending, Steps: body, CreatedAt: at, ExpiresAt: at.Add(expiry),
	}
	caps := store.ApprovalCaps{
		PerApp: orDefault(s.MaxPending, DefaultMaxPending), PerOwner: orDefault(s.MaxPendingPerOwner, DefaultMaxPendingPerOwner),
	}
	au := store.ApprovalAudit{Detail: map[string]string{"title": in.Title, "steps": fmt.Sprint(len(steps))}}
	switch err := s.DB.Approvals().Create(ctx, actor, row, approvers, caps, au); {
	case errors.Is(err, store.ErrLimit):
		return ApprovalRequest{}, ErrTooMany
	case err != nil:
		return ApprovalRequest{}, err
	}
	slog.Info("approval.requested", "request", row.ID, "app", app.Short, "namespace", app.Namespace, "approvers", len(approvers))
	return s.view(row)
}

// callbackPath is a path on the app: no scheme, host, query or fragment,
// and no "." or ".." segment.
var callbackPath = regexp.MustCompile(`^/[A-Za-z0-9._~/-]*$`)

// check validates in, trimming its title, and returns its steps with the
// people's names and the approvers to index.
func (s *Service) check(ctx context.Context, in *NewApprovalRequest) ([]ApprovalStep, []store.ApprovalApprover, error) {
	in.Title = strings.TrimSpace(in.Title)
	switch {
	case in.Title == "" || utf8.RuneCountInString(in.Title) > MaxTitle || hasControl(in.Title, false):
		return nil, nil, invalid("title", reasons.MsgApprovalTitle, MaxTitle)
	case utf8.RuneCountInString(in.Details) > MaxDetails || hasControl(in.Details, true):
		return nil, nil, invalid("details", reasons.MsgApprovalDetails, MaxDetails)
	case utf8.RuneCountInString(in.ExternalRef) > MaxRef || hasControl(in.ExternalRef, false):
		return nil, nil, invalid("externalRef", reasons.MsgApprovalRef, MaxRef)
	case in.ExpiresInSeconds != 0 && (in.ExpiresInSeconds < int(MinExpiry.Seconds()) || in.ExpiresInSeconds > int(MaxExpiry.Seconds())):
		return nil, nil, invalid("expiresInSeconds", reasons.MsgApprovalExpiry, int(MinExpiry.Seconds()), int(MaxExpiry.Seconds()))
	case in.CallbackPath != "" && !validCallbackPath(in.CallbackPath):
		return nil, nil, invalid("callbackPath", reasons.MsgApprovalCallbackPath)
	case len(in.Steps) == 0 || len(in.Steps) > MaxSteps:
		return nil, nil, invalid("steps", reasons.MsgApprovalSteps, MaxSteps, MaxApprovers)
	}
	steps := make([]ApprovalStep, len(in.Steps))
	var index []store.ApprovalApprover
	for i, st := range in.Steps {
		if len(st.Approvers) == 0 || len(st.Approvers) > MaxApprovers {
			return nil, nil, invalid("steps", reasons.MsgApprovalSteps, MaxSteps, MaxApprovers)
		}
		for _, a := range st.Approvers {
			out := Approver{Person: strings.TrimSpace(a.Person), Group: strings.TrimSpace(a.Group)}
			switch {
			case (out.Person == "") == (out.Group == ""):
				return nil, nil, invalid("steps", reasons.MsgApprovalApprover)
			case out.Group != "":
				if len(out.Group) > MaxGroup || hasControl(out.Group, false) {
					return nil, nil, invalid("steps", reasons.MsgApprovalApprover)
				}
				index = append(index, store.ApprovalApprover{Step: i, Kind: "group", Name: out.Group})
			default:
				p, err := s.person(ctx, "steps", out.Person)
				if err != nil {
					return nil, nil, err
				}
				out.Person, out.DisplayName = p.Name, nameOf(p)
				index = append(index, store.ApprovalApprover{Step: i, Kind: "person", Name: p.Name})
			}
			steps[i].Approvers = append(steps[i].Approvers, out)
		}
	}
	return steps, index, nil
}

func validCallbackPath(p string) bool {
	if len(p) > MaxCallbackPath || !callbackPath.MatchString(p) || strings.Contains(p, "//") {
		return false
	}
	for _, seg := range strings.Split(p, "/") {
		if seg == "." || seg == ".." {
			return false
		}
	}
	return true
}

// hasControl reports a control character in s, or a bidirectional control
// (which would show text other than it reads, such as an amount reversed);
// newlines and tabs pass when multiline.
func hasControl(s string, multiline bool) bool {
	return strings.ContainsFunc(s, func(r rune) bool {
		if multiline && (r == '\n' || r == '\t' || r == '\r') {
			return false
		}
		return unicode.IsControl(r) || unicode.Is(unicode.Bidi_Control, r)
	})
}

// nameOf is how a person is shown: their display name, else username.
func nameOf(p model.Person) string {
	if p.DisplayName != "" {
		return p.DisplayName
	}
	return p.Username
}

// person is the person with Tapas id name; an unknown one is invalid in
// field.
func (s *Service) person(ctx context.Context, field, name string) (model.Person, error) {
	p, err := s.People.ByName(ctx, name)
	if errors.Is(err, store.ErrNotFound) {
		return model.Person{}, invalid(field, reasons.MsgApprovalUnknownPerson, name)
	}
	return p, err
}

// view is the request as the API shows it, read at the service's clock: a
// pending request past its expiry shows as expired.
func (s *Service) view(r store.ApprovalRequest) (ApprovalRequest, error) {
	out := ApprovalRequest{
		ID: r.ID, State: r.State, Step: r.Step, Title: r.Title, Details: r.Details, ExternalRef: r.ExternalRef,
		App:       ApprovalApp{Name: r.AppShort, DisplayName: r.AppDisplay, Owner: r.AppOwner, OwnerName: r.AppOwnerName},
		CreatedAt: r.CreatedAt, ExpiresAt: r.ExpiresAt, DecidedAt: r.DecidedAt, row: r,
	}
	if r.Requester != "" {
		out.RequestedBy = &ApprovalPerson{ID: r.Requester, DisplayName: r.RequesterName}
	}
	if err := json.Unmarshal(r.Steps, &out.Steps); err != nil {
		return ApprovalRequest{}, err
	}
	if out.State == Pending && !s.now().Before(r.ExpiresAt) {
		out.State = Expired
	}
	return out, nil
}

func (s *Service) get(ctx context.Context, id string) (ApprovalRequest, error) {
	r, err := s.DB.Approvals().Get(ctx, id)
	if errors.Is(err, store.ErrNotFound) {
		return ApprovalRequest{}, ErrNotFound
	}
	if err != nil {
		return ApprovalRequest{}, err
	}
	return s.view(r)
}

// ForApp is request id as app reads it: only the app that asked may.
func (s *Service) ForApp(ctx context.Context, app App, id string) (ApprovalRequest, error) {
	r, err := s.get(ctx, id)
	if err != nil {
		return ApprovalRequest{}, err
	}
	// The owner too: an app's object name is unique only while it exists.
	if r.row.AppNamespace != app.Namespace || r.row.AppName != app.Name || r.row.AppOwner != app.Owner {
		return ApprovalRequest{}, ErrNotFound
	}
	return r, nil
}

// ForPerson is request id as who reads it: only a person named on one of
// its steps (by id or by one of their groups) may.
func (s *Service) ForPerson(ctx context.Context, who authz.Principal, id string) (ApprovalRequest, error) {
	r, err := s.get(ctx, id)
	if err != nil {
		return ApprovalRequest{}, err
	}
	for _, st := range r.Steps {
		if names(st, who) {
			return r, nil
		}
	}
	return ApprovalRequest{}, ErrNotFound
}

// names reports whether step st names who, by id or by a group of theirs.
func names(st ApprovalStep, who authz.Principal) bool {
	for _, a := range st.Approvers {
		if a.Person != "" && a.Person == who.ID || a.Group != "" && slices.Contains(who.Groups, a.Group) {
			return true
		}
	}
	return false
}

// Waiting lists the requests who may decide now, oldest first: pending,
// not expired, the current step names them, and they are not the requester.
func (s *Service) Waiting(ctx context.Context, who authz.Principal) ([]ApprovalRequest, error) {
	limit := orDefault(s.MaxWaiting, DefaultMaxWaiting)
	inbox := store.ApprovalInbox{Person: who.ID, Limit: limit, PerOwner: WaitingPerOwner}
	rows, err := s.DB.Approvals().Waiting(ctx, "person", who.ID, inbox)
	if err != nil {
		return nil, err
	}
	for _, g := range who.Groups {
		more, err := s.DB.Approvals().Waiting(ctx, "group", g, inbox)
		if err != nil {
			return nil, err
		}
		rows = append(rows, more...)
	}
	slices.SortFunc(rows, func(a, b store.ApprovalRequest) int {
		if c := a.CreatedAt.Compare(b.CreatedAt); c != 0 {
			return c
		}
		return strings.Compare(a.ID, b.ID)
	})
	rows = slices.CompactFunc(rows, func(a, b store.ApprovalRequest) bool { return a.ID == b.ID })
	out := make([]ApprovalRequest, 0, len(rows))
	for _, row := range rows {
		r, err := s.view(row)
		if err != nil {
			return nil, err
		}
		if r.State == Pending && row.Requester != who.ID && !decidedAStep(r, who) {
			out = append(out, r)
		}
		if len(out) == limit {
			break
		}
	}
	return out, nil
}

// decidedAStep reports whether who decided a step of r already.
func decidedAStep(r ApprovalRequest, who authz.Principal) bool {
	for _, st := range r.Steps {
		if st.Decision != nil && st.Decision.By == who.ID {
			return true
		}
	}
	return false
}

// lostAStep reports whether who is named on an earlier step of r that
// someone else decided: they lost the race to decide it.
func lostAStep(r ApprovalRequest, who authz.Principal) bool {
	for _, st := range r.Steps[:r.Step] {
		if names(st, who) && st.Decision != nil && st.Decision.By != who.ID {
			return true
		}
	}
	return false
}

// Decide records who's decision on request id's waiting step. who must be
// named on that step and not be the requester; the request must still be
// pending. The comment is optional. Decided by who, audited as them.
func (s *Service) Decide(ctx context.Context, who authz.Principal, id string, approve bool, comment string) (ApprovalRequest, error) {
	if utf8.RuneCountInString(comment) > MaxComment || hasControl(comment, true) {
		return ApprovalRequest{}, invalid("comment", reasons.MsgApprovalComment, MaxComment)
	}
	r, err := s.ForPerson(ctx, who, id)
	if err != nil {
		return ApprovalRequest{}, err
	}
	named := r.State == Pending && names(r.Steps[r.Step], who)
	switch {
	case r.State != Pending:
		return r, ErrDone
	case !named && lostAStep(r, who):
		return r, ErrStepDecided
	case !named:
		return r, ErrNotYourTurn
	case r.row.Requester == who.ID:
		return r, ErrOwnRequest
	case decidedAStep(r, who):
		return r, ErrDecidedAStep
	}
	at := s.now()
	d := &ApprovalDecision{Decision: Decline, By: who.ID, ByName: who.DisplayName, Comment: strings.TrimSpace(comment), At: at}
	if approve {
		d.Decision = Approve
	}
	steps := slices.Clone(r.Steps)
	steps[r.Step].Decision = d
	m := store.ApprovalMove{State: Pending, Step: r.Step + 1, At: at, DecidedBy: who.ID}
	switch {
	case !approve:
		m.State, m.Step = Declined, r.Step
	case r.Step == len(steps)-1:
		m.State, m.Step = Approved, r.Step
	}
	au := store.ApprovalAudit{Action: "approval." + d.Decision, Detail: map[string]string{
		"title": r.Title, "step": fmt.Sprint(r.Step + 1), "comment": fmt.Sprint(d.Comment != ""),
	}}
	return s.move(ctx, model.Actor{Person: who.ID}, r, m, steps, au)
}

func (s *Service) move(ctx context.Context, actor model.Actor, r ApprovalRequest, m store.ApprovalMove, steps []ApprovalStep, au store.ApprovalAudit) (ApprovalRequest, error) {
	body, err := json.Marshal(steps)
	if err != nil {
		return ApprovalRequest{}, err
	}
	m.Steps = body
	row, err := s.DB.Approvals().Move(ctx, actor, r.ID, r.Step, m, au)
	if errors.Is(err, store.ErrConflict) {
		cur, gerr := s.get(ctx, r.ID)
		if gerr != nil {
			return ApprovalRequest{}, gerr
		}
		if cur.State == Pending {
			// Another approver decided this step first.
			return cur, ErrStepDecided
		}
		return cur, ErrDone
	}
	if err != nil {
		return ApprovalRequest{}, err
	}
	return s.view(row)
}

// Cancel withdraws app's pending request id, audited as actor.
func (s *Service) Cancel(ctx context.Context, actor model.Actor, app App, id string) (ApprovalRequest, error) {
	r, err := s.ForApp(ctx, app, id)
	if err != nil {
		return ApprovalRequest{}, err
	}
	if r.State != Pending {
		return r, ErrDone
	}
	au := store.ApprovalAudit{Action: "approval.cancel", Detail: map[string]string{"title": r.Title}}
	return s.move(ctx, actor, r, store.ApprovalMove{State: Cancelled, Step: r.Step, At: s.now()}, r.Steps, au)
}

// ExpireDue records every pending request past its expiry as expired,
// audited as the gateway, and returns how many.
func (s *Service) ExpireDue(ctx context.Context) (int, error) {
	n := 0
	for {
		rows, err := s.DB.Approvals().PastExpiry(ctx, s.now(), 100)
		if err != nil || len(rows) == 0 {
			return n, err
		}
		for _, row := range rows {
			r, err := s.view(row)
			if err != nil {
				return n, err
			}
			au := store.ApprovalAudit{Action: "approval.expire", Detail: map[string]string{"title": r.Title}}
			_, err = s.DB.Approvals().Move(ctx, model.Actor{System: model.SystemGateway}, r.ID, row.Step,
				store.ApprovalMove{State: Expired, Step: row.Step, Steps: row.Steps, At: s.now()}, au)
			if err != nil && !errors.Is(err, store.ErrConflict) {
				return n, err
			}
			n++
		}
	}
}

// RunJanitor expires requests past their expiry and deletes those ended
// more than KeepEnded ago, every interval until ctx ends.
func (s *Service) RunJanitor(ctx context.Context, every time.Duration) {
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			if _, err := s.ExpireDue(ctx); err != nil {
				slog.Error("expire approval requests", "err", err)
			}
			if _, err := s.DB.Approvals().Sweep(ctx, s.now().Add(-KeepEnded)); err != nil {
				slog.Error("sweep approval requests", "err", err)
			}
		}
	}
}
