package workflowrun

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/nebari-dev/javo/internal/auth/token"
	"github.com/nebari-dev/javo/internal/gateway/authn"
	"github.com/nebari-dev/javo/internal/gateway/problem"
	"github.com/nebari-dev/javo/internal/gateway/ratelimit"
	"github.com/nebari-dev/javo/internal/model"
	"github.com/nebari-dev/javo/internal/reasons"
	"github.com/nebari-dev/javo/internal/store"
)

// NoticeWindow is how far back a person's notices are listed: their
// recent activity.
const NoticeWindow = 30 * 24 * time.Hour

// RunNotice is a notice as the run that sent it reads it.
type RunNotice struct {
	ID         string    `json:"id"`
	Person     string    `json:"person" doc:"Whom the run told, as it named them: owner, or the username it gave"`
	PersonName string    `json:"personName" doc:"The person's display name (their username when they have none)"`
	Text       string    `json:"text"`
	Link       string    `json:"link,omitempty"`
	SentAt     time.Time `json:"sentAt"`
}

type tellInput struct {
	Run  string `header:"Tapas-Run" maxLength:"64" doc:"The run, as the agent helper beside it names it; the helper sets it, a client cannot"`
	Body struct {
		Person string `json:"person" minLength:"1" maxLength:"254" doc:"Whom to tell: owner, or a person's username on this platform"`
		Text   string `json:"text" minLength:"1" maxLength:"500" doc:"What to tell them, one line of plain words"`
		Link   string `json:"link,omitempty" maxLength:"500" doc:"A path inside the platform to open from it, such as /files/Workflows/talk"`
	}
}

type runNoticeOutput struct{ Body RunNotice }

// PersonNotice is a notice as the person told reads it.
type PersonNotice struct {
	ID         string    `json:"id"`
	Workflow   string    `json:"workflow" doc:"The workflow copy that told you"`
	Owner      string    `json:"owner" doc:"The name of the person whose workflow copy it is"`
	OwnerIsYou bool      `json:"ownerIsYou"`
	Text       string    `json:"text"`
	Link       string    `json:"link,omitempty" doc:"A path inside the platform"`
	SentAt     time.Time `json:"sentAt"`
}

type noticeListOutput struct {
	Body struct {
		Items []PersonNotice `json:"items" nullable:"false"`
	}
}

// NoticeMail is whether a person is mailed what waits for them.
type NoticeMail struct {
	On bool `json:"on" doc:"Whether the platform mails you what waits for you, and how your job runs ended, when nothing else brings it to you. On until you switch it off"`
}

type noticeMailOutput struct{ Body NoticeMail }

type noticeMailInput struct{ Body NoticeMail }

func (a *API) registerNotices(api huma.API, run, mine func(huma.Operation) huma.Operation) {
	huma.Register(api, run(huma.Operation{
		OperationID: "tellPerson", Method: http.MethodPost, Path: token.RunRoute + "/notices", DefaultStatus: http.StatusCreated,
		Summary:     "Tell a person something (a workflow run only)",
		Description: "Tells one person on this platform, by username or owner, one line they read among their recent activity. Nothing answers it. The same people may be told as asked.",
		Errors:      []int{http.StatusUnprocessableEntity, http.StatusTooManyRequests},
	}), a.tell)
	huma.Register(api, mine(huma.Operation{
		OperationID: "listNotices", Method: http.MethodGet, Path: authn.NoticesRoute,
		Summary: "What workflows told you in the last 30 days (browser only)",
	}), a.listNotices)
	huma.Register(api, mine(huma.Operation{
		OperationID: "getNoticeMail", Method: http.MethodGet, Path: authn.NoticesRoute + "/mail",
		Summary: "Whether you are mailed what waits for you (browser only)",
	}), a.noticeMail)
	huma.Register(api, mine(huma.Operation{
		OperationID: "setNoticeMail", Method: http.MethodPut, Path: authn.NoticesRoute + "/mail",
		Summary: "Switch the mails about what waits for you on or off (browser only)",
	}), a.setNoticeMail)
}

