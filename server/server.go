// Package server provides a pluggable SDK-compatible HTTP server.
//
// The core Server is protocol-agnostic: its Router picks the Handler of each
// request from the routes the handlers declare. Each Handler is a
// self-contained package (e.g. server/aws/s3, server/aws/dynamodb) that speaks
// its own wire format. A cloud builds its Server once, with New or MustNew,
// from its gates and its handlers; adding a service is one new package and one
// entry in that cloud's handler list.
package server

import (
	"fmt"
	"net/http"
	"slices"
)

// Handler is a self-contained protocol handler served by a Server. Routes
// declares the requests it serves; ServeHTTP writes the response. The routes
// are read once, when the server is built.
type Handler interface {
	Routes() []Route
	ServeHTTP(w http.ResponseWriter, r *http.Request)
}

// Server routes incoming HTTP requests to its Handlers. Server itself
// implements http.Handler, so httptest.NewServer(srv) works.
type Server struct{ pipeline *Pipeline }

// New builds the Server of one cloud from its gates and its handlers. It
// fails when a gate is missing, a handler declares no routes or two routes
// overlap. The order of hs matters only between routes the router cannot rank
// by their keys (see NewRouter).
//
//nolint:gocritic // Gates is by value: the server keeps its own copy.
func New(g Gates, hs ...Handler) (*Server, error) {
	if err := g.check(); err != nil {
		return nil, err
	}

	for i, h := range hs {
		if h == nil {
			return nil, fmt.Errorf("%w at position %d of the %s handlers", errNilHandler, i, g.Cloud)
		}
	}

	rt, err := NewRouter(hs, slices.Clone(g.Normalizers)...)
	if err != nil {
		return nil, fmt.Errorf("%s handlers: %w", g.Cloud, err)
	}

	if err := g.checkRoutes(hs); err != nil {
		return nil, err
	}

	return &Server{pipeline: &Pipeline{gates: g, router: rt}}, nil
}

// MustNew is New for a cloud's assembly code, whose gates and handlers are
// fixed: an error there is a programming mistake, so it panics.
//
//nolint:gocritic // by-value Gates like New.
func MustNew(g Gates, hs ...Handler) *Server {
	s, err := New(g, hs...)
	if err != nil {
		panic(err)
	}

	return s
}

// ServeHTTP runs the request through the pipeline and answers it.
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) { s.pipeline.serve(w, r) }

// Pipeline returns the stages of the server, for a transport other than HTTP.
func (s *Server) Pipeline() *Pipeline { return s.pipeline }

// Resolve runs the normalizers and returns the request they produced, the
// route that claims it and the handler that would serve it. Both are nil when
// nothing serves the request. The body of r stays readable from its first
// byte.
func (s *Server) Resolve(r *http.Request) (*http.Request, *Route, Handler) {
	if m := s.pipeline.router.mountOf(r); m != nil {
		return m.Resolve(r)
	}

	r = s.pipeline.router.normalize(r)
	route, h, _ := s.pipeline.routerOf(r).pick(r)

	return r, route, h
}
