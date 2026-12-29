package apigateway

import (
	"io"
	"net"
	"net/http"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire/awsjson"
	"github.com/stackshy/cloudemu/v2/services/apigateway/driver"
)

// invokeTarget returns the API stage and resource path an invocation addresses:
// a custom domain's base path mapping, "{apiId}.execute-api.<...>/{stage}/{path}"
// or /restapis/{apiId}/{stage}/_user_request_/{path}. Authorization and dispatch
// both use it.
func (h *Handler) invokeTarget(r *http.Request) (domainTarget, bool) {
	if t, ok := h.resolveDomain(r); ok {
		return t, true
	}

	if isHostDataPlane(r) {
		stage, resourcePath, ok := splitStagePath(r.URL.Path)

		return domainTarget{apiID: strings.Split(r.Host, executeAPIMarker)[0], stage: stage, rest: resourcePath}, ok
	}

	if !isPathDataPlane(r) {
		return domainTarget{}, false
	}

	// segs: {apiId}, {stage}, _user_request_, [resourcePath...]
	const minSegs = 3

	segs := strings.Split(strings.Trim(strings.TrimPrefix(r.URL.Path, controlPrefix), "/"), "/")

	return domainTarget{apiID: segs[0], stage: segs[1], rest: "/" + strings.Join(segs[minSegs:], "/")}, true
}

// isInvocation reports whether r is an API invocation in any of its forms.
func (h *Handler) isInvocation(r *http.Request) bool {
	return isHostDataPlane(r) || isPathDataPlane(r) || h.isCustomDomain(r)
}

// serveInvocation runs the method an invocation addresses. failure is why the
// caller was refused, or nil.
func (h *Handler) serveInvocation(w http.ResponseWriter, r *http.Request, failure *driver.AuthFailure) {
	t, ok := h.invokeTarget(r)
	if !ok {
		writeErr(w, cerrors.NewReason(cerrors.PermissionDenied, excForbidden, "Missing Authentication Token"))
		return
	}

	h.route(w, r, t, failure)
}

// route builds the proxy request, invokes the integration, and writes the mapped
// response.
func (h *Handler) route(w http.ResponseWriter, r *http.Request, t domainTarget, failure *driver.AuthFailure) {
	body, err := readBody(w, r)
	if err != nil {
		writeErr(w, cerrors.NewReason(cerrors.InvalidArgument, awsjson.ReasonTooLarge, err.Error()))
		return
	}

	req := &driver.ProxyRequest{
		RestAPIID:         t.apiID,
		StageName:         t.stage,
		HTTPMethod:        r.Method,
		Path:              normalizePath(t.rest),
		Headers:           firstValues(r.Header),
		MultiValueHeaders: map[string][]string(r.Header),
		Query:             firstValues(r.URL.Query()),
		MultiValueQuery:   map[string][]string(r.URL.Query()),
		Body:              body,
		SourceIP:          clientIP(r.RemoteAddr),
		Host:              r.Host,
		Protocol:          r.Proto,
		AuthFailure:       failure,
	}

	resp, err := h.ag.InvokeRoute(r.Context(), req)
	if err != nil {
		writeErr(w, cerrors.NewReason(cerrors.Internal, excAPIGateway, err.Error()))
		return
	}

	writeProxyResponse(w, resp)
}

// readBody reads the request body into a string with one allocation: the buffer
// is sized from Content-Length (within the body cap) and strings.Builder hands
// its bytes over without copying, so a large body is held once, not three times.
func readBody(w http.ResponseWriter, r *http.Request) (string, error) {
	var sb strings.Builder

	if n := r.ContentLength; n > 0 && n <= maxBodyBytes {
		sb.Grow(int(n))
	}

	if _, err := io.Copy(&sb, http.MaxBytesReader(w, r.Body, maxBodyBytes)); err != nil {
		return "", err
	}

	return sb.String(), nil
}

// writeProxyResponse writes a ProxyResponse as the HTTP response.
func writeProxyResponse(w http.ResponseWriter, resp *driver.ProxyResponse) {
	for k, v := range resp.Headers {
		w.Header().Set(k, v)
	}

	for k, vals := range resp.MultiValueHeaders {
		for _, v := range vals {
			w.Header().Add(k, v)
		}
	}

	// API Gateway names JSON when the integration names no type. Without a name
	// net/http guesses one, and a body that repeats the request can look like HTML.
	if resp.Body != "" && w.Header().Get("Content-Type") == "" {
		w.Header().Set("Content-Type", "application/json")
	}

	status := resp.StatusCode
	if status == 0 {
		status = http.StatusOK
	}

	w.WriteHeader(status)
	_, _ = io.WriteString(w, resp.Body)
}

// splitStagePath splits "/{stage}/{resourcePath}" into the stage and the
// resource path (leading "/"). A path with no stage segment is rejected.
func splitStagePath(path string) (stage, resourcePath string, ok bool) {
	trimmed := strings.Trim(path, "/")
	if trimmed == "" {
		return "", "", false
	}

	const stageAndRest = 2

	segs := strings.SplitN(trimmed, "/", stageAndRest)
	stage = segs[0]

	if len(segs) == stageAndRest {
		return stage, "/" + segs[1], true
	}

	return stage, "/", true
}

// normalizePath ensures a leading "/" and collapses an empty path to "/".
func normalizePath(p string) string {
	if p == "" {
		return "/"
	}

	if !strings.HasPrefix(p, "/") {
		return "/" + p
	}

	return p
}

// firstValues collapses a multi-value header/query map to its first value each,
// the single-value view the proxy event's headers/queryStringParameters use.
func firstValues(m map[string][]string) map[string]string {
	if len(m) == 0 {
		return nil
	}

	out := make(map[string]string, len(m))

	for k, v := range m {
		if len(v) > 0 {
			out[k] = v[0]
		}
	}

	return out
}

// clientIP extracts the host portion of a RemoteAddr ("ip:port"), falling back
// to the raw value when it has no port.
func clientIP(remoteAddr string) string {
	if host, _, err := net.SplitHostPort(remoteAddr); err == nil {
		return host
	}

	return remoteAddr
}
