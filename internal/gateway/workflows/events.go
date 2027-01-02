package workflows

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/nebari-dev/javo/internal/gateway/authn"
	"github.com/nebari-dev/javo/internal/gateway/eventhooks"
	"github.com/nebari-dev/javo/internal/gateway/problem"
	"github.com/nebari-dev/javo/internal/model"
	"github.com/nebari-dev/javo/internal/reasons"
	"github.com/nebari-dev/javo/internal/store"
)

// EventOptions is starting installed copies from events at their signed
// web address (workflows.events): off unless Enabled, each copy starting
// at most Limit runs from events.
type EventOptions struct {
	Enabled bool
	Limit   store.EventLimit
}

// EventAddress is an installed copy's event address as its owner sees it.
type EventAddress struct {
	ID        string    `json:"id" doc:"The address's random id; name it to turn on an address that waits"`
	URL       string    `json:"url" doc:"Where events are delivered: POST a JSON object, signed (see the docs)"`
	Approved  bool      `json:"approved" doc:"It takes events. False while it waits for the copy's owner to turn it on in the browser"`
	CreatedAt time.Time `json:"createdAt"`
	// OldSecretsUntil has one time for each secret before the current one
	// that still works.
	OldSecretsUntil []time.Time `json:"oldSecretsUntil,omitempty" doc:"Until when each secret before the current one still works, the last first; absent when none does"`
}

// NewEventAddress is a new address with its secret, shown once.
type NewEventAddress struct {
	EventAddress
	Secret string `json:"secret" doc:"The signing secret, shown once: sign each event with it"`
	Notice string `json:"notice"`
}

type eventAddressOutput struct {
	Body struct {
		Address *EventAddress `json:"address" doc:"The copy's address; null when it has none"`
	}
}

type newEventAddressOutput struct{ Body NewEventAddress }

type eventAddressInput struct {
	Name string `path:"name" maxLength:"63"`
}

type approveEventAddressInput struct {
	Name string `path:"name" maxLength:"63"`
	Body struct {
		ID string `json:"id" maxLength:"64" doc:"The id of the address you saw, so one replaced meanwhile is not turned on"`
	}
}

func (a *API) registerEvents(api huma.API) {
	errs := []int{http.StatusForbidden, http.StatusConflict, http.StatusUnprocessableEntity}
	huma.Register(api, tagged(huma.Operation{
		OperationID: "getJobEventAddress", Method: http.MethodGet, Path: "/api/jobs/{name}/event-address",
		Summary: "Your installed copy's event address, never its secret",
		Errors:  errs,
	}), func(ctx context.Context, in *eventAddressInput) (*eventAddressOutput, error) {
		job, err := a.eventCopy(ctx, in.Name)
		if err != nil {
			return nil, err
		}
		out := &eventAddressOutput{}
		switch h, err := a.DB.Events().Hook(ctx, job.ID); {
		case err == nil:
			v := a.eventAddress(h)
			out.Body.Address = &v
		case !errors.Is(err, store.ErrNotFound):
			return nil, problem.Internal("read the event address", err)
		}
		return out, nil
	})
	huma.Register(api, tagged(huma.Operation{
		OperationID: "setJobEventAddress", Method: http.MethodPost, Path: "/api/jobs/{name}/event-address",
		Summary: "Make your installed copy an event address and secret, or its address a new secret (shown once)",
		Description: "Each event POSTed there, a JSON object signed with the secret, starts a run of the copy with the inputs its " +
			"event trigger names filled from the event's fields. Where the address works already it stays, and its old secret works " +
			"for 24 more hours, as does each one before it until its own 24 hours are over, at most 5 (409 beyond); only you, in the browser, can do that. Made with an API token (an agent's included), a new address " +
			"waits until you turn it on in the browser.",
		Errors: errs,
	}), func(ctx context.Context, in *eventAddressInput) (*newEventAddressOutput, error) {
		job, err := a.eventCopy(ctx, in.Name)
		if err != nil {
			return nil, err
		}
		inBrowser := !authn.ViaToken(ctx)
		h, secret, err := a.DB.Events().SetHook(ctx, authn.Actor(ctx), job.ID, inBrowser, store.KeepOldEventSecret)
		if err != nil {
			return nil, eventStoreError("make the event address", err)
		}
		out := &newEventAddressOutput{}
		out.Body.EventAddress, out.Body.Secret = a.eventAddress(h), secret
		out.Body.Notice = reasons.Msg(reasons.MsgWebhookSecretOnce)
		switch {
		case !inBrowser:
			out.Body.Notice = reasons.Msg(reasons.MsgEventAddressWaiting)
		case len(h.OldSecretsUntil) > 0:
			out.Body.Notice = reasons.Msg(reasons.MsgEventSecretChanged, int(store.KeepOldEventSecret.Hours()))
		}
		return out, nil
	})
	huma.Register(api, tagged(huma.Operation{
		OperationID: "approveJobEventAddress", Method: http.MethodPost, Path: "/api/jobs/{name}/event-address/approve",
		Summary:  "Turn on the event address an API token made for your copy (browser session only)",
		Security: authn.SessionOnly,
		Errors:   errs,
	}), func(ctx context.Context, in *approveEventAddressInput) (*eventAddressOutput, error) {
		if authn.ViaToken(ctx) {
			return nil, problem.New(http.StatusForbidden, reasons.Msg(reasons.MsgEventAddressSessionOnly))
		}
		job, err := a.eventCopy(ctx, in.Name)
		if err != nil {
			return nil, err
		}
		if err := a.DB.Events().ApproveHook(ctx, authn.Actor(ctx), job.ID, in.Body.ID); err != nil {
			return nil, eventStoreError("turn on the event address", err)
		}
		h, err := a.DB.Events().Hook(ctx, job.ID)
		if err != nil {
			return nil, eventStoreError("read the event address", err)
		}
		out := &eventAddressOutput{}
		v := a.eventAddress(h)
		out.Body.Address = &v
		return out, nil
	})
	huma.Register(api, tagged(huma.Operation{
		OperationID: "removeJobEventAddress", Method: http.MethodDelete, Path: "/api/jobs/{name}/event-address",
		Summary:       "Remove your installed copy's event address: it takes no event from then on",
		Description:   "With an API token (an agent's included) only an address that waits; you remove one that works in the browser.",
		DefaultStatus: http.StatusNoContent,
		Errors:        errs,
	}), func(ctx context.Context, in *eventAddressInput) (*struct{}, error) {
		job, err := a.ownEventJob(ctx, in.Name)
		if err != nil {
			return nil, err
		}
		if err := a.DB.Events().RemoveHook(ctx, authn.Actor(ctx), job.ID, !authn.ViaToken(ctx)); err != nil {
			return nil, eventStoreError("remove the event address", err)
		}
		return nil, nil
	})
	huma.Register(api, tagged(huma.Operation{
		OperationID: "endJobEventOldSecrets", Method: http.MethodDelete, Path: "/api/jobs/{name}/event-address/old-secrets",
		Summary:       "End every old secret of your copy's event address at once (browser session only)",
		Description:   "For a secret someone else got hold of: make a new one first, then end the old ones. The address and its current secret stay.",
		DefaultStatus: http.StatusNoContent,
		Security:      authn.SessionOnly,
		Errors:        errs,
	}), func(ctx context.Context, in *eventAddressInput) (*struct{}, error) {
		if authn.ViaToken(ctx) {
			return nil, problem.New(http.StatusForbidden, reasons.Msg(reasons.MsgEventAddressSessionOnly))
		}
		job, err := a.ownEventJob(ctx, in.Name)
		if err != nil {
			return nil, err
		}
		if err := a.DB.Events().EndOldSecrets(ctx, authn.Actor(ctx), job.ID); err != nil {
			return nil, eventStoreError("end the old secrets", err)
		}
		return nil, nil
	})
}

