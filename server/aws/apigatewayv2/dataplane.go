package apigatewayv2

import (
	"context"
	"io"
	"net"
	"net/http"
	"strings"

	"github.com/stackshy/cloudemu/v2/server"
	"github.com/stackshy/cloudemu/v2/services/apigatewayv2/driver"
)

const executeAPIMarker = ".execute-api."

// DataPlane serves requests to the execute-api endpoint of HTTP APIs. It claims
// a "{apiId}.execute-api.<...>" request only when apiId is an API of this
// service, so REST (v1) invocations and unknown ids fall through to the v1
// data plane. It must register before that handler.
type DataPlane struct {
	ag  driver.APIGatewayV2
	res driver.DomainResolver // custom domain routing; nil when the backend has none
}

// NewDataPlane returns the HTTP API data-plane handler backed by d.
func NewDataPlane(d driver.APIGatewayV2) *DataPlane {
	dp := &DataPlane{ag: d}
	dp.res, _ = d.(driver.DomainResolver)

	return dp
}

// target is the API, stage and path a request addresses.
type target struct {
	apiID, stage, path string
}

// resolve picks the API a request addresses: an execute-api host names it
// directly, otherwise a custom domain's API mapping does.
func (d *DataPlane) resolve(r *http.Request) (target, bool) {
	if id, ok := apiIDFromHost(r.Host); ok {
		_, err := d.ag.GetAPI(context.Background(), id)

		return target{apiID: id, path: r.URL.EscapedPath()}, err == nil
	}

	if d.res == nil {
		return target{}, false
	}

	apiID, stage, rest, ok := d.res.ResolveDomain(r.Host, r.URL.EscapedPath())
	if !ok {
		return target{}, d.res.HasDomain(r.Host)
	}

	if _, err := d.ag.GetAPI(context.Background(), apiID); err != nil {
		return target{}, true
	}

	return target{apiID: apiID, stage: stage, path: rest}, true
}

// apiIDFromHost returns the API id label of an execute-api Host, port removed.
func apiIDFromHost(host string) (string, bool) {
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}

	id, _, found := strings.Cut(host, executeAPIMarker)

	return id, found && id != "" && !strings.Contains(id, ".")
}

// Matches claims an execute-api request addressed to an existing HTTP API, or a
// request to a custom domain whose API mapping selects one.
func (d *DataPlane) Matches(r *http.Request) bool {
	_, ok := d.resolve(r)

	return ok
}

// Route groups shared with the REST API (v1) data plane, which registers
// after this one: whether a request is an HTTP API's or a REST API's shows
// only in stored state.
const (
	groupExecuteAPI   = "execute-api"
	groupCustomDomain = "custom-domain"
)

// Routes declares the execute-api hosts and custom domains. Both groups try
// this data plane first; it serves only requests addressed to an HTTP API
// that exists.
func (d *DataPlane) Routes() []server.Route {
	return []server.Route{
		{Service: iamService, Group: groupExecuteAPI, Match: server.Match{Hosts: []string{"*" + executeAPIMarker + "*"}}, Probe: d.Matches},
		{Service: iamService, Group: groupCustomDomain, Match: server.Match{Hosts: []string{"*"}}, Probe: d.Matches},
	}
}

// PublicRequest reports that an API invocation needs no SigV4: route-level
// authorization (JWT) is enforced by the data plane itself.
func (d *DataPlane) PublicRequest(r *http.Request) bool { return d.Matches(r) }

// IAMService is execute-api, the IAM service prefix of API invocation.
func (*DataPlane) IAMService() string { return iamService }

// iamService is the IAM service prefix and SigV4 signing name of API
// invocation.
const iamService = "execute-api"

// OperationName is empty: an API invocation is not a management event.
func (*DataPlane) OperationName(*http.Request) string { return "" }

// ServeHTTP forwards the request to the driver and writes its response.
func (d *DataPlane) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	tgt, _ := d.resolve(r)
	if tgt.apiID == "" {
		writeMessage(w, http.StatusForbidden, "Forbidden")
		return
	}

	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxBodyBytes))
	if err != nil {
		writeMessage(w, http.StatusRequestEntityTooLarge, "Request Entity Too Large")
		return
	}

	out, err := d.ag.InvokeAPI(r.Context(), &driver.InvokeInput{
		APIID: tgt.apiID, Method: r.Method, Path: tgt.path, Stage: tgt.stage, RawQuery: r.URL.RawQuery,
		Headers: withHost(r), Body: body, SourceIP: clientIP(r.RemoteAddr),
		Host: r.Host, Protocol: r.Proto, UserAgent: r.UserAgent(),
	})
	if err != nil {
		writeMessage(w, http.StatusInternalServerError, "Internal Server Error")
		return
	}

	for k, vs := range out.Headers {
		for _, v := range vs {
			w.Header().Add(k, v)
		}
	}

	w.WriteHeader(out.StatusCode)
	_, _ = w.Write(out.Body)
}

func writeMessage(w http.ResponseWriter, status int, msg string) {
	w.Header().Set("Content-Type", contentTypeJSON)
	w.WriteHeader(status)
	_, _ = io.WriteString(w, `{"message":"`+msg+`"}`)
}

func clientIP(remoteAddr string) string {
	if host, _, err := net.SplitHostPort(remoteAddr); err == nil {
		return host
	}

	return remoteAddr
}

// withHost returns the request headers plus Host, which net/http moves out of
// r.Header but API Gateway includes in the proxy event.
func withHost(r *http.Request) map[string][]string {
	h := make(map[string][]string, len(r.Header)+1)
	for k, v := range r.Header {
		h[k] = v
	}

	h["Host"] = []string{r.Host}

	return h
}
