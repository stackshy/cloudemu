package aws

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/url"
	"strings"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server"
	"github.com/stackshy/cloudemu/v2/server/authctx"
	"github.com/stackshy/cloudemu/v2/server/aws/s3"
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

// sigV4Authenticator checks SigV4 signatures. It resolves the caller's secret
// via the IAM access-key resolver (long-term AKIA keys) or the STS session
// store (temporary ASIA credentials).
type sigV4Authenticator struct {
	keys      iamdriver.AccessKeyResolver
	accountID string
	sessions  iamdriver.Sessions
	clock     config.Clock
}

func newSigV4Authenticator(d *Drivers, iam iamdriver.IAM) sigV4Authenticator {
	keys, _ := iam.(iamdriver.AccessKeyResolver)

	return sigV4Authenticator{keys: keys, accountID: serverScope(d).AccountID, sessions: d.STS, clock: d.Clock}
}

// Scope implements server.Authenticator. The expiry of a presigned URL is part
// of its signature, so Authenticate checks it.
func (sigV4Authenticator) Scope(*http.Request, *server.Call) error { return nil }

// Authenticate implements server.Authenticator.
func (a sigV4Authenticator) Authenticate(r *http.Request, c *server.Call) (context.Context, error) {
	// The policy of a browser upload is a permission S3 checks, so its
	// signature is good for no other service.
	if _, isS3 := c.Handler.(*s3.Handler); sigv4.HasPostPolicy(r) && !isS3 {
		return nil, sigv4.ErrMissingToken()
	}

	// A signature that names no key is left to Verify, which says what it lacks.
	akid := sigv4.AccessKeyID(r)
	if akid == "" && !strings.HasPrefix(r.Header.Get("Authorization"), sigV4Scheme) {
		return nil, sigv4.ErrMissingToken()
	}

	// Temporary STS credentials are verified against the secret STS recorded
	// when it minted them (resolved from the session store), so a forged ASIA
	// credential and an expired session are both rejected. The session is
	// then authorized as its owner: a role session strictly against the
	// role's policies, a GetSessionToken session as the user that minted it.
	var (
		body      = signedBody(r.Context())
		principal authctx.Principal
		kind      iamdriver.SessionKind
		err       error
	)

	if strings.HasPrefix(akid, tempCredentialPrefix) {
		principal, kind, err = verifyTempCredential(r, body, akid, a.accountID, a.sessions, a.clock)
	} else {
		principal, err = sigv4.Verify(r, body, resolverLookup(r, a.keys), a.clock)
	}

	if err != nil {
		return nil, err
	}

	ctx := context.WithValue(authctx.WithPrincipal(r.Context(), principal), sessionKindKey{}, kind)

	return authctx.WithCaller(ctx, callerOf(&principal, kind)), nil
}

// callerOf is the caller behind a principal.
func callerOf(p *authctx.Principal, kind iamdriver.SessionKind) authctx.Caller {
	c := authctx.Caller{Cloud: cloudName, Kind: authctx.KindUser, ID: p.ARN, AccessKey: p.AccessKeyID, Display: p.UserName}
	if kind == iamdriver.SessionRole {
		c.Kind = authctx.KindRole
	}

	return c
}

type sessionKindKey struct{}

// sessionKindFrom returns the STS session kind Authenticate found, or SessionNone
// for a long-term key.
func sessionKindFrom(ctx context.Context) iamdriver.SessionKind {
	kind, ok := ctx.Value(sessionKindKey{}).(iamdriver.SessionKind)
	if !ok {
		return iamdriver.SessionNone
	}

	return kind
}

type signedBodyKey struct{}

// keepSignedBody is the first normalizer under EnforceAuth. It keeps the body
// a signature covers, since routing may read a form, and marks a request
// whose query or form does not parse: handlers could disagree about what it
// asks for, so no route serves it publicly and only an unrestricted caller may
// send it.
func keepSignedBody(r *http.Request) *http.Request {
	body := drainBody(r)
	r.Body = io.NopCloser(bytes.NewReader(body))

	ctx := context.WithValue(r.Context(), signedBodyKey{}, body)
	if !formParses(r, body) {
		ctx = server.NeverPublic(context.WithValue(ctx, unreadableKey{}, true))
	}

	return r.WithContext(ctx)
}

func signedBody(ctx context.Context) []byte {
	body, _ := ctx.Value(signedBodyKey{}).([]byte)

	return body
}

type unreadableKey struct{}

// unreadable reports whether the query or form of the request does not parse.
func unreadable(ctx context.Context) bool { return ctx.Value(unreadableKey{}) != nil }

const urlEncodedForm = "application/x-www-form-urlencoded"

// formParses reports whether the query string of r and its form body, when it
// has one, parse.
func formParses(r *http.Request, body []byte) bool {
	if _, err := url.ParseQuery(r.URL.RawQuery); err != nil {
		return false
	}

	if !strings.HasPrefix(r.Header.Get("Content-Type"), urlEncodedForm) {
		return true
	}

	_, err := url.ParseQuery(string(body))

	return err == nil
}

// verifyTempCredential authenticates an STS temporary (ASIA) credential. The
// STS driver finds its session: an unknown key or one sent without its session
// token is InvalidClientTokenId, an expired session ExpiredToken. The signature
// is then verified against the secret STS issued. Without an STS driver the
// credential is unverifiable, so it fails closed. The principal is the
// session's owner (see iamdriver.SessionOwner), and kind is the kind of
// session.
func verifyTempCredential(
	r *http.Request, body []byte, akid, accountID string, sessions iamdriver.Sessions, clock config.Clock,
) (principal authctx.Principal, kind iamdriver.SessionKind, err error) {
	if sessions == nil {
		return authctx.Principal{}, iamdriver.SessionNone, sigv4.ErrUnknownKey()
	}

	sess, err := sessions.AuthenticateSession(r.Context(), akid, sessionToken(r))
	if cerrors.IsFailedPrecondition(err) {
		return authctx.Principal{}, iamdriver.SessionNone, sigv4.ErrExpiredToken()
	}

	if err != nil {
		return authctx.Principal{}, iamdriver.SessionNone, sigv4.ErrUnknownKey()
	}

	lookup := func(id string) (string, authctx.Principal, bool) {
		return sess.SecretAccessKey, authctx.Principal{
			AccessKeyID: id,
			AccountID:   accountID,
			UserName:    sess.Owner.PolicyEntity,
			ARN:         sess.Owner.ARN,
			UserID:      sess.Owner.UserID,
			Session:     string(sess.Owner.Kind),

			SessionPolicy:     sess.Owner.SessionPolicy,
			SessionPolicyARNs: sess.Owner.SessionPolicyARNs,
		}, true
	}

	principal, err = sigv4.Verify(r, body, lookup, clock)

	return principal, sess.Owner.Kind, err
}

// sessionToken is the session token the request carries, in the
// X-Amz-Security-Token header or, for a presigned URL, the query string.
func sessionToken(r *http.Request) string {
	if token := r.Header.Get(securityTokenParam); token != "" {
		return token
	}

	return r.URL.Query().Get(securityTokenParam)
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
