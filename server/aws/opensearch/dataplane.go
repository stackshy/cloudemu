package opensearch

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"regexp"
	"slices"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire/awsauthz"
	"github.com/stackshy/cloudemu/v2/server/wire/awsquery"
	"github.com/stackshy/cloudemu/v2/server/wire/sigv4"
	"github.com/stackshy/cloudemu/v2/services/opensearch/driver"
	"github.com/stackshy/cloudemu/v2/services/opensearch/searchengine"
)

// This file is the data plane of OpenSearch Service domains: the OpenSearch
// REST API a domain serves at its own endpoint. A request reaches a domain
//
//   - by Host, the domain's Endpoint
//     (search-<name>-<id>.<region>.es.amazonaws.com, or vpc-...), or
//   - by path, /_opensearch/<region>/<name>/..., for clients that only take a
//     base URL.
//
// The routes are in dataplane_routes.go. An API, parameter or query the
// emulator does not implement answers 501 with an OpenSearch error body.

const (
	// endpointRoot is the path form of a domain endpoint. An S3 bucket name
	// cannot start with "_", so it never shadows a bucket.
	endpointRoot = "/_opensearch/"

	iamServiceName = "es"

	// maxDataBody is the larger of the two HTTP payload limits of the service.
	maxDataBody = 100 << 20

	contentTypeUTF8 = "application/json; charset=UTF-8"
	contentTypeText = "text/plain; charset=UTF-8"
)

var (
	endpointHostPattern = regexp.MustCompile(`^(?:search|vpc)-[a-z0-9-]+\.([a-z]{2}(?:-[a-z]+)+-\d)\.es\.amazonaws\.com$`)
	regionPattern       = regexp.MustCompile(`^[a-z]{2}(?:-[a-z]+)+-\d$`)

	// foreignHostPattern matches the hosts whose paths are the caller's own keys
	// and routes: S3 virtual-hosted buckets, API Gateway and Lambda URLs.
	foreignHostPattern = regexp.MustCompile(`\.s3[.-]|\.s3$|\.execute-api\.|\.lambda-url\.`)
)

// dataBackend is the AWS-specific data-plane surface of the OpenSearch
// provider. It is not part of the driver interface, so NewDataPlane
// type-asserts for it.
type dataBackend interface {
	Region() string
	DomainForHost(host string) (name string, ok bool)
	Cluster(ctx context.Context, domainName string) (*searchengine.Cluster, error)
	RecordRequest(ctx context.Context, domainName string, status int)
}

// DataPlane serves the OpenSearch REST API of the domains.
type DataPlane struct {
	backend dataBackend
	routes  map[routeKey]endpoint
}

// NewDataPlane returns the data-plane handler for d, and false when d has no
// data plane.
func NewDataPlane(d driver.OpenSearch) (*DataPlane, bool) {
	backend, ok := d.(dataBackend)
	if !ok {
		return nil, false
	}

	return &DataPlane{backend: backend, routes: dataRoutes()}, true
}

func hostOf(r *http.Request) string {
	host := strings.ToLower(r.Host)
	if h, _, err := net.SplitHostPort(host); err == nil {
		return h
	}

	return host
}

// target is the domain endpoint a request addresses.
type target struct {
	region string
	host   string // set for the Host form
	domain string // set for the path form
	path   string // the escaped path below the endpoint
}

// parseTarget reports the endpoint r addresses, and false for a request that
// is not for a domain endpoint.
func parseTarget(r *http.Request) (target, bool) {
	host := hostOf(r)

	if m := endpointHostPattern.FindStringSubmatch(host); m != nil {
		return target{region: m[1], host: host, path: escapedPath(r)}, true
	}

	rest, ok := strings.CutPrefix(escapedPath(r), endpointRoot)
	if !ok || r.Header.Get("X-Amz-Target") != "" || foreignHostPattern.MatchString(host) {
		return target{}, false
	}

	if svc := signedService(r); svc != "" && svc != iamServiceName {
		return target{}, false
	}

	region, rest, _ := strings.Cut(rest, "/")
	domain, rest, _ := strings.Cut(rest, "/")

	if !regionPattern.MatchString(region) || domain == "" {
		return target{}, false
	}

	return target{region: region, domain: domain, path: "/" + rest}, true
}

func signedService(r *http.Request) string {
	if svc := sigv4.Service(r); svc != "" {
		return svc
	}

	return awsquery.CredentialScopeService(r.Header.Get("Authorization"))
}

// EndpointRegion returns the region of the domain endpoint a request
// addresses, or "" for any other request. Data-plane clients often send basic
// or no authentication, so the endpoint is what names the region.
func EndpointRegion(r *http.Request) string {
	t, _ := parseTarget(r)

	return t.region
}

// Matches claims the requests addressed to a domain endpoint.
func (*DataPlane) Matches(r *http.Request) bool {
	_, ok := parseTarget(r)

	return ok
}

