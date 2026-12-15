// Package talks serves /api/talks: a conversation between two people, the
// one who started it and the one they invited (nebari-dev/tapas#317).
//
// Every route takes the person from the browser session and asks the store
// as that person; the store answers a talk only to its starter or invitee.
// Anyone else, a platform admin included, gets the same 404 as for a talk
// that does not exist. No API token reaches these routes
// (authn.IsTalkRoute).
package talks

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/danielgtaylor/huma/v2"

	"github.com/nebari-dev/javo/internal/ai"
	"github.com/nebari-dev/javo/internal/gateway/authn"
	"github.com/nebari-dev/javo/internal/gateway/problem"
	"github.com/nebari-dev/javo/internal/gateway/ratelimit"
	"github.com/nebari-dev/javo/internal/model"
	"github.com/nebari-dev/javo/internal/reasons"
	"github.com/nebari-dev/javo/internal/store"
)

// Route is where the talks API lives.
const Route = "/api/talks"

// StartBurst talks a person may start at once, then one per startEvery, so
// nobody can flood others with invitations.
const (
	StartBurst = 10
	startEvery = 10 * time.Minute
)

// Bounds of what a person writes.
const (
	maxTopicRunes   = 200
	maxMessageRunes = 8000
)

// People finds a person by their identity name.
type People interface {
	ByName(ctx context.Context, name string) (model.Person, error)
}

// Facilitator writes the facilitator's next message in a talk, as the
// person who just wrote (ai.Service.Facilitate).
type Facilitator interface {
	Facilitate(ctx context.Context, person string, t ai.Talk) ai.FacilitateResult
}

// API serves the talks routes.
type API struct {
	DB     *store.Store
	People People
	// On is talks.enabled; off, every route answers 404.
	On bool
	// Facilitator answers each person's message; nil (AI off) answers none.
	Facilitator Facilitator
	// Now is the clock; nil is time.Now.
	Now func() time.Time

	starts *ratelimit.Buckets
}

// TalkParty is one of a talk's two people.
type TalkParty struct {
	ID          string `json:"id" doc:"The person's identity name"`
	DisplayName string `json:"displayName"`
}

// Talk is a talk as either of its people sees it.
type Talk struct {
	ID        string    `json:"id"`
	Topic     string    `json:"topic"`
	Starter   TalkParty `json:"starter" doc:"The person who started the talk"`
	Invitee   TalkParty `json:"invitee" doc:"The person they invited"`
	CreatedAt time.Time `json:"createdAt"`
	UpdatedAt time.Time `json:"updatedAt" doc:"The time of the last message, or of the start"`
	// Steps is the facilitator's last proposal of next steps.
	Steps TalkSteps `json:"steps"`
	// AgreedAt is when both people accepted the same proposal; the talk then
	// takes no more messages.
	AgreedAt *time.Time `json:"agreedAt,omitempty" doc:"When both people accepted the same next steps; absent until then"`
}

// TalkSteps is the facilitator's last proposal of next steps and who
// accepted it.
type TalkSteps struct {
	Rev        int64      `json:"rev" doc:"Counts proposals from 1; 0 while none was made. Accept names it."`
	Items      []TalkStep `json:"items"`
	AcceptedBy []string   `json:"acceptedBy" doc:"The identity names of the people who accepted this proposal"`
}

// TalkStep is one next step.
type TalkStep struct {
	What  string    `json:"what"`
	Owner TalkParty `json:"owner" doc:"The one of the two people who does it"`
	Due   string    `json:"due" doc:"The date it is due, YYYY-MM-DD"`
}

// TalkMessage is one message of a talk.
type TalkMessage struct {
	Seq       int64     `json:"seq" doc:"The message's place in the talk, from 1"`
	Author    string    `json:"author" doc:"The identity name of the person who wrote it; empty for the facilitator"`
	Role      string    `json:"role" enum:"starter,invitee,facilitator" doc:"Who wrote it"`
	Text      string    `json:"text"`
	CreatedAt time.Time `json:"createdAt"`
}

// TalkDetail is a talk with its messages.
type TalkDetail struct {
	Talk     Talk          `json:"talk"`
	Messages []TalkMessage `json:"messages"`
}

// TalkStart is what starting a talk takes.
type TalkStart struct {
	Invitee string `json:"invitee" minLength:"1" maxLength:"253" doc:"The identity name of the person to invite, as the sharing directory gives it"`
	Topic   string `json:"topic" minLength:"1" maxLength:"800" doc:"What the talk is about, up to 200 characters"`
}

