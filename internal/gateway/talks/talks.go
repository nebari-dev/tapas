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
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/danielgtaylor/huma/v2"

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

// API serves the talks routes.
type API struct {
	DB     *store.Store
	People People
	// On is talks.enabled; off, every route answers 404.
	On bool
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
}

// TalkMessage is one message of a talk.
type TalkMessage struct {
	Seq       int64     `json:"seq" doc:"The message's place in the talk, from 1"`
	Author    string    `json:"author" doc:"The identity name of the person who wrote it"`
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

type messageOutput struct {
	Status int
	Body   TalkMessage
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
		Summary: "Add your message to a talk", Tags: tags, Security: authn.SessionOnly, Errors: append(errs, http.StatusUnprocessableEntity),
	}, a.post)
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
		out.Body.Messages[i] = messageOf(m)
	}
	return out, nil
}

func (a *API) post(ctx context.Context, in *postInput) (*messageOutput, error) {
	me, err := a.person(ctx)
	if err != nil {
		return nil, err
	}
	text := strings.TrimSpace(model.PrintableText(in.Body.Text))
	if text == "" || utf8.RuneCountInString(text) > maxMessageRunes {
		return nil, problem.FieldError("text", reasons.MsgInvalidRequest)
	}
	m, err := a.DB.Talks().Post(ctx, in.ID, me, text, a.now())
	if errors.Is(err, store.ErrNotFound) {
		return nil, notFound()
	}
	if err != nil {
		return nil, problem.Internal("add a talk message", err)
	}
	return &messageOutput{Status: http.StatusCreated, Body: messageOf(m)}, nil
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
	return Talk{ID: t.ID, Topic: t.Topic, Starter: party(t.Starter), Invitee: party(t.Invitee), CreatedAt: t.CreatedAt, UpdatedAt: t.UpdatedAt}
}

func messageOf(m store.TalkMessage) TalkMessage {
	return TalkMessage{Seq: m.Seq, Author: m.Author, Text: m.Text, CreatedAt: m.CreatedAt}
}