// ownEventJob is the caller's own job name while events are on, for a
// person in the browser, their own API token or their coding agent's; an
// app's or a job's own token is refused (a copy's runs never manage its
// address).
func (a *API) ownEventJob(ctx context.Context, name string) (model.Job, error) {
	if err := a.on(); err != nil {
		return model.Job{}, err
	}
	if !a.Events.Enabled {
		return model.Job{}, problem.New(http.StatusNotFound, reasons.Msg(reasons.MsgWorkflowEventsOff))
	}
	if err := authn.NoAppTokensExceptAgents(ctx); err != nil {
		return model.Job{}, err
	}
	return a.ownJob(ctx, name)
}

// eventCopy is ownEventJob for a copy whose version takes events.
func (a *API) eventCopy(ctx context.Context, name string) (model.Job, error) {
	job, err := a.ownEventJob(ctx, name)
	switch {
	case err != nil:
		return model.Job{}, err
	case job.Installed == nil:
		return model.Job{}, problem.New(http.StatusConflict, reasons.Msg(reasons.MsgJobNotInstalled))
	case !job.Installed.OnEvent:
		return model.Job{}, problem.New(http.StatusUnprocessableEntity, reasons.Msg(reasons.MsgWorkflowNoEventTrigger))
	}
	return job, nil
}

// eventAddress is h as its owner sees it: absolute when the platform knows
// its UI host, else the path alone.
func (a *API) eventAddress(h store.EventHook) EventAddress {
	u := url.URL{Path: eventhooks.Path(h.ID)}
	if a.URLs.UIHost != "" {
		u.Scheme, u.Host = a.URLs.URLScheme(), a.URLs.UIHost
	}
	return EventAddress{ID: h.ID, URL: u.String(), Approved: h.Approved, CreatedAt: h.CreatedAt, OldSecretsUntil: h.OldSecretsUntil}
}

func eventStoreError(what string, err error) error {
	if errors.Is(err, store.ErrNotFound) {
		return problem.New(http.StatusNotFound, reasons.Msg(reasons.MsgEventAddressNone))
	}
	if errors.Is(err, store.ErrHookLive) {
		return problem.New(http.StatusForbidden, reasons.Msg(reasons.MsgEventAddressLive))
	}
	if errors.Is(err, store.ErrOldSecrets) {
		return problem.New(http.StatusConflict, reasons.Msg(reasons.MsgEventOldSecrets, store.MaxOldEventSecrets))
	}
	return problem.Internal(what, err)
}
