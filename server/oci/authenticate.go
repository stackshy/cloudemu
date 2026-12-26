package oci

import (
	"bytes"
	"crypto/subtle"
	"io"
	"net/http"
	"slices"
	"strings"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/oci/objectstorage"
	"github.com/stackshy/cloudemu/v2/server/wire/ocirest"
	iamdriver "github.com/stackshy/cloudemu/v2/services/iam/driver"
)

// notAuthenticatedMsg is OCI's 401 message for a missing or bad signature.
const notAuthenticatedMsg = "The required information to complete authentication was not provided or was incorrect."

// newAuthGate is the OCI adapter of the authenticate stage. Under
// --enforce-auth a request needs an OCI request signature made with an API key
// a user holds, or the admin token as a bearer token. Anything else gets OCI's
// 401 NotAuthenticated. A pre-authenticated request URL needs neither: its
// token is the credential. An object read without credentials goes on marked
// anonymous, for a public bucket to serve.
func newAuthGate(
	keys iamdriver.OCIAPIKeys, adminToken string, clock config.Clock,
) func(http.ResponseWriter, *http.Request) (*http.Request, bool) {
	return func(w http.ResponseWriter, r *http.Request) (*http.Request, bool) {
		if adminToken != "" && subtle.ConstantTimeCompare([]byte(bearerToken(r)), []byte(adminToken)) == 1 {
			return r, true
		}

		if objectstorage.IsPARRedemption(r.URL.Path) {
			return r, true
		}

		if r.Header.Get("Authorization") == "" && objectstorage.IsAnonymousRead(r) {
			return objectstorage.Anonymous(r), true
		}

		if !signedByKnownKey(r, keys, clock) {
			ocirest.OCI.WriteError(w, r, cerrors.New(cerrors.Unauthenticated, notAuthenticatedMsg))
			return r, false
		}

		return r, true
	}
}

// signedByKnownKey reports whether r carries a valid signature by a key a user
// holds. It buffers and restores the body when the signature covers its hash.
func signedByKnownKey(r *http.Request, keys iamdriver.OCIAPIKeys, clock config.Clock) bool {
	sig, err := ocirest.ParseSignature(r)
	if err != nil || clock == nil {
		return false
	}

	pub, ok := keys.SigningKey(r.Context(), sig.KeyID)
	if !ok {
		return false
	}

	var body []byte

	if slices.Contains(sig.Headers, "x-content-sha256") && r.Body != nil {
		if body, err = io.ReadAll(r.Body); err != nil {
			return false
		}

		_ = r.Body.Close()
		r.Body = io.NopCloser(bytes.NewReader(body))
	}

	return sig.Verify(r, body, pub, clock.Now()) == nil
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
