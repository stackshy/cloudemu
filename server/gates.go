package server

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/server/authctx"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

// AuthScheme names how the callers of a route prove who they are.
type AuthScheme string

// Gates holds the adapters a cloud puts behind the stages of the Pipeline.
// Every cloud fills every field: a stage a cloud does not have gets a no-op
// adapter, never nil, so New can tell a choice from an omission.
type Gates struct {
	// Cloud names the cloud the server speaks for, such as "aws" or "gcp".
	Cloud string
	// Clock is the provider's clock, for token expiry and signature age.
	Clock config.Clock
	// Codec writes the errors of requests whose route has no codec, and the
	// answer to requests no route claims.
	Codec Codec
	// Router returns the router of the handlers that serve r, for a cloud with
	// a set of them per region. It is asked before the caller authenticates and
	// again once the scope is known, and both times it must answer for the
	// scope on the context of r. Nil, or a nil router, means the handlers the
	// server was built with.
	Router func(r *http.Request) *Router
	// Normalizers run in order on every request before it is routed.
	Normalizers []Normalizer
	// EnforceAuth turns the Authenticate step on.
	EnforceAuth bool
	// DefaultAuth is the scheme of unknown routes and of routes that name none.
	DefaultAuth AuthScheme
	// Authenticators holds an adapter for every scheme the routes use.
	Authenticators map[AuthScheme]Authenticator
	Admit          Admitter
	Scope          ScopeResolver
	Authorize      Authorizer
	Containers     ContainerChecker
	Locks          LockChecker
	Audit          AuditSink
}

// Authenticator checks the credentials of one scheme.
type Authenticator interface {
	// Scope checks a credential that carries its own limits, such as the
	// window of a SAS token. It runs with authentication off too.
	Scope(r *http.Request, c *Call) error
	// Authenticate verifies the signature and returns the request context with
	// the caller on it. It runs only under Gates.EnforceAuth.
	Authenticate(r *http.Request, c *Call) (context.Context, error)
}

// Admitter refuses requests the cloud turns away before it looks at the
// resource, such as an ARM call without an api-version.
type Admitter interface {
	Admit(r *http.Request, c *Call) error
}

// ScopeResolver finds what the request addresses. It returns the request
// context the handler gets and the scope, and sets c.Operation and c.Resource
// when the later stages need them.
type ScopeResolver interface {
	Resolve(r *http.Request, c *Call) (context.Context, scope.Request, error)
}

// Authorizer decides whether the caller may run the operation. It returns the
// request context, with the decision on it when the handler has to finish it,
// as a resource policy needs.
type Authorizer interface {
	Authorize(r *http.Request, c *Call) (context.Context, error)
}

// ContainerChecker checks that the container of the resource exists and takes
// the call. It reads only the Call.
type ContainerChecker interface {
	Check(ctx context.Context, c *Call) error
}

// LockChecker refuses calls a management lock forbids. It reads only the Call.
type LockChecker interface {
	Check(ctx context.Context, c *Call) error
}

// AuditSink writes the cloud's activity log.
type AuditSink interface {
	// Records reports whether a request answered at stage s is recorded.
	Records(s Stage) bool
	// Begin runs before the handler, so it sees the state the call changes.
	// The function it returns runs after the response was written.
	Begin(r *http.Request, c *Call) func(Result)
}

// Stage is a step of the Pipeline.
type Stage string

// The stages, in the order they run.
const (
	StageSlot         Stage = "slot"
	StageRoute        Stage = "route"
	StageAuthenticate Stage = "authenticate"
	StageAdmit        Stage = "admit"
	StageScope        Stage = "scope"
	StageChoose       Stage = "choose"
	StageAuthorize    Stage = "authorize"
	StageContainers   Stage = "containers"
	StageLocks        Stage = "locks"
	StageHandler      Stage = "handler"
)

// Call is what the stages learned about one request. Each stage adds its part
// once, and the later ones read it from here instead of parsing the request
// again.
type Call struct {
	// Route and Handler are nil for a request no route claims.
	Route     *Route
	Handler   Handler
	Operation string
	Resource  string
	Scope     scope.Request
	Caller    authctx.Caller
	// Internal marks a sub-request of another handler. See Server.Internal.
	Internal bool
	// Stage is the stage that runs, and after Pipeline.Run the one that
	// answers the request.
	Stage Stage
}

