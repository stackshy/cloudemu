package aws

import (
	"bytes"
	"crypto/subtle"
	"io"
	"net/http"
	"strings"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server"
	"github.com/stackshy/cloudemu/v2/server/authctx"
	stssrv "github.com/stackshy/cloudemu/v2/server/aws/sts"
	"github.com/stackshy/cloudemu/v2/server/wire/awsauthz"
	"github.com/stackshy/cloudemu/v2/server/wire/awsjson"
	"github.com/stackshy/cloudemu/v2/server/wire/awsquery"
	"github.com/stackshy/cloudemu/v2/server/wire/sigv4"
	iamdriver "github.com/stackshy/cloudemu/v2/services/iam/driver"
)

// tempCredentialPrefix marks STS-issued temporary access keys (ASIA). Their
// secret is minted by STS, which, when EnforceAuth is on, records it in the
// session store so the signature made with it can be SigV4-verified here like
// a long-term AKIA key, and a forged ASIA credential (unknown/wrong secret)
// is rejected.
const tempCredentialPrefix = "ASIA"

// securityTokenParam carries an STS session token, as a header or, on a
// presigned URL, a query parameter.
const securityTokenParam = "X-Amz-Security-Token" //nolint:gosec // a header name, not a credential

// sigV4Scheme starts the Authorization header of a signed request.
const sigV4Scheme = "AWS4-"

// gateConfig is what the auth gate needs from the server it guards.
type gateConfig struct {
	iam      iamdriver.IAM
	scope    awsauthz.Scope
	sessions *stssrv.SessionStore
	clock    config.Clock
	// resolve is the dispatcher's route lookup. The public exemption and the
	// authorization plan are bound to the handler it returns.
	resolve func(*http.Request) (*http.Request, *server.Route, server.Handler)
	// jsonRPC holds the handlers whose operation is named by X-Amz-Target
	// (see jsonRPCServiceByTarget). The header is never read for any other
	// handler, so a forged one cannot steer the authorized action.
	jsonRPC map[server.Handler]bool
	// authnOnly holds the handlers IAM does not govern (the Kubernetes data
	// plane, which has its own RBAC). Signed requests to them are only
	// authenticated.
	authnOnly map[server.Handler]bool
}

// newAuthGate builds the SigV4 pre-dispatch hook. It buffers and restores the
// request body (handlers read it), finds the handler
// dispatch will pick, lets that handler's public (noAuth) operations through,
// resolves the caller's secret via the IAM access-key resolver (long-term
// AKIA keys) or the STS session store (temporary ASIA credentials), verifies
// the signature, and then authorizes the request against the caller's IAM
// policies. It either attaches the principal to the request context
// (proceed) or writes the refusal with the codec of the route (stop).
func newAuthGate(g *gateConfig) func(http.ResponseWriter, *http.Request) (*http.Request, bool) {
	resolver, _ := g.iam.(iamdriver.AccessKeyResolver)

	return func(w http.ResponseWriter, r *http.Request) (*http.Request, bool) {
		body := drainBody(r)
		restore := func() { r.Body = io.NopCloser(bytes.NewReader(body)) }

		restore()

		probe, route, h, parsed := probeRoute(r, body, g.resolve)

		if parsed && route != nil && route.Public != nil && route.Public(probe) {
			return r, true
		}

		refuse := func(err error) (*http.Request, bool) {
			codecFor(route).WriteError(w, probe, err)
			return r, false
		}

		// A signature that names no key is left to Verify, which says what it lacks.
		akid := sigv4.AccessKeyID(r)
		if akid == "" && !strings.HasPrefix(r.Header.Get("Authorization"), sigV4Scheme) {
			return refuse(sigv4.ErrMissingToken())
		}

		// Temporary STS credentials are verified against the secret STS recorded
		// when it minted them (resolved from the session store), so a forged ASIA
		// credential and an expired session are both rejected. The session is
		// then authorized as its owner: a role session strictly against the
		// role's policies, a GetSessionToken session as the user that minted it.
		var (
			principal authctx.Principal
			kind      stssrv.SessionKind
			err       error
		)

		if strings.HasPrefix(akid, tempCredentialPrefix) {
			principal, kind, err = verifyTempCredential(r, body, akid, g.scope.AccountID, g.sessions, g.clock)
		} else {
			principal, err = sigv4.Verify(r, body, resolverLookup(r, resolver), g.clock)
		}

		restore()

		if err != nil {
			return refuse(err)
		}

		out, denied := g.authorize(r, h, g.resolvePlan(probe, h, parsed), &principal, kind)
		if denied != "" {
			return refuse(cerrors.NewReason(cerrors.PermissionDenied, sigv4.ReasonAccessDenied, denied))
		}

		return out, true
	}
}