func (a *API) tell(ctx context.Context, in *tellInput) (*runNoticeOutput, error) {
	job, run, err := a.caller(ctx, in.Run)
	if err != nil {
		return nil, err
	}
	n := model.Notice{JobID: job.ID, RunID: run, Owner: job.Owner, AskedAs: strings.TrimSpace(in.Body.Person), Text: in.Body.Text, Link: in.Body.Link}
	if err := n.Validate(); err != nil {
		return nil, problem.New(http.StatusUnprocessableEntity, reasons.Msg(reasons.MsgNoticeInvalid, err.Error()))
	}
	// Telling counts against the copy's asking, before the person is looked up.
	if a.Limiter != nil {
		if wait, ok := a.Limiter.Take(ratelimit.Bucket{Key: "ask:" + job.ID, Spec: AskLimit}); !ok {
			return nil, problem.New(http.StatusTooManyRequests, reasons.Msg(reasons.MsgQuestionsTooOften)).
				WithHeader("Retry-After", strconv.Itoa(int(wait.Seconds())+1))
		}
	}
	if n.Person, err = a.person(ctx, job, n.AskedAs); err != nil {
		return nil, err
	}
	if n.Person != job.Owner && job.Installed != nil && !job.Installed.AskOthers {
		return nil, problem.New(http.StatusForbidden, reasons.Msg(reasons.MsgQuestionOwnerOnly))
	}
	told, err := a.DB.Notices().Tell(ctx, authn.Actor(ctx), n)
	switch {
	case errors.Is(err, store.ErrNotFound):
		return nil, problem.New(http.StatusForbidden, reasons.Msg(reasons.MsgRunTokenOnly))
	case err != nil:
		return nil, problem.Internal("tell", err)
	}
	who, err := a.namesOf(ctx, told.Person)
	if err != nil {
		return nil, err
	}
	return &runNoticeOutput{Body: RunNotice{
		ID: told.ID, Person: told.AskedAs, PersonName: cmpOr(who.DisplayName, who.Username), Text: told.Text, Link: told.Link, SentAt: told.CreatedAt,
	}}, nil
}

func (a *API) noticeMail(ctx context.Context, _ *struct{}) (*noticeMailOutput, error) {
	on, err := a.DB.People(store.IDRange{}).Mail(ctx, authn.User(ctx).ID)
	// Nobody mails someone with no row, such as a local account; the switch
	// is as it starts.
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		return nil, problem.Internal("read whether the person is mailed", err)
	}
	return &noticeMailOutput{Body: NoticeMail{On: on}}, nil
}

func (a *API) setNoticeMail(ctx context.Context, in *noticeMailInput) (*noticeMailOutput, error) {
	err := a.DB.People(store.IDRange{}).SetMail(ctx, authn.Actor(ctx), authn.User(ctx).ID, in.Body.On)
	if err != nil {
		return nil, problem.Internal("switch a person's mails", err)
	}
	return &noticeMailOutput{Body: in.Body}, nil
}

func (a *API) listNotices(ctx context.Context, _ *struct{}) (*noticeListOutput, error) {
	if authn.ViaToken(ctx) {
		return nil, problem.New(http.StatusForbidden, reasons.Msg(reasons.MsgNoticesSessionOnly))
	}
	person := authn.User(ctx).ID
	ns, err := a.DB.Notices().Recent(ctx, person, a.now().Add(-NoticeWindow))
	if err != nil {
		return nil, problem.Internal("list notices", err)
	}
	// The workflow's and owner's names, as a question shows them.
	qs := make([]model.Question, len(ns))
	for i, n := range ns {
		qs[i] = model.Question{JobID: n.JobID, Owner: n.Owner}
	}
	views, err := a.views(ctx, person, qs)
	if err != nil {
		return nil, err
	}
	out := &noticeListOutput{}
	out.Body.Items = make([]PersonNotice, len(ns))
	for i, n := range ns {
		out.Body.Items[i] = PersonNotice{
			ID: n.ID, Workflow: views[i].Workflow, Owner: views[i].Owner, OwnerIsYou: views[i].OwnerIsYou,
			Text: n.Text, Link: n.Link, SentAt: n.CreatedAt,
		}
	}
	return out, nil
}
