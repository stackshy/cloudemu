package apigatewayv2

import (
	"io"
	"net"
	"net/http"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server"
	"github.com/stackshy/cloudemu/v2/server/wire"
	"github.com/stackshy/cloudemu/v2/server/wire/awsjson"
	"github.com/stackshy/cloudemu/v2/services/apigatewayv2/driver"
)

const executeAPIMarker = ".execute-api."

// DataPlane serves requests to the execute-api endpoint of HTTP APIs. It claims
// a "{apiId}.execute-api.<...>" request only when apiId is an API of this
// service, so REST (v1) invocations and unknown ids fall through to the v1 data
// plane.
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
// directly, otherwise a custom domain's API mapping does. mine is false when the
// request belongs to another data plane; a lookup that failed for any other
// reason than a missing API is this one's to answer, with err.
func (d *DataPlane) resolve(r *http.Request) (tgt target, mine bool, err error) {
	if id, ok := apiIDFromHost(r.Host); ok {
		_, err = d.ag.GetAPI(r.Context(), id)
		if cerrors.IsNotFound(err) {
			return target{}, false, nil
		}

		return target{apiID: id, path: r.URL.EscapedPath()}, true, err
	}

	if d.res == nil {
		return target{}, false, nil
	}

	apiID, stage, rest, ok := d.res.ResolveDomain(r.Host, r.URL.EscapedPath())
	if !ok {
		return target{}, d.res.HasDomain(r.Host), nil
	}

	_, err = d.ag.GetAPI(r.Context(), apiID)
	if cerrors.IsNotFound(err) {
		return target{}, true, nil
	}

	return target{apiID: apiID, stage: stage, path: rest}, true, err
}

// apiIDFromHost returns the API id label of an execute-api Host, port removed.
func apiIDFromHost(host string) (string, bool) {
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}

	id, _, found := strings.Cut(host, executeAPIMarker)

	return id, found && id != "" && !strings.Contains(id, ".")
}

// serves reports, from stored state, whether r is addressed to an existing HTTP
// API, or to a custom domain whose API mapping selects one.
func (d *DataPlane) serves(r *http.Request) bool {
	_, mine, _ := d.resolve(r)

	return mine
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
	routes := []server.Route{
		{Service: iamService, Group: groupExecuteAPI, Match: server.Match{Hosts: []string{"*" + executeAPIMarker + "*"}}, Probe: d.serves},
		{Service: iamService, Group: groupCustomDomain, Match: server.Match{Hosts: []string{"*"}}, Probe: d.serves},
	}
	// Route-level authorization (JWT) is enforced by the data plane itself.
	for i := range routes {
		routes[i].Codec, routes[i].Public = invocationCodec{}, server.Always
	}

	return routes
}

// IAMService is execute-api, the IAM service prefix of API invocation.
func (*DataPlane) IAMService() string { return iamService }

// iamService is the IAM service prefix and SigV4 signing name of API
// invocation.
const iamService = "execute-api"

// OperationName is empty: an API invocation is not a management event.
func (*DataPlane) OperationName(*http.Request) string { return "" }

// ServeHTTP forwards the request to the driver and writes its response.
func (d *DataPlane) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	tgt, _, err := d.resolve(r)
	if err != nil {
		invocationCodec{}.WriteError(w, r, err)
		return
	}

	if tgt.apiID == "" {
		writeErrorMessage(w, cerrors.PermissionDenied, "Forbidden")
		return
	}

	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxBodyBytes))
	if err != nil {
		writeMessage(w, errorTable().Reasons[awsjson.ReasonTooLarge].Status, "Request Entity Too Large")
		return
	}

	out, err := d.ag.InvokeAPI(r.Context(), &driver.InvokeInput{
		APIID: tgt.apiID, Method: r.Method, Path: tgt.path, Stage: tgt.stage, RawQuery: r.URL.RawQuery,
		Headers: withHost(r), Body: body, SourceIP: clientIP(r.RemoteAddr),
		Host: r.Host, Protocol: r.Proto, UserAgent: r.UserAgent(),
	})
	if err != nil {
		writeErrorMessage(w, cerrors.Internal, "Internal Server Error")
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

// invocationCodec writes a refused invocation the way an HTTP API does, with a
// bare message.
type invocationCodec struct{}

// WriteError answers a call the gateway refuses.
func (invocationCodec) WriteError(w http.ResponseWriter, _ *http.Request, err error) {
	status := awsjson.RESTErrors().Resolve(err).Status
	writeMessage(w, status, http.StatusText(status))
}

// WriteNotImplemented answers an invocation cloudemu does not have.
func (c invocationCodec) WriteNotImplemented(w http.ResponseWriter, r *http.Request) {
	c.WriteError(w, r, wire.NotImplementedError(r))
}

func writeErrorMessage(w http.ResponseWriter, code cerrors.Code, msg string) {
	writeMessage(w, errorTable().Codes[code].Status, msg)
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