// Result is how a request ended.
type Result struct {
	Status int
	// ErrorCode and ErrorMessage are what the error writer noted (see
	// wire.NoteError); empty for a success.
	ErrorCode, ErrorMessage string
	Stage                   Stage
	// BytesReceived and BytesSent are what the handler read of the request body
	// and what the response body holds.
	BytesReceived, BytesSent int64
	// FirstByte and Total run from the arrival of the request to the first byte
	// of the response and to its end.
	FirstByte, Total time.Duration
}

// NoAdmission admits every request.
type NoAdmission struct{}

// Admit implements Admitter.
func (NoAdmission) Admit(*http.Request, *Call) error { return nil }

// NoContainers is for a cloud whose resources live in no container the server
// checks.
type NoContainers struct{}

// Check implements ContainerChecker.
func (NoContainers) Check(context.Context, *Call) error { return nil }

// NoLocks is for a cloud without management locks.
type NoLocks struct{}

// Check implements LockChecker.
func (NoLocks) Check(context.Context, *Call) error { return nil }

// AuthorizationNotModeled allows every caller. Deferral is the id of the row
// in the Deferrals table of internal/archguard/RULES.md that says so.
type AuthorizationNotModeled struct{ Deferral string }

// Authorize implements Authorizer.
func (AuthorizationNotModeled) Authorize(r *http.Request, _ *Call) (context.Context, error) {
	return r.Context(), nil
}

// NoAudit records nothing. Deferral is the id of the row in the Deferrals
// table of internal/archguard/RULES.md that says so.
type NoAudit struct{ Deferral string }

// Records implements AuditSink.
func (NoAudit) Records(Stage) bool { return false }

// Begin implements AuditSink.
func (NoAudit) Begin(*http.Request, *Call) func(Result) { return func(Result) {} }

var (
	errNoCloud         = errors.New("server: Gates.Cloud is empty")
	errNilHandler      = errors.New("server: nil handler")
	errNilGate         = errors.New("server: nil gate")
	errNoAuthenticator = errors.New("server: scheme without an authenticator")
	errNoDeferral      = errors.New("server: no-op adapter without a Deferrals row")
)

// check reports the first thing missing from g.
func (g *Gates) check() error {
	if g.Cloud == "" {
		return errNoCloud
	}

	for _, f := range []struct {
		name string
		null bool
	}{
		{"Clock", g.Clock == nil},
		{"Codec", g.Codec == nil},
		{"Admit", g.Admit == nil},
		{"Scope", g.Scope == nil},
		{"Authorize", g.Authorize == nil},
		{"Containers", g.Containers == nil},
		{"Locks", g.Locks == nil},
		{"Audit", g.Audit == nil},
	} {
		if f.null {
			return fmt.Errorf("%w: %s of %s", errNilGate, f.name, g.Cloud)
		}
	}

	if a, ok := g.Authorize.(AuthorizationNotModeled); ok && a.Deferral == "" {
		return fmt.Errorf("%w: Authorize of %s", errNoDeferral, g.Cloud)
	}

	if a, ok := g.Audit.(NoAudit); ok && a.Deferral == "" {
		return fmt.Errorf("%w: Audit of %s", errNoDeferral, g.Cloud)
	}

	return g.checkScheme(g.DefaultAuth)
}

func (g *Gates) checkScheme(s AuthScheme) error {
	if g.Authenticators[s] == nil {
		return fmt.Errorf("%w: %q of %s", errNoAuthenticator, s, g.Cloud)
	}

	return nil
}

// checkRoutes reports a route whose scheme has no authenticator.
func (g *Gates) checkRoutes(hs []Handler) error {
	for _, h := range hs {
		routes := h.Routes()
		for i := range routes {
			if routes[i].Auth == "" {
				continue
			}

			if err := g.checkScheme(routes[i].Auth); err != nil {
				return fmt.Errorf("%T: %w", h, err)
			}
		}
	}

	return nil
}