type startInput struct{ Body TalkStart }

type talkOutput struct {
	Status int
	Body   Talk
}

// TalkList is the caller's talks.
type TalkList struct {
	Items []Talk `json:"items"`
}

type listOutput struct {
	CacheControl string `header:"Cache-Control"`
	Body         TalkList
}

type idInput struct {
	ID string `path:"id" maxLength:"36"`
}

type detailOutput struct {
	CacheControl string `header:"Cache-Control"`
	Body         TalkDetail
}

// TalkPost is a message a person adds to a talk.
type TalkPost struct {
	Text string `json:"text" minLength:"1" maxLength:"32000" doc:"The message, up to 8000 characters"`
}

type postInput struct {
	ID   string `path:"id" maxLength:"36"`
	Body TalkPost
}

// TalkAccept names the proposal a person accepts.
type TalkAccept struct {
	Rev int64 `json:"rev" minimum:"1" doc:"The proposal's rev, as the talk shows it"`
}

type acceptInput struct {
	ID   string `path:"id" maxLength:"36"`
	Body TalkAccept
}

// TalkPosted is a message just added and the facilitator's reply to it.
type TalkPosted struct {
	Message TalkMessage `json:"message"`
	// Reply is absent when AI is off or the model could not answer.
	Reply *TalkMessage `json:"reply,omitempty" doc:"The facilitator's reply; absent when AI is off or the model could not answer"`
	// Note says why the model could not answer.
	Note string `json:"note,omitempty" doc:"Why the facilitator did not reply"`
}

type postOutput struct {
	Status int
	Body   TalkPosted
}

// Register adds the talks routes.
func (a *API) Register(api huma.API) {
	a.starts = ratelimit.NewBuckets()
	tags := []string{"talks"}
	errs := []int{http.StatusForbidden, http.StatusNotFound}
	huma.Register(api, huma.Operation{
		OperationID: "listTalks", Method: http.MethodGet, Path: Route,
		Summary: "The talks you started or were invited to, the latest first", Tags: tags, Security: authn.SessionOnly, Errors: errs,
	}, a.list)
	huma.Register(api, huma.Operation{
		OperationID: "startTalk", Method: http.MethodPost, Path: Route, DefaultStatus: http.StatusCreated,
		Summary: "Start a talk with one other person", Tags: tags, Security: authn.SessionOnly, Errors: append(errs, http.StatusUnprocessableEntity, http.StatusTooManyRequests),
	}, a.start)
	huma.Register(api, huma.Operation{
		OperationID: "getTalk", Method: http.MethodGet, Path: Route + "/{id}",
		Summary: "A talk and its messages", Tags: tags, Security: authn.SessionOnly, Errors: errs,
	}, a.get)
	huma.Register(api, huma.Operation{
		OperationID: "postTalkMessage", Method: http.MethodPost, Path: Route + "/{id}/messages", DefaultStatus: http.StatusCreated,
		Summary: "Add your message to a talk", Tags: tags, Security: authn.SessionOnly, Errors: append(errs, http.StatusConflict, http.StatusUnprocessableEntity),
		Description: "With AI on, the facilitator replies, and may propose next steps. An agreed talk takes no more messages (409).",
	}, a.post)
	huma.Register(api, huma.Operation{
		OperationID: "acceptTalkSteps", Method: http.MethodPost, Path: Route + "/{id}/accept",
		Summary: "Accept the next steps the facilitator proposed", Tags: tags, Security: authn.SessionOnly, Errors: append(errs, http.StatusConflict),
		Description: "Once both people accept the same proposal the talk is agreed. 409 when rev is not the newest proposal or the talk is already agreed.",
	}, a.accept)
}

// person is the caller, or the refusal: talks off, or an API token (also
// refused before the route, by authn.IsTalkRoute).
func (a *API) person(ctx context.Context) (string, error) {
	if !a.On {
		return "", problem.New(http.StatusNotFound, reasons.Msg(reasons.MsgTalksOff))
	}
	if authn.ViaToken(ctx) {
		return "", problem.New(http.StatusForbidden, reasons.Msg(reasons.MsgTalksSessionOnly))
	}
	return authn.User(ctx).ID, nil
}

func (a *API) now() time.Time {
	if a.Now != nil {
		return a.Now()
	}
	return time.Now()
}

func notFound() error { return problem.New(http.StatusNotFound, reasons.Msg(reasons.MsgTalkNotFound)) }