// domainOf resolves the domain a target names in this backend's region.
func (d *DataPlane) domainOf(t *target) (string, bool) {
	if t.region != d.backend.Region() {
		return "", false
	}

	if t.host == "" {
		return t.domain, true
	}

	return d.backend.DomainForHost(t.host)
}

// IAMService returns the IAM service prefix of the operations this handler
// serves.
func (*DataPlane) IAMService() string { return iamServiceName }

// httpAction is the IAM action of an HTTP method, or "" for a method the data
// plane does not serve.
func httpAction(method string) string {
	switch method {
	case http.MethodGet:
		return "es:ESHttpGet"
	case http.MethodHead:
		return "es:ESHttpHead"
	case http.MethodPost:
		return "es:ESHttpPost"
	case http.MethodPut:
		return "es:ESHttpPut"
	case http.MethodDelete:
		return "es:ESHttpDelete"
	case http.MethodPatch:
		return "es:ESHttpPatch"
	default:
		return ""
	}
}

// IAMChecks names the es:ESHttp* action of the request on
// arn:aws:es:<region>:<account>:domain/<name>/<path>. It does not know a
// request that ServeHTTP rejects for its method or domain.
func (d *DataPlane) IAMChecks(r *http.Request, s awsauthz.Scope) (checks []awsauthz.Check, ok bool) {
	t, ok := parseTarget(r)
	action := httpAction(r.Method)

	if !ok || action == "" {
		return nil, false
	}

	domain, ok := d.domainOf(&t)
	if !ok {
		return nil, false
	}

	arn := "arn:" + s.Partition + ":es:" + t.region + ":" + s.AccountID + ":domain/" + domain +
		"/" + strings.Join(splitPath(t.path), "/")

	return awsauthz.Single(action, arn), true
}

// writeMessage writes the {"Message": ...} body of an error the service itself
// returns before a request reaches the cluster.
func writeMessage(w http.ResponseWriter, status int, msg string) {
	w.Header().Set("Content-Type", contentTypeJSON)
	w.WriteHeader(status)

	_ = json.NewEncoder(w).Encode(struct {
		Message string `json:"Message"`
	}{msg})
}

// WriteAuthError renders an authentication failure of the auth gate.
func (*DataPlane) WriteAuthError(w http.ResponseWriter, _ *http.Request, status int, _, msg string) {
	writeMessage(w, status, msg)
}

// WriteAccessDenied renders an IAM denial.
func (*DataPlane) WriteAccessDenied(w http.ResponseWriter, _ *http.Request, msg string) {
	writeMessage(w, http.StatusForbidden, msg)
}

// reply is the response of a data-plane action: a JSON body, or text.
type reply struct {
	status   int
	body     any
	text     string
	location string
}

func ok(body any) (*reply, error) { return &reply{status: http.StatusOK, body: body}, nil }

// restError is an error OpenSearch reports as a plain string.
func restError(status int, msg string) *reply {
	return &reply{status: status, body: map[string]any{fieldError: msg, fieldStatus: status}}
}

// ServeHTTP runs one OpenSearch REST request.
func (d *DataPlane) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	t, _ := parseTarget(r)

	domain, found := d.domainOf(&t)
	if !found {
		writeMessage(w, http.StatusNotFound, "No OpenSearch domain in "+t.region+" has this endpoint")

		return
	}

	cluster, err := d.backend.Cluster(r.Context(), domain)
	if err != nil {
		writeUnavailable(w, err)

		return
	}

	rep := d.run(w, r, cluster, splitPath(t.path))
	status := writeReply(w, r, rep)
	d.backend.RecordRequest(r.Context(), domain, status)
}

// writeUnavailable reports why a domain does not serve requests.
func writeUnavailable(w http.ResponseWriter, err error) {
	var (
		apiErr *driver.APIError
		engErr *searchengine.Error
	)

	switch {
	case errors.As(err, &engErr):
		writeMessage(w, engErr.Status, engErr.Reason)
	case errors.As(err, &apiErr) && apiErr.Exception == driver.ExDependencyFailure:
		writeMessage(w, http.StatusServiceUnavailable, cerrors.Message(err))
	case errors.As(err, &apiErr) && apiErr.Exception == driver.ExResourceNotFound:
		writeMessage(w, http.StatusNotFound, cerrors.Message(err))
	default:
		writeMessage(w, http.StatusBadRequest, cerrors.Message(err))
	}
}

// run routes the request and turns an error into its reply.
func (d *DataPlane) run(w http.ResponseWriter, r *http.Request, cluster *searchengine.Cluster, segs []string) *reply {
	key, c, err := parseRoute(segs)
	if err != nil {
		return errorReply(err)
	}

	ep, known := d.routes[key]
	if !known {
		return errorReply(searchengine.Unsupported("the API [%s]", key.api))
	}

	action := ep.methods[r.Method]
	if action == nil {
		allowed := make([]string, 0, len(ep.methods))
		for m := range ep.methods {
			allowed = append(allowed, m)
		}

		slices.Sort(allowed)
		w.Header().Set("Allow", strings.Join(allowed, ","))

		return restError(http.StatusMethodNotAllowed, "Incorrect HTTP method for uri ["+r.URL.Path+"] and method ["+r.Method+
			"], allowed: ["+strings.Join(allowed, ", ")+"]")
	}

	c.cluster, c.method, c.query = cluster, r.Method, r.URL.Query()

	if err = ep.checkParams(c.query); err != nil {
		return errorReply(err)
	}

	body, rejected := readBody(w, r)
	if rejected != nil {
		return rejected
	}

	c.body = body

	rep, err := action(c)
	if err != nil {
		return errorReply(err)
	}

	return rep
}

