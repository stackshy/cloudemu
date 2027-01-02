package cloudrun

import (
	"context"
	"net/url"
	"slices"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/lifecycle"
	"github.com/stackshy/cloudemu/v2/services/cloudrun/driver"
	sdrv "github.com/stackshy/cloudemu/v2/services/serverless/driver"
)

const (
	invokeStatusOK    = 200
	invokeStatusError = 500
	contentTypeHeader = "Content-Type"
	textPlainHeader   = "text/plain; charset=utf-8"
)

// Invoke executes the named service against req. When a Go handler was
// registered for the service via RegisterHandler it runs; otherwise Invoke
// returns a canned/echo stub response: 200 echoing req.Body back when the
// caller sent one, or a short greeting naming the service when the request
// carried no body. This mirrors the no-handler echo stub the Cloud Functions
// and Lambda mocks return, since CloudEmu has no runtime for the container
// images a real Cloud Run service would execute.
//
//nolint:gocritic // hugeParam: req is passed by value to satisfy the CloudRun driver interface.
func (m *Mock) Invoke(ctx context.Context, name string, req driver.InvokeRequest) (*driver.InvokeResponse, error) {
	id := lastSegment(name)

	m.mu.Lock()
	svc, key, ok := find(ctx, m, m.services, name)

	if ref := parseRef(name, "", ""); !ok && ref.location != "" {
		// A trigger names a region; a service made without one answers in all.
		if svc = m.serviceInScope(ref.project, ref.location, ref.id); svc != nil {
			key, ok = serviceKey(svc), true
		}
	}

	var function string
	if ok {
		function = svc.Annotations[driver.AnnotationFunctionID]
	}

	m.mu.Unlock()

	if !ok {
		return nil, cerrors.Newf(cerrors.NotFound, "service %q not found", id)
	}

	m.handlersMu.RLock()

	h := m.handlers[key]
	if h == nil {
		h = m.handlers[id]
	}

	m.handlersMu.RUnlock()

	if h == nil && function != "" && m.functions != nil {
		return m.invokeFunction(ctx, function, &req)
	}

	if h == nil {
		resp := stubInvoke(id, &req)

		return &resp, nil
	}

	resp, err := h(lifecycle.WithoutBoundary(ctx), req)
	if err != nil {
		return &driver.InvokeResponse{StatusCode: invokeStatusError, Body: []byte(err.Error())}, nil
	}

	return &resp, nil
}

// FunctionInvoker runs the Cloud Function behind a function-backed service.
type FunctionInvoker interface {
	Invoke(ctx context.Context, input sdrv.InvokeInput) (*sdrv.InvokeOutput, error)
}

// SetFunctionInvoker wires Cloud Functions, so a request to the service of a
// 2nd gen function runs that function.
func (m *Mock) SetFunctionInvoker(f FunctionInvoker) { m.functions = f }

func (m *Mock) invokeFunction(ctx context.Context, name string, req *driver.InvokeRequest) (*driver.InvokeResponse, error) {
	ctx = sdrv.WithHTTPRequest(ctx, &sdrv.HTTPRequest{
		Method: req.Method, Path: req.Path, RawQuery: req.Query, Headers: req.Headers,
	})

	out, err := m.functions.Invoke(ctx, sdrv.InvokeInput{FunctionName: name, Payload: req.Body})
	if err != nil {
		return nil, err
	}

	if out.Error != "" {
		return &driver.InvokeResponse{StatusCode: invokeStatusError, Body: []byte(out.Error)}, nil
	}

	return &driver.InvokeResponse{StatusCode: out.StatusCode, Body: out.Payload}, nil
}

// RegisterHandler plugs a Go handler in for the named service, standing in for
// its container image: a bare id covers the service in every project and
// location, a fully qualified name only that one. Registering nil clears a previously registered
// handler, reverting the service to the echo stub.
//
//cloudemu:nointercept installs a Go handler for library users; no Cloud Run operation
func (m *Mock) RegisterHandler(name string, handler driver.HandlerFunc) {
	if ref := parseRef(name, "", ""); ref.project != "" {
		name = ref.key()
	}

	m.handlersMu.Lock()
	defer m.handlersMu.Unlock()

	if handler == nil {
		delete(m.handlers, name)
		return
	}

	m.handlers[name] = handler
}

// stubInvoke builds the no-handler canned response: an echo of the request
// body (preserving its Content-Type when the caller sent one) when a body was
// sent, or a short plain-text greeting naming the service otherwise.
func stubInvoke(name string, req *driver.InvokeRequest) driver.InvokeResponse {
	if len(req.Body) > 0 {
		headers := map[string][]string{}
		if ct, ok := req.Headers[contentTypeHeader]; ok && len(ct) > 0 {
			headers[contentTypeHeader] = []string{ct[0]}
		}

		return driver.InvokeResponse{StatusCode: invokeStatusOK, Headers: headers, Body: req.Body}
	}

	return driver.InvokeResponse{
		StatusCode: invokeStatusOK,
		Headers:    map[string][]string{contentTypeHeader: {textPlainHeader}},
		Body:       []byte("Hello from Cloud Run service \"" + name + "\"!\n"),
	}
}

// FindServiceByHost implements driver.CloudRun.
func (m *Mock) FindServiceByHost(ctx context.Context, host string) (*driver.Service, error) {
	services, err := m.ListServices(ctx)
	if err != nil {
		return nil, err
	}

	for i := range services {
		if servesHost(&services[i], host) {
			return &services[i], nil
		}
	}

	return nil, cerrors.Newf(cerrors.NotFound, "no Cloud Run service found for host %q", host)
}

// servesHost reports whether host is that of the service's own URL or of a
// tagged traffic target's URL.
func servesHost(svc *driver.Service, host string) bool {
	if !svc.Settings.DefaultURIDisabled && uriHost(svc.URI) == host {
		return true
	}

	return slices.ContainsFunc(svc.TrafficStatuses, func(t driver.TrafficTarget) bool {
		return t.Tag != "" && uriHost(t.URI) == host
	})
}

// uriHost extracts and lower-cases the host of a service's serving URL.
func uriHost(uri string) string {
	u, err := url.Parse(uri)
	if err != nil {
		return ""
	}

	return strings.ToLower(u.Host)
}
