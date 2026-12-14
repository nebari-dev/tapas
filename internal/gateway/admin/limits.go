package admin

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/url"

	"github.com/danielgtaylor/huma/v2"

	"github.com/nebari-dev/javo/internal/ai/packapi"
	"github.com/nebari-dev/javo/internal/ai/provider"
	"github.com/nebari-dev/javo/internal/gateway/authn"
	"github.com/nebari-dev/javo/internal/gateway/problem"
	"github.com/nebari-dev/javo/internal/reasons"
)

// LimitsPack is the pack's limits admin API, called with the signed-in
// admin's own token (spec T15, D16): method and path are packapi.Forward's,
// and the answer is the pack's status and body.
type LimitsPack interface {
	Forward(ctx context.Context, method, path string, query url.Values, body []byte) (status int, answer []byte, err error)
}

// limitsBodyBytes caps a PUT body; one limit entry is a few hundred bytes.
const limitsBodyBytes = 4 << 10

// A limit is a decimal string in US dollars, or null for "no limit"; the
// pack checks it (Tapas stores no limit and adds no check of its own).
const limitDoc = `A decimal amount in US dollars, such as "10" or "10.50", or null for an entry that says no limit`

// LimitDefault is the default limit.
type LimitDefault struct {
	Limit *string `json:"limit" required:"true" nullable:"true" maxLength:"64" doc:"A decimal amount in US dollars, or null for no limit"`
}

// LimitGroup is one group's limit.
type LimitGroup struct {
	Group string  `json:"group" doc:"The group, in the form the pack stores it, such as /org/team-a"`
	Limit *string `json:"limit" required:"true" nullable:"true" maxLength:"64" doc:"A decimal amount in US dollars, or null for no limit"`
}

// LimitPerson is one person's limit in the list.
type LimitPerson struct {
	Subject  string  `json:"subject" doc:"The person's subject (sub) at the identity provider"`
	Username string  `json:"username" doc:"Their username as the pack last saw it, else the name stored with the limit; may be empty"`
	Limit    *string `json:"limit" required:"true" nullable:"true" maxLength:"64" doc:"A decimal amount in US dollars, or null for no limit"`
}

// LimitPersonEntry is one person's limit as stored.
type LimitPersonEntry struct {
	Subject string  `json:"subject" doc:"The person's subject (sub) at the identity provider"`
	Name    string  `json:"name" doc:"The name stored with the limit, for display only"`
	Limit   *string `json:"limit" required:"true" nullable:"true" maxLength:"64" doc:"A decimal amount in US dollars, or null for no limit"`
}

// Limits is every limit stored in the pack.
type Limits struct {
	Default *LimitDefault `json:"default,omitempty" doc:"Left out when no default is stored"`
	Groups  []LimitGroup  `json:"groups" doc:"Sorted by group"`
	People  []LimitPerson `json:"people" doc:"Sorted by subject"`
}

type limitsOutput struct{ Body Limits }
type limitDefaultOutput struct{ Body LimitDefault }
type limitGroupOutput struct{ Body LimitGroup }
type limitPersonOutput struct{ Body LimitPersonEntry }

type putLimitDefaultInput struct {
	Body struct {
		Limit *string `json:"limit" required:"true" nullable:"true" maxLength:"64" doc:"A decimal amount in US dollars, such as \"10\" or \"10.50\", or null for an entry that says no limit"`
	}
}

type putLimitGroupInput struct {
	Body struct {
		Group string  `json:"group" minLength:"1" maxLength:"512" doc:"The group, as the identity provider names it, such as /org/team-a"`
		Limit *string `json:"limit" required:"true" nullable:"true" maxLength:"64" doc:"A decimal amount in US dollars, such as \"10\" or \"10.50\", or null for an entry that says no limit"`
	}
}

type putLimitPersonInput struct {
	Body struct {
		Subject string  `json:"subject" minLength:"1" maxLength:"512" doc:"The person's subject (sub) at the identity provider"`
		Limit   *string `json:"limit" required:"true" nullable:"true" maxLength:"64" doc:"A decimal amount in US dollars, such as \"10\" or \"10.50\", or null for an entry that says no limit"`
		Name    string  `json:"name,omitempty" maxLength:"512" doc:"Their username, for display only"`
	}
}

type deleteLimitGroupInput struct {
	Group string `query:"group" required:"true" minLength:"1" maxLength:"512" doc:"The group whose limit to remove"`
}

