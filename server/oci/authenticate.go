package oci

import (
	"bytes"
	"context"
	"crypto/subtle"
	"io"
	"net/http"
	"slices"
	"strings"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server"
	"github.com/stackshy/cloudemu/v2/server/authctx"
	"github.com/stackshy/cloudemu/v2/server/oci/objectstorage"
	"github.com/stackshy/cloudemu/v2/server/wire/ocirest"
	iamdriver "github.com/stackshy/cloudemu/v2/services/iam/driver"
)

// notAuthenticatedMsg is OCI's 401 message for a missing or bad signature.
const notAuthenticatedMsg = "The required information to complete authentication was not provided or was incorrect."

// signatureAuthenticator checks OCI request signatures. Under --enforce-auth a
// request needs a signature made with an API key a user holds, or the admin
// token as a bearer token. Anything else gets OCI's 401 NotAuthenticated. A
// pre-authenticated request URL needs neither: its token is the credential. An
// object read without credentials goes on marked anonymous, for a public bucket
// to serve.
type signatureAuthenticator struct {
	keys       iamdriver.OCIAPIKeys
	adminToken string
	clock      config.Clock
}

func newSignatureAuthenticator(keys iamdriver.OCIAPIKeys, adminToken string, clock config.Clock) signatureAuthenticator {
	return signatureAuthenticator{keys: keys, adminToken: adminToken, clock: clock}
}

// Scope implements server.Authenticator. The object handler checks the limits
// of a pre-authenticated request with the object at hand.
func (signatureAuthenticator) Scope(*http.Request, *server.Call) error { return nil }

// Authenticate implements server.Authenticator.
func (a signatureAuthenticator) Authenticate(r *http.Request, _ *server.Call) (context.Context, error) {
	ctx := r.Context()

	if a.adminToken != "" && subtle.ConstantTimeCompare([]byte(bearerToken(r)), []byte(a.adminToken)) == 1 {
		return authctx.WithCaller(ctx, authctx.Caller{Cloud: cloudName, Kind: authctx.KindUser}), nil
	}

	if objectstorage.IsPARRedemption(r.URL.Path) {
		return ctx, nil
	}

	if r.Header.Get("Authorization") == "" && objectstorage.IsAnonymousRead(r) {
		return authctx.WithCaller(objectstorage.Anonymous(r).Context(),
			authctx.Caller{Cloud: cloudName, Kind: authctx.KindAnonymous}), nil
	}

	keyID, ok := signedByKnownKey(r, a.keys, a.clock)
	if !ok {
		return nil, cerrors.New(cerrors.Unauthenticated, notAuthenticatedMsg)
	}

	return authctx.WithCaller(ctx, callerOf(keyID)), nil
}

// callerOf is the user a key id names. A key id is
// "<tenancy OCID>/<user OCID>/<fingerprint>".
func callerOf(keyID string) authctx.Caller {
	user := keyID
	if parts := strings.Split(keyID, "/"); len(parts) > 1 {
		user = parts[1]
	}

	return authctx.Caller{Cloud: cloudName, Kind: authctx.KindUser, ID: user, AccessKey: keyID, Display: user}
}

// signedByKnownKey returns the id of the key r is signed with, and whether the
// signature is valid and a user holds the key. It buffers and restores the body when the signature covers its hash.
func signedByKnownKey(r *http.Request, keys iamdriver.OCIAPIKeys, clock config.Clock) (keyID string, ok bool) {
	sig, err := ocirest.ParseSignature(r)
	if err != nil || clock == nil {
		return "", false
	}

	pub, ok := keys.SigningKey(r.Context(), sig.KeyID)
	if !ok {
		return "", false
	}

	var body []byte

	if slices.Contains(sig.Headers, "x-content-sha256") && r.Body != nil {
		if body, err = io.ReadAll(r.Body); err != nil {
			return "", false
		}

		_ = r.Body.Close()
		r.Body = io.NopCloser(bytes.NewReader(body))
	}

	return sig.KeyID, sig.Verify(r, body, pub, clock.Now()) == nil
}

// bearerToken returns the token of an "Authorization: Bearer <token>" header.
func bearerToken(r *http.Request) string {
	const prefix = "bearer "

	h := r.Header.Get("Authorization")
	if len(h) < len(prefix) || !strings.EqualFold(h[:len(prefix)], prefix) {
		return ""
	}

	return strings.TrimSpace(h[len(prefix):])
}
