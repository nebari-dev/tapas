package audit

import (
	"context"
	"errors"
	"net/http"

	"github.com/nebari-dev/javo/internal/gateway/authn"
	"github.com/nebari-dev/javo/internal/gateway/problem"
	"github.com/nebari-dev/javo/internal/reasons"
)

// The values of AuditAccess.Reason.
const (
	accessAdmin            = "admin"
	accessAdmitted         = "admitted"
	accessNotAdmitted      = "not_admitted"
	accessSignInAgain      = "sign_in_again"
	accessRouteUnavailable = "route_unavailable"
)

// AuditAccess is whether Admin shows the Audit tab to the caller, and why.
type AuditAccess struct {
	Show   bool   `json:"show" doc:"Admin shows the Audit tab to the caller"`
	Reason string `json:"reason" enum:"admin,admitted,not_admitted,sign_in_again,route_unavailable" doc:"admin: the caller is a platform admin. admitted: the audit route admits them. not_admitted: it does not, or it is never asked for them. sign_in_again: they must sign in again before it can be asked. route_unavailable: it could not be asked, or did not answer"`
}

type accessOutput struct{ Body AuditAccess }

// access answers whether the caller is shown the Audit tab. With the page
// on that is always an answer, never a refusal.
func (a *API) access(ctx context.Context, _ *struct{}) (*accessOutput, error) {
	if !a.Enabled {
		return nil, problem.New(http.StatusNotFound, reasons.Msg(reasons.MsgAuditPageOff))
	}
	reason := a.accessReason(ctx)
	return &accessOutput{Body: AuditAccess{Show: reason == accessAdmin || reason == accessAdmitted, Reason: reason}}, nil
}

// accessReason asks the audit route only about a browser session's person
// who is no admin. A check that failed is logged as a failed read is, and
// not counted: it is no read.
func (a *API) accessReason(ctx context.Context) string {
	if a.admin(ctx) {
		return accessAdmin
	}
	if a.Platform == nil || authn.ViaToken(ctx) {
		return accessNotAdmitted
	}
	admitted, err := a.Platform.Admitted(ctx)
	switch {
	case err == nil && admitted:
		return accessAdmitted
	case err == nil, errors.Is(err, authn.ErrNoSession):
		return accessNotAdmitted
	case left(ctx):
		return accessRouteUnavailable // nobody reads it
	}
	s, cause := stopOf(err)
	s.log(cause)
	switch s {
	case stopForbidden:
		return accessNotAdmitted
	case stopSignIn:
		return accessSignInAgain
	}
	return accessRouteUnavailable
}
