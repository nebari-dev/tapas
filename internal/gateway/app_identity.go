package gateway

import (
	"context"
	"net/http"

	"github.com/danielgtaylor/huma/v2"

	"github.com/nebari-dev/javo/internal/appidentity"
	"github.com/nebari-dev/javo/internal/gateway/authn"
	"github.com/nebari-dev/javo/internal/gateway/problem"
	"github.com/nebari-dev/javo/internal/reasons"
)

type appKeysOutput struct {
	Body struct {
		Keys []appidentity.JWK `json:"keys"`
	}
}

// mountAppIdentity serves the key apps check their tools' callers'
// identities with, signed by id; 404 while app tools are off (id nil), as
// in a binary built with the tag local, which offers no app's tools.
func mountAppIdentity(api huma.API, id *appidentity.Identity) {
	huma.Register(api, huma.Operation{
		OperationID: "getAppIdentityKeys", Method: http.MethodGet, Path: appidentity.KeysRoute,
		Summary: "The public key apps check their tools' callers with",
		Description: "A JSON Web Key Set (RFC 7517). Each call of an app's tool carries Authorization: Bearer <JWT>, signed " +
			"with this key (EdDSA), whose aud is the app's own address, sub the caller's id (as X-Tapas-Id), and which lasts " +
			"60 seconds. Public: it proves nothing to anyone else.",
		Tags: []string{"apps"}, Security: authn.NoSession,
		Errors: []int{http.StatusNotFound, http.StatusInternalServerError},
	}, func(ctx context.Context, _ *struct{}) (*appKeysOutput, error) {
		if id == nil {
			return nil, problem.New(http.StatusNotFound, reasons.Msg(reasons.MsgAppToolsOff))
		}
		keys, err := id.PublicKeys(ctx)
		if err != nil {
			return nil, problem.Internal("read the app identity key", err)
		}
		out := &appKeysOutput{}
		out.Body.Keys = keys
		return out, nil
	})
}
