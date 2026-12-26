package aws

import (
	"bytes"
	"io"
	"net/http"
	"net/url"
	"strings"

	"github.com/stackshy/cloudemu/v2/server"
)

// probeRoute finds the route and handler that dispatch will pick for r, by
// running the dispatcher's own route lookup (resolve) on a copy of r. The public
// exemption, the authorization plan and the error format are bound to them, so a
// request cannot borrow a marker (a Host, a path, a target) of one service
// while being served by another.
//
// The probe gets fresh form state and the same body bytes that dispatch will
// read, so the lookup and the real dispatch see identical input. A form body
// or query string that does not parse returns parsed=false: handlers that parse
// forms could otherwise disagree about what the request is, so callers treat
// it as fail-closed.
//
// The probe's body is left exactly as routing left it, because the
// real request's body will be in that same state when the handler serves it.
// A Resolver reading the probe therefore sees the bytes dispatch sees. That
// holds only if every route predicate that peeks at the body puts it back whole (see
// wire.PeekBody); TestMatchesLeaveBodyIntact checks it for every handler.
func probeRoute(
	r *http.Request, body []byte, resolve func(*http.Request) (*http.Request, *server.Route, server.Handler),
) (probe *http.Request, route *server.Route, h server.Handler, parsed bool) {
	probe = r.Clone(r.Context())
	probe.Form, probe.PostForm, probe.MultipartForm = nil, nil, nil
	probe.Body = io.NopCloser(bytes.NewReader(body))

	probe, route, h = resolve(probe)

	return probe, route, h, formParses(r, body)
}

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

const urlEncodedForm = "application/x-www-form-urlencoded"