type deleteLimitPersonInput struct {
	Subject string `query:"subject" required:"true" minLength:"1" maxLength:"512" doc:"The subject whose limit to remove"`
}

func (a *API) registerLimits(api huma.API) {
	const route = authn.AILimitsAdminRoute
	const note = " Changed in the LLM serving pack with your own sign-in: the pack decides, and its refusal comes back with its status. Needs a browser session, and AI running as each person."
	// The pack's refusals come back with their status (forwardLimits): 400,
	// 403 (RegisterAdmin lists it), 404, and its 5xx; any other is 503.
	errs := []int{http.StatusBadRequest, http.StatusNotFound, http.StatusInternalServerError, http.StatusServiceUnavailable}

	authn.RegisterAdmin(api, a.Roles, huma.Operation{
		OperationID: "adminListAILimits", Method: http.MethodGet, Path: route,
		Summary: "AI spending limits (platform admins)", Security: authn.SessionOnly,
		Description: "Every limit stored in the LLM serving pack: the default, each group's and each person's." + note,
		Errors:      errs,
	}, func(ctx context.Context, _ *struct{}) (*limitsOutput, error) {
		out := &limitsOutput{}
		return out, a.forwardLimits(ctx, http.MethodGet, packapi.PathLimits, nil, nil, &out.Body)
	})

	authn.RegisterAdmin(api, a.Roles, huma.Operation{
		OperationID: "adminSetAILimitDefault", Method: http.MethodPut, Path: route + "/default",
		Summary: "Set the default AI spending limit (platform admins)", Security: authn.SessionOnly,
		Description: "The limit of everyone with no limit of their own or of a group. " + limitDoc + "." + note,
		Errors:      errs, MaxBodyBytes: limitsBodyBytes,
	}, func(ctx context.Context, in *putLimitDefaultInput) (*limitDefaultOutput, error) {
		out := &limitDefaultOutput{}
		return out, a.forwardLimits(ctx, http.MethodPut, packapi.PathDefault, nil, LimitDefault{Limit: in.Body.Limit}, &out.Body)
	})

	authn.RegisterAdmin(api, a.Roles, huma.Operation{
		OperationID: "adminDeleteAILimitDefault", Method: http.MethodDelete, Path: route + "/default",
		Summary: "Remove the default AI spending limit (platform admins)", Security: authn.SessionOnly,
		Description: "Answers 204 whether or not one was stored." + note, DefaultStatus: http.StatusNoContent,
		Errors: errs,
	}, func(ctx context.Context, _ *struct{}) (*struct{}, error) {
		return nil, a.forwardLimits(ctx, http.MethodDelete, packapi.PathDefault, nil, nil, nil)
	})

	authn.RegisterAdmin(api, a.Roles, huma.Operation{
		OperationID: "adminSetAILimitGroup", Method: http.MethodPut, Path: route + "/groups",
		Summary: "Set a group's AI spending limit (platform admins)", Security: authn.SessionOnly,
		Description: "A person in several groups gets the highest of their groups' limits. " + limitDoc + "." + note,
		Errors:      errs, MaxBodyBytes: limitsBodyBytes,
	}, func(ctx context.Context, in *putLimitGroupInput) (*limitGroupOutput, error) {
		out := &limitGroupOutput{}
		return out, a.forwardLimits(ctx, http.MethodPut, packapi.PathGroups, nil, LimitGroup{Group: in.Body.Group, Limit: in.Body.Limit}, &out.Body)
	})

	authn.RegisterAdmin(api, a.Roles, huma.Operation{
		OperationID: "adminDeleteAILimitGroup", Method: http.MethodDelete, Path: route + "/groups",
		Summary: "Remove a group's AI spending limit (platform admins)", Security: authn.SessionOnly,
		Description:   "The group is a query value, so a group path such as /org/team-a needs no escaping of its own. Answers 204 whether or not one was stored." + note,
		DefaultStatus: http.StatusNoContent, Errors: errs,
	}, func(ctx context.Context, in *deleteLimitGroupInput) (*struct{}, error) {
		return nil, a.forwardLimits(ctx, http.MethodDelete, packapi.PathGroups, url.Values{"group": {in.Group}}, nil, nil)
	})

	authn.RegisterAdmin(api, a.Roles, huma.Operation{
		OperationID: "adminSetAILimitPerson", Method: http.MethodPut, Path: route + "/people",
		Summary: "Set a person's AI spending limit (platform admins)", Security: authn.SessionOnly,
		Description: "A person's own limit wins over their groups' and the default. " + limitDoc + "." + note,
		Errors:      errs, MaxBodyBytes: limitsBodyBytes,
	}, func(ctx context.Context, in *putLimitPersonInput) (*limitPersonOutput, error) {
		body := struct {
			Subject string  `json:"subject"`
			Limit   *string `json:"limit"`
			Name    string  `json:"name,omitempty"`
		}{in.Body.Subject, in.Body.Limit, in.Body.Name}
		out := &limitPersonOutput{}
		return out, a.forwardLimits(ctx, http.MethodPut, packapi.PathPeople, nil, body, &out.Body)
	})

	authn.RegisterAdmin(api, a.Roles, huma.Operation{
		OperationID: "adminDeleteAILimitPerson", Method: http.MethodDelete, Path: route + "/people",
		Summary: "Remove a person's AI spending limit (platform admins)", Security: authn.SessionOnly,
		Description:   "The subject is a query value. Answers 204 whether or not one was stored." + note,
		DefaultStatus: http.StatusNoContent, Errors: errs,
	}, func(ctx context.Context, in *deleteLimitPersonInput) (*struct{}, error) {
		return nil, a.forwardLimits(ctx, http.MethodDelete, packapi.PathPeople, url.Values{"subject": {in.Subject}}, nil, nil)
	})
}