func errorReply(err error) *reply {
	var e *searchengine.Error
	if errors.As(err, &e) {
		return &reply{status: e.Status, body: e.Body()}
	}

	return restError(http.StatusInternalServerError, err.Error())
}

// readBody reads the request body, unpacking gzip. A body it cannot accept
// yields the reply to send.
func readBody(w http.ResponseWriter, r *http.Request) (body []byte, rejected *reply) {
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxDataBody))
	if err == nil && strings.EqualFold(strings.TrimSpace(r.Header.Get("Content-Encoding")), "gzip") {
		raw, err = gunzip(raw)
	}

	var tooLarge *http.MaxBytesError

	switch {
	case errors.As(err, &tooLarge):
		return nil, restError(http.StatusRequestEntityTooLarge, "Request size exceeded the limit of the domain")
	case err != nil:
		return nil, restError(http.StatusBadRequest, "failed to read the request body: "+err.Error())
	case len(raw) == 0:
		return nil, nil
	}

	media, _, _ := strings.Cut(r.Header.Get("Content-Type"), ";")

	switch strings.ToLower(strings.TrimSpace(media)) {
	case contentTypeJSON, "application/x-ndjson":
		return raw, nil
	default:
		return nil, restError(http.StatusNotAcceptable, "Content-Type header ["+r.Header.Get("Content-Type")+"] is not supported")
	}
}

func gunzip(raw []byte) ([]byte, error) {
	if len(raw) == 0 {
		return raw, nil
	}

	zr, err := gzip.NewReader(bytes.NewReader(raw))
	if err != nil {
		return nil, err
	}

	out, err := io.ReadAll(io.LimitReader(zr, maxDataBody+1))
	if err == nil && len(out) > maxDataBody {
		return nil, &http.MaxBytesError{Limit: maxDataBody}
	}

	return out, err
}

// writeReply writes a reply and returns the status sent.
func writeReply(w http.ResponseWriter, r *http.Request, rep *reply) int {
	if rep.location != "" {
		w.Header().Set("Location", rep.location)
	}

	if rep.body == nil {
		w.Header().Set("Content-Type", contentTypeText)
		w.WriteHeader(rep.status)

		_, _ = io.WriteString(w, rep.text) //nolint:gosec // G705: a text/plain table, not an HTML sink

		return rep.status
	}

	raw, err := encodeBody(r, rep.body)
	if err != nil {
		rep.status = http.StatusInternalServerError
		raw, _ = json.Marshal(map[string]any{fieldError: err.Error(), fieldStatus: rep.status})
	}

	w.Header().Set("Content-Type", contentTypeUTF8)
	w.WriteHeader(rep.status)

	_, _ = w.Write(raw) //nolint:gosec // G705: a JSON body, not an HTML sink

	return rep.status
}

// encodeBody renders a JSON body with the filter_path and pretty parameters
// applied.
func encodeBody(r *http.Request, body any) ([]byte, error) {
	q := r.URL.Query()

	var buf bytes.Buffer

	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)

	if err := enc.Encode(body); err != nil {
		return nil, err
	}

	if filter := q.Get("filter_path"); filter != "" {
		var err error
		if buf, err = filterBody(&buf, filter); err != nil {
			return nil, err
		}
	}

	if q.Has("pretty") && q.Get("pretty") != "false" {
		var pretty bytes.Buffer
		if err := json.Indent(&pretty, buf.Bytes(), "", "  "); err != nil {
			return nil, err
		}

		return pretty.Bytes(), nil
	}

	return bytes.TrimRight(buf.Bytes(), "\n"), nil
}

func filterBody(buf *bytes.Buffer, filter string) (bytes.Buffer, error) {
	var includes, excludes []string

	for p := range strings.SplitSeq(filter, ",") {
		if ex, isExclude := strings.CutPrefix(p, "-"); isExclude {
			excludes = append(excludes, ex)
		} else {
			includes = append(includes, p)
		}
	}

	var (
		out bytes.Buffer
		v   any
	)

	dec := json.NewDecoder(buf)
	dec.UseNumber()

	if err := dec.Decode(&v); err != nil {
		return out, err
	}

	if obj, isObject := v.(map[string]any); isObject {
		v = searchengine.FilterResponse(obj, includes, excludes)
	}

	enc := json.NewEncoder(&out)
	enc.SetEscapeHTML(false)

	return out, enc.Encode(v)
}