// writeError is the answer to a store write's error.
func writeError(err error, what string) error {
	switch {
	case errors.Is(err, store.ErrNotFound):
		return notFound()
	case errors.Is(err, store.ErrTalkAgreed):
		return problem.New(http.StatusConflict, reasons.Msg(reasons.MsgTalkAgreed))
	case errors.Is(err, store.ErrConflict):
		return problem.New(http.StatusConflict, reasons.Msg(reasons.MsgTalkStepsChanged))
	}
	return problem.Internal(what, err)
}

func (a *API) list(ctx context.Context, _ *struct{}) (*listOutput, error) {
	me, err := a.person(ctx)
	if err != nil {
		return nil, err
	}
	talks, err := a.DB.Talks().List(ctx, me)
	if err != nil {
		return nil, problem.Internal("list talks", err)
	}
	out := &listOutput{CacheControl: "no-store"}
	out.Body.Items = make([]Talk, len(talks))
	names := map[string]TalkParty{}
	for i, t := range talks {
		out.Body.Items[i] = a.view(ctx, t, names)
	}
	return out, nil
}

func (a *API) start(ctx context.Context, in *startInput) (*talkOutput, error) {
	me, err := a.person(ctx)
	if err != nil {
		return nil, err
	}
	topic := strings.Join(strings.Fields(model.PrintableText(in.Body.Topic)), " ")
	if topic == "" || utf8.RuneCountInString(topic) > maxTopicRunes {
		return nil, problem.FieldError("topic", reasons.MsgInvalidRequest)
	}
	if wait, ok := a.starts.Take(ratelimit.Bucket{Key: me, Spec: ratelimit.Spec{Every: startEvery, Burst: StartBurst}}); !ok {
		return nil, problem.New(http.StatusTooManyRequests, reasons.Msg(reasons.MsgTooManyTalks)).
			WithHeader("Retry-After", strconv.Itoa(int(wait.Seconds())+1))
	}
	if in.Body.Invitee == me {
		return nil, problem.FieldError("invitee", reasons.MsgTalkInviteeSelf)
	}
	if _, err := a.People.ByName(ctx, in.Body.Invitee); errors.Is(err, store.ErrNotFound) {
		return nil, problem.FieldError("invitee", reasons.MsgTalkInviteeUnknown)
	} else if err != nil {
		return nil, problem.Internal("find the invitee", err)
	}
	t, err := a.DB.Talks().Start(ctx, store.Talk{Topic: topic, Starter: me, Invitee: in.Body.Invitee, CreatedAt: a.now()})
	if err != nil {
		return nil, problem.Internal("start a talk", err)
	}
	return &talkOutput{Status: http.StatusCreated, Body: a.view(ctx, t, map[string]TalkParty{})}, nil
}

func (a *API) get(ctx context.Context, in *idInput) (*detailOutput, error) {
	me, err := a.person(ctx)
	if err != nil {
		return nil, err
	}
	t, err := a.DB.Talks().Get(ctx, in.ID, me)
	if errors.Is(err, store.ErrNotFound) {
		return nil, notFound()
	}
	if err != nil {
		return nil, problem.Internal("read a talk", err)
	}
	msgs, err := a.DB.Talks().Messages(ctx, in.ID, me)
	if errors.Is(err, store.ErrNotFound) {
		return nil, notFound()
	}
	if err != nil {
		return nil, problem.Internal("read a talk's messages", err)
	}
	out := &detailOutput{CacheControl: "no-store"}
	out.Body.Talk = a.view(ctx, t, map[string]TalkParty{})
	out.Body.Messages = make([]TalkMessage, len(msgs))
	for i, m := range msgs {
		out.Body.Messages[i] = messageOf(t, m)
	}
	return out, nil
}

func (a *API) post(ctx context.Context, in *postInput) (*postOutput, error) {
	me, err := a.person(ctx)
	if err != nil {
		return nil, err
	}
	text := strings.TrimSpace(model.PrintableText(in.Body.Text))
	if text == "" || utf8.RuneCountInString(text) > maxMessageRunes {
		return nil, problem.FieldError("text", reasons.MsgInvalidRequest)
	}
	m, err := a.DB.Talks().Post(ctx, in.ID, me, text, a.now())
	if err != nil {
		return nil, writeError(err, "add a talk message")
	}
	t, err := a.DB.Talks().Get(ctx, in.ID, me)
	if err != nil {
		return nil, problem.Internal("read a talk", err)
	}
	out := &postOutput{Status: http.StatusCreated, Body: TalkPosted{Message: messageOf(t, m)}}
	if a.Facilitator != nil {
		out.Body.Reply, out.Body.Note = a.facilitate(ctx, t, me)
	}
	return out, nil
}

