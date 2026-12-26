package server

import (
	"context"
	"errors"
	"net/http"

	"github.com/stackshy/cloudemu/v2/features/intercept"
	"github.com/stackshy/cloudemu/v2/server/authctx"
	opdriver "github.com/stackshy/cloudemu/v2/services/operations/driver"
)

// errUnknownRoute ends the run of a request no route claims. It is answered
// with Gates.Codec.WriteNotImplemented.
var errUnknownRoute = errors.New("server: no route claims the request")

// Pipeline runs every request of a cloud through the same stages in the same
// order: slot, route, authenticate, admit, scope, choose, authorize,
// containers, locks and handler. An unknown route is refused after admit, so
// its caller has authenticated. The first stage that fails answers the
// request.
type Pipeline struct {
	gates  Gates
	router *Router
}

// Run takes a request through the stages up to the handler. It writes no
// response, so every transport can use it.
//
// It returns the request the handler must serve, what the stages learned, and
// the function that ends the audit record, which is never nil and must run
// once the response is written. On an error the caller answers with it instead
// of running the handler. Call.Stage is the stage that answers.
func (p *Pipeline) Run(r *http.Request) (*http.Request, *Call, func(Result), error) {
	c := &Call{Stage: StageSlot}
	r, mark := enter(r)
	c.Internal = mark.internal

	// Every dispatch gets its own slot, one inside another request included,
	// so a sub-request never fills the slot of the request around it. The
	// provider calls of a request and its sub-requests share one request mark,
	// so a limit counts them once.
	r = r.WithContext(opdriver.WithSlot(intercept.WithRequest(r.Context())))

	r, err := p.stages(r, c)
	if err == nil {
		c.Stage = StageHandler
	}

	finish := func(Result) {}
	if !mark.unrecorded && p.gates.Audit.Records(c.Stage) {
		finish = p.gates.Audit.Begin(r, c)
	}

	return r, c, finish, err
}

// stages runs route to locks.
func (p *Pipeline) stages(r *http.Request, c *Call) (*http.Request, error) {
	var (
		err     error
		grouped bool
	)

	c.Stage = StageRoute
	r = p.router.normalize(r)
	c.Route, c.Handler, grouped = p.find(r)

	c.Stage = StageAuthenticate
	if r, err = p.authenticate(r, c); err != nil {
		return r, err
	}

	c.Stage = StageAdmit

	err = p.gates.Admit.Admit(r, c)
	if err != nil {
		return r, err
	}

	if c.Handler == nil {
		c.Stage = StageRoute
		return r, errUnknownRoute
	}

	if r, err = p.scope(r, c); err != nil {
		return r, err
	}

	if grouped {
		if r, err = p.choose(r, c); err != nil {
			return r, err
		}
	}

	return p.decide(r, c)
}

// choose routes a request of a group again, now that the scope is on its
// context: a member may read the project or account. The caller authenticated
// for the first route, so another one authenticates again.
func (p *Pipeline) choose(r *http.Request, c *Call) (*http.Request, error) {
	c.Stage = StageChoose

	first := c.Route

	c.Route, c.Handler, _ = p.router.pick(r)
	if c.Handler == nil {
		return r, errUnknownRoute
	}

	if c.Route == first {
		return r, nil
	}

	return p.authenticate(r, c)
}

// find routes r. grouped reports that the route is a member of a group, which
// is chosen again after scope.
func (p *Pipeline) find(r *http.Request) (route *Route, h Handler, grouped bool) {
	if route, h, decided := p.picked(r); decided {
		return route, h, false
	}

	return p.router.pick(r)
}

// picked asks Gates.Pick for the handler of r, and finds its route.
func (p *Pipeline) picked(r *http.Request) (route *Route, h Handler, decided bool) {
	if p.gates.Pick == nil {
		return nil, nil, false
	}

	h, decided = p.gates.Pick(r)
	if h == nil {
		return nil, nil, decided
	}

	return p.router.routeOf(h, r), h, decided
}

// authenticate checks the credentials with the adapter of the route's scheme.
// A sub-request skips it: its caller is on the context already.
func (p *Pipeline) authenticate(r *http.Request, c *Call) (*http.Request, error) {
	if !c.Internal {
		a := p.gates.Authenticators[p.scheme(c.Route)]

		if err := a.Scope(r, c); err != nil {
			return r, err
		}

		if p.gates.EnforceAuth && !public(r, c.Route) {
			ctx, err := a.Authenticate(r, c)
			if err != nil {
				return r, err
			}

			r = r.WithContext(ctx)
		}
	}

	c.Caller, _ = authctx.CallerFrom(r.Context())

	return r, nil
}

func (p *Pipeline) scheme(route *Route) AuthScheme {
	if route == nil || route.Auth == "" {
		return p.gates.DefaultAuth
	}

	return route.Auth
}

func public(r *http.Request, route *Route) bool {
	return route != nil && route.Public != nil && r.Context().Value(neverPublicKey{}) == nil && route.Public(r)
}

type neverPublicKey struct{}

// NeverPublic returns ctx for a request that no route may serve without
// credentials. A normalizer marks a request this way when its parts could be
// read differently by the route and by the handler.
func NeverPublic(ctx context.Context) context.Context {
	return context.WithValue(ctx, neverPublicKey{}, true)
}

func (p *Pipeline) scope(r *http.Request, c *Call) (*http.Request, error) {
	c.Stage = StageScope
	c.Operation = c.Route.Operation

	ctx, req, err := p.gates.Scope.Resolve(r, c)
	if err != nil {
		return r, err
	}

	c.Scope = req

	return r.WithContext(ctx), nil
}

// decide runs the stages that may refuse a call the server understood.
func (p *Pipeline) decide(r *http.Request, c *Call) (*http.Request, error) {
	c.Stage = StageAuthorize

	ctx, err := p.gates.Authorize.Authorize(r, c)
	if err != nil {
		return r, err
	}

	r = r.WithContext(ctx)

	c.Stage = StageContainers
	if err := p.gates.Containers.Check(ctx, c); err != nil {
		return r, err
	}

	c.Stage = StageLocks

	return r, p.gates.Locks.Check(ctx, c)
}

// codec returns the codec of the call's route, else the cloud's own.
func (p *Pipeline) codec(c *Call) Codec {
	if c.Route != nil && c.Route.Codec != nil {
		return c.Route.Codec
	}

	return p.gates.Codec
}

// serve is the HTTP transport of the pipeline.
func (p *Pipeline) serve(w http.ResponseWriter, r *http.Request) {
	r, c, finish, err := p.Run(r)
	rw := &resultWriter{ResponseWriter: w}

	switch {
	case errors.Is(err, errUnknownRoute):
		p.gates.Codec.WriteNotImplemented(rw, r)
	case err != nil:
		p.codec(c).WriteError(rw, r, err)
	default:
		c.Handler.ServeHTTP(rw, r)
	}

	finish(rw.result(c.Stage))
}