// codecFor returns the codec of route, or for a request no route claims the one
// of the RPC protocol it is written in. A service cloudemu does not have still
// refuses an unsigned caller before it says so.
func codecFor(route *server.Route) server.Codec {
	if route != nil && route.Codec != nil {
		return route.Codec
	}

	return server.PickCodec(func(r *http.Request) server.Codec {
		if r.Header.Get("X-Amz-Target") != "" {
			return awsjson.RPC(awsjson.Errors())
		}

		return awsquery.Query("", awsquery.QueryErrors())
	})
}

// verifyTempCredential authenticates an STS temporary (ASIA) credential. It
// resolves the secret STS recorded for the presented access key id, rejects an
// unknown key or one sent without its session token (InvalidClientTokenId) or an
// expired session (ExpiredToken), then
// SigV4-verifies the signature against that secret. When no session store is
// wired the credential is unverifiable, so it fails closed. The principal is
// the session's owner (see stssrv.SessionOwner), and kind is the
// kind of session.
func verifyTempCredential(
	r *http.Request, body []byte, akid, accountID string, sessions *stssrv.SessionStore, clock config.Clock,
) (principal authctx.Principal, kind stssrv.SessionKind, err error) {
	if sessions == nil {
		return authctx.Principal{}, stssrv.KindNone, sigv4.ErrUnknownKey()
	}

	sess, ok := sessions.Lookup(akid)
	if !ok || !sessionTokenMatches(r, sess.SessionToken) {
		return authctx.Principal{}, stssrv.KindNone, sigv4.ErrUnknownKey()
	}

	if clock.Now().UTC().After(sess.Expiration) {
		return authctx.Principal{}, stssrv.KindNone, sigv4.ErrExpiredToken()
	}

	lookup := func(id string) (string, authctx.Principal, bool) {
		return sess.SecretAccessKey, authctx.Principal{
			AccessKeyID: id,
			AccountID:   accountID,
			UserName:    sess.Owner.PolicyEntity,
			ARN:         sess.Owner.ARN,
			UserID:      sess.Owner.UserID,
		}, true
	}

	principal, err = sigv4.Verify(r, body, lookup, clock)

	return principal, sess.Owner.Kind, err
}

// sessionTokenMatches reports whether the request carries the session token
// STS issued with the credential, in the X-Amz-Security-Token header or, for a
// presigned URL, the query string. Real STS rejects a temporary key id presented
// without its token.
func sessionTokenMatches(r *http.Request, want string) bool {
	got := r.Header.Get(securityTokenParam)
	if got == "" {
		got = r.URL.Query().Get(securityTokenParam)
	}

	return got != "" && subtle.ConstantTimeCompare([]byte(got), []byte(want)) == 1
}

// resolverLookup adapts the IAM access-key resolver to sigv4.LookupFunc,
// threading the request context. It reports ok=false when no resolver is wired
// or the key is unknown, so an unresolved key becomes InvalidClientTokenId.
func resolverLookup(r *http.Request, resolver iamdriver.AccessKeyResolver) sigv4.LookupFunc {
	return func(id string) (string, authctx.Principal, bool) {
		if resolver == nil {
			return "", authctx.Principal{}, false
		}

		info, ok := resolver.AccessKeyByID(r.Context(), id)
		if !ok {
			return "", authctx.Principal{}, false
		}

		return info.SecretAccessKey, authctx.Principal{
			AccessKeyID: info.AccessKeyID,
			UserName:    info.UserName,
			ARN:         info.UserARN,
			AccountID:   info.AccountID,
			UserID:      info.UserID,
		}, true
	}
}

// drainBody reads and closes the request body, returning its bytes. A nil body
// yields an empty slice.
func drainBody(r *http.Request) []byte {
	if r.Body == nil {
		return nil
	}

	body, _ := io.ReadAll(r.Body)
	_ = r.Body.Close()

	return body
}

func withPrincipal(r *http.Request, p authctx.Principal) *http.Request {
	return r.WithContext(authctx.WithPrincipal(r.Context(), p))
}