// facilitate asks the facilitator for its reply to the talk t as me sees
// it, now ending with me's message, and adds it with the next steps it
// proposes. The model gets the topic, the two display names and the
// messages by role: no identity names. me's message is saved by then, so a
// failure is the note that says why there is no reply, never an error.
func (a *API) facilitate(ctx context.Context, t store.Talk, me string) (*TalkMessage, string) {
	msgs, err := a.DB.Talks().Messages(ctx, t.ID, me)
	if err != nil {
		slog.Error("read a talk's messages", "err", err)
		return nil, reasons.Msg(reasons.MsgServerError)
	}
	v := a.view(ctx, t, map[string]TalkParty{})
	in := ai.Talk{Topic: t.Topic, Starter: v.Starter.DisplayName, Invitee: v.Invitee.DisplayName, Today: a.now().UTC().Format(time.DateOnly)}
	for _, m := range msgs {
		in.Messages = append(in.Messages, ai.TalkLine{Role: ai.TalkRole(roleOf(t, m.Author)), Text: m.Text})
	}
	res := a.Facilitator.Facilitate(ctx, me, in)
	if res.Reply == "" {
		return nil, res.Message
	}
	steps := make([]store.TalkStep, len(res.Steps))
	for i, s := range res.Steps {
		owner := t.Invitee
		if s.Owner == ai.RoleStarter {
			owner = t.Starter
		}
		steps[i] = store.TalkStep{What: s.What, Owner: owner, Due: s.Due}
	}
	r, err := a.DB.Talks().Reply(ctx, t.ID, me, res.Reply, steps, a.now())
	switch {
	case errors.Is(err, store.ErrTalkAgreed):
		return nil, reasons.Msg(reasons.MsgTalkAgreed)
	case err != nil:
		slog.Error("add the facilitator's reply", "err", err)
		return nil, reasons.Msg(reasons.MsgServerError)
	}
	reply := messageOf(t, r)
	return &reply, ""
}

func (a *API) accept(ctx context.Context, in *acceptInput) (*talkOutput, error) {
	me, err := a.person(ctx)
	if err != nil {
		return nil, err
	}
	t, err := a.DB.Talks().Accept(ctx, in.ID, me, in.Body.Rev, a.now())
	if err != nil {
		return nil, writeError(err, "accept next steps")
	}
	return &talkOutput{Status: http.StatusOK, Body: a.view(ctx, t, map[string]TalkParty{})}, nil
}

// view is t with its people's display names, looked up once per name in
// names. A person no longer there shows by their identity name.
func (a *API) view(ctx context.Context, t store.Talk, names map[string]TalkParty) Talk {
	party := func(name string) TalkParty {
		if p, ok := names[name]; ok {
			return p
		}
		p := TalkParty{ID: name, DisplayName: name}
		if got, err := a.People.ByName(ctx, name); err == nil {
			p.DisplayName = got.Shown()
		}
		names[name] = p
		return p
	}
	out := Talk{ID: t.ID, Topic: t.Topic, Starter: party(t.Starter), Invitee: party(t.Invitee), CreatedAt: t.CreatedAt, UpdatedAt: t.UpdatedAt,
		Steps: TalkSteps{Rev: t.StepsRev, Items: make([]TalkStep, len(t.Steps)), AcceptedBy: []string{}}}
	for i, s := range t.Steps {
		out.Steps.Items[i] = TalkStep{What: s.What, Owner: party(s.Owner), Due: s.Due}
	}
	for _, p := range []struct {
		name string
		rev  int64
	}{{t.Starter, t.StarterAccepted}, {t.Invitee, t.InviteeAccepted}} {
		if t.StepsRev > 0 && p.rev == t.StepsRev {
			out.Steps.AcceptedBy = append(out.Steps.AcceptedBy, p.name)
		}
	}
	if !t.AgreedAt.IsZero() {
		out.AgreedAt = &t.AgreedAt
	}
	return out
}

func messageOf(t store.Talk, m store.TalkMessage) TalkMessage {
	return TalkMessage{Seq: m.Seq, Author: m.Author, Role: roleOf(t, m.Author), Text: m.Text, CreatedAt: m.CreatedAt}
}

// roleOf is who author is in t: "" is the facilitator.
func roleOf(t store.Talk, author string) string {
	switch author {
	case "":
		return string(ai.RoleFacilitator)
	case t.Starter:
		return string(ai.RoleStarter)
	}
	return string(ai.RoleInvitee)
}
