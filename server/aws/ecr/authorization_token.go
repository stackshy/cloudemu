package ecr

import (
	"encoding/base64"
	"net/http"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server"
	"github.com/stackshy/cloudemu/v2/server/authctx"
	"github.com/stackshy/cloudemu/v2/server/wire"
	crdriver "github.com/stackshy/cloudemu/v2/services/containerregistry/driver"
)

const (
	// AuthBasic is the scheme of the registry v2 routes: HTTP Basic with the
	// user TokenUser and a password GetAuthorizationToken issued.
	AuthBasic server.AuthScheme = "ecr-basic"
	// TokenUser is the user name of every ECR registry login.
	TokenUser = "AWS"
)

// getAuthorizationToken returns a docker login credential of the caller:
// base64("AWS:<password>"), its expiry and the registry endpoint.
func (h *Handler) getAuthorizationToken(w http.ResponseWriter, r *http.Request) {
	creds, ok := h.registry.(crdriver.RegistryCredentials)
	if !ok {
		writeErr(w, cerrors.NewReason(cerrors.InvalidArgument, "ServerException", "authorization token not supported"))
		return
	}

	token, err := creds.GetAuthorizationToken(r.Context(), tokenHolder(r))
	if err != nil {
		writeErr(w, err)
		return
	}

	wire.WriteJSON(w, map[string]any{
		"authorizationData": []map[string]any{{
			"authorizationToken": base64.StdEncoding.EncodeToString([]byte(TokenUser + ":" + token.Password)),
			"proxyEndpoint":      token.ProxyEndpoint,
			"expiresAt":          token.ExpiresAt.Unix(),
		}},
	})
}

// tokenHolder is the caller of r. Without --enforce-auth nobody signs in, and the
// token acts as no one.
func tokenHolder(r *http.Request) *crdriver.TokenHolder {
	p, _ := authctx.PrincipalFrom(r.Context())

	return &crdriver.TokenHolder{
		ARN: p.ARN, UserID: p.UserID, PolicyEntity: p.UserName, AccessKeyID: p.AccessKeyID, SessionKind: p.Session,
	}
}
