package cloudrun

import (
	"io"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/recursionguard"
	"github.com/stackshy/cloudemu/v2/services/cloudrun/driver"
)

// serviceHostMarker identifies an inbound request as an invoke through a
// deployed service's generated URL rather than an Admin API call: real Cloud
// Run services are addressed by a host of the form
// https://{service}-{hash}.{region}.run.app (see services.go's serviceURI),
// not by the /v2/projects/... Admin API path every other operation in this
// package uses, so invoke traffic routes on the Host header instead, the
// same approach the AWS Lambda Function URL handler uses for its own
// generated *.lambda-url.* hosts.
const serviceHostMarker = ".run.app"

// isServiceHost reports whether host (an incoming request's Host header,
// optionally with a port) addresses a generated Cloud Run service URL.
func isServiceHost(host string) bool {
	return strings.HasSuffix(requestHost(host), serviceHostMarker)
}

// requestHost strips an optional port from an HTTP Host header and
// lower-cases the remainder.
func requestHost(host string) string {
	h, _, err := net.SplitHostPort(host)
	if err != nil {
		h = host
	}

	return strings.ToLower(h)
}

// serveServiceInvoke handles a request addressed to a deployed service's
// generated host, resolving the service and running it through the CloudRun
// driver's Invoke choke point (a registered Go handler, or the echo stub;
// see providers/gcp/cloudrun/invoke.go).
//
// ctx carries the re-entrant delivery depth (internal/recursionguard): a
// service whose handler calls back into its own URL would otherwise recurse
// unbounded, so once the depth carried on recursionguard.DepthHeader reaches
// recursionguard.MaxDepth this invoke is refused with 508 Loop Detected
// instead of running the handler again. A handler that itself calls another
// (or its own) service URL is responsible for forwarding the incremented
// depth on that outbound request via recursionguard.DepthHeader, the same
// bridge Event Grid webhook delivery and the GCS/Pub/Sub trigger paths use to
// carry the depth across an HTTP hop.
func (h *Handler) serveServiceInvoke(w http.ResponseWriter, r *http.Request) {
	host := requestHost(r.Host)

	svc, err := h.resolveServiceByHost(r, host)
	if err != nil {
		writeErr(w, err)
		return
	}

	depth := inboundDepth(r)
	if depth >= recursionguard.MaxDepth {
		writeError(w, http.StatusLoopDetected, "LOOP_DETECTED",
			"recursive Cloud Run invocation limit reached for service "+svc.Name)

		return
	}

	r.Body = http.MaxBytesReader(w, r.Body, maxBodyBytes)

	body, err := io.ReadAll(r.Body)
	if err != nil {
		writeError(w, http.StatusRequestEntityTooLarge, "INVALID_ARGUMENT", err.Error())
		return
	}

	ctx := recursionguard.WithDepth(r.Context(), depth+1)
	name := (&crPath{project: svc.Project, location: svc.Location}).serviceName(svc.Name)

	resp, err := h.cr.Invoke(ctx, name, driver.InvokeRequest{
		Method:  r.Method,
		Path:    r.URL.EscapedPath(),
		Query:   r.URL.RawQuery,
		Headers: map[string][]string(r.Header),
		Body:    body,
	})
	if err != nil {
		writeErr(w, err)
		return
	}

	writeInvokeResponse(w, resp)
}

// inboundDepth reads the re-entrant delivery depth carried on
// recursionguard.DepthHeader, defaulting to 0 for the start of a new chain.
func inboundDepth(r *http.Request) int {
	d, err := strconv.Atoi(r.Header.Get(recursionguard.DepthHeader))
	if err != nil || d < 0 {
		return 0
	}

	return d
}

// resolveServiceByHost finds the stored service whose generated URL host, or
// the host of one of its traffic tags ({tag}---{service host}), matches host.
// It returns a NotFound error when none does, the shape a real Cloud Run host
// that addresses no deployed service would 404 as.
func (h *Handler) resolveServiceByHost(r *http.Request, host string) (*driver.Service, error) {
	svcs, err := h.cr.ListServices(r.Context())
	if err != nil {
		return nil, err
	}

	for i := range svcs {
		if servesHost(&svcs[i], host) {
			return &svcs[i], nil
		}
	}

	return nil, cerrors.Newf(cerrors.NotFound, "no Cloud Run service found for host %q", host)
}

// servesHost reports whether host is that of the service's own URL or of a
// tagged traffic target's URL.
func servesHost(svc *driver.Service, host string) bool {
	return uriHost(svc.URI) == host || slices.ContainsFunc(svc.TrafficStatuses, func(t driver.TrafficTarget) bool {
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

// writeInvokeResponse writes a driver.InvokeResponse to w verbatim: status
// (defaulting to 200), headers, and body, a real HTTP passthrough rather
// than the JSON envelope every other Cloud Run Admin API response uses.
func writeInvokeResponse(w http.ResponseWriter, resp *driver.InvokeResponse) {
	for k, vals := range resp.Headers {
		for _, v := range vals {
			w.Header().Add(k, v)
		}
	}

	// The body is an invoked container's response echoed verbatim. Serve it with a
	// concrete content type (falling back to a non-active default) and disable MIME
	// sniffing so a browser cannot reinterpret the bytes as active HTML.
	if w.Header().Get("Content-Type") == "" {
		w.Header().Set("Content-Type", "application/octet-stream")
	}

	w.Header().Set("X-Content-Type-Options", "nosniff")

	status := resp.StatusCode
	if status == 0 {
		status = http.StatusOK
	}

	w.WriteHeader(status)
	_, _ = w.Write(resp.Body)
}