// forwardLimits sends method path with query and body (JSON, when not nil)
// to the pack with the admin's own token and decodes a 2xx answer into out
// (when not nil). A refusal by the pack is a problem with its status, but a
// 401 (the pack refused Tapas's token, not the admin's session, which a 401
// would end) is 503.
func (a *API) forwardLimits(ctx context.Context, method, path string, query url.Values, body, out any) error {
	if authn.ViaToken(ctx) {
		return problem.New(http.StatusForbidden, reasons.Msg(reasons.MsgAILimitsSessionOnly))
	}
	if a.Limits == nil {
		return problem.New(http.StatusNotFound, reasons.Msg(reasons.MsgAILimitsPersonModeOnly))
	}
	var raw []byte
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return problem.Internal("encode limit", err)
		}
		raw = b
	}
	status, answer, err := a.Limits.Forward(ctx, method, path, query, raw)
	switch {
	case errors.Is(err, authn.ErrNoSession):
		return problem.New(http.StatusForbidden, reasons.Msg(reasons.MsgAILimitsSessionOnly))
	case errors.Is(err, provider.ErrAccessBlocked):
		return problem.New(http.StatusForbidden, reasons.Msg(reasons.MsgAIAccessBlocked))
	case errors.Is(err, provider.ErrAccessOff):
		return problem.New(http.StatusForbidden, reasons.Msg(reasons.MsgAIAccessOff))
	case err != nil:
		// The error carries no token (packapi, the broker).
		slog.WarnContext(ctx, "ai.limits_unavailable", "user", authn.User(ctx).ID, "err", err)
		return problem.New(http.StatusServiceUnavailable, reasons.Msg(reasons.MsgAILimitsUnavailable))
	}
	switch {
	case status/100 == 2:
		if out != nil && json.Unmarshal(answer, out) != nil {
			slog.WarnContext(ctx, "ai.limits_unavailable", "user", authn.User(ctx).ID, "err", "the pack's answer is not a limit", "status", status)
			return problem.New(http.StatusServiceUnavailable, reasons.Msg(reasons.MsgAILimitsUnavailable))
		}
		return nil
	case status == http.StatusBadRequest:
		return problem.New(status, reasons.Msg(reasons.MsgAILimitsInvalid))
	case status == http.StatusForbidden:
		return problem.New(status, reasons.Msg(reasons.MsgAILimitsForbidden))
	case status == http.StatusNotFound:
		return problem.New(status, reasons.Msg(reasons.MsgAILimitsOff))
	}
	// The pack's status is the cause (a 401 when it has no trustedClients
	// entry for Tapas, say); never its body or a token.
	slog.WarnContext(ctx, "ai.limits_unavailable", "user", authn.User(ctx).ID, "status", status)
	if status == http.StatusUnauthorized || status < 400 || status > 599 {
		// A redirect or an odd status is no answer about limits either.
		status = http.StatusServiceUnavailable
	}
	return problem.New(status, reasons.Msg(reasons.MsgAILimitsUnavailable))
}
