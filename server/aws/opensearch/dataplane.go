package opensearch

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"io"
	"maps"
	"net"
	"net/http"
	"regexp"
	"slices"
	"strings"

	"github.com/stackshy/cloudemu/v2/internal/pathfilter"
	"github.com/stackshy/cloudemu/v2/server"
	"github.com/stackshy/cloudemu/v2/server/wire/awsauthz"
	"github.com/stackshy/cloudemu/v2/server/wire/awsjson"
	"github.com/stackshy/cloudemu/v2/server/wire/awsquery"
	"github.com/stackshy/cloudemu/v2/server/wire/sigv4"
	"github.com/stackshy/cloudemu/v2/services/opensearch/driver"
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

// DataPlane serves the OpenSearch REST API of the domains.
type DataPlane struct {
	os     driver.OpenSearch
	routes map[routeKey]endpoint
}

// NewDataPlane returns the data-plane handler for d.
func NewDataPlane(d driver.OpenSearch) *DataPlane {
	return &DataPlane{os: d, routes: dataRoutes()}
}

func hostOf(r *http.Request) string {
	host := strings.ToLower(r.Host)
	if h, _, err := net.SplitHostPort(host); err == nil {
		return h
	}

	return host
}

// target is the domain endpoint a request addresses, by its host or by the name
// of the domain in the path.
type target struct {
	driver.DomainEndpoint
	base string // the path of the endpoint, "" for one with its own host
	path string // the escaped path below the endpoint
}

// parseTarget reports the endpoint r addresses, and false for a request that
// is not for a domain endpoint.
func parseTarget(r *http.Request) (target, bool) {
	host := hostOf(r)

	if m := endpointHostPattern.FindStringSubmatch(host); m != nil {
		return target{DomainEndpoint: driver.DomainEndpoint{Region: m[1], Host: host}, path: escapedPath(r)}, true
	}

	rest, ok := strings.CutPrefix(escapedPath(r), endpointRoot)
	if !ok || r.Header.Get("X-Amz-Target") != "" || foreignHostPattern.MatchString(host) {
		return target{}, false
	}

	if svc := signedService(r); svc != "" && svc != signingName {
		return target{}, false
	}

	region, rest, _ := strings.Cut(rest, "/")
	domain, rest, _ := strings.Cut(rest, "/")

	if !regionPattern.MatchString(region) || domain == "" {
		return target{}, false
	}

	return target{
		DomainEndpoint: driver.DomainEndpoint{Region: region, Name: domain},
		base:           endpointRoot + region + "/" + domain, path: "/" + rest,
	}, true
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

	return t.Region
}

// Routes declares the domain endpoints, by host and by path.
func (*DataPlane) Routes() []server.Route {
	return server.WithCodec(awsjson.RESTMessage(dataErrors()), []server.Route{
		{
			Service: signingName, Owns: claimsEndpoint,
			Match: server.Match{Hosts: []string{"search-*.es.amazonaws.com", "vpc-*.es.amazonaws.com"}},
		},
		{Service: signingName, Owns: claimsEndpoint, Match: server.Match{PathPrefix: endpointRoot}},
	})
}

// claimsEndpoint reports whether r is addressed to a domain endpoint.
func claimsEndpoint(r *http.Request) bool {
	_, ok := parseTarget(r)

	return ok
}

// IAMService returns the IAM service prefix of the operations this handler
// serves.
func (*DataPlane) IAMService() string { return signingName }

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

	domain, err := d.os.FindDomain(r.Context(), t.DomainEndpoint)
	if err != nil {
		return nil, false
	}

	arn := "arn:" + s.Partition + ":es:" + t.Region + ":" + s.AccountID + ":domain/" + domain +
		"/" + strings.Join(splitPath(t.path), "/")

	return awsauthz.Single(action, arn), true
}

// reply is the response of a data-plane action: a JSON body, or text.
type reply struct {
	status   int
	body     any
	text     string
	location string
}

func ok(body any) (*reply, error) { return &reply{status: http.StatusOK, body: body}, nil }

// ServeHTTP runs one OpenSearch REST request.
func (d *DataPlane) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	t, _ := parseTarget(r)

	domain, err := d.os.FindDomain(r.Context(), t.DomainEndpoint)
	if err != nil {
		writeDataErr(w, r, err)

		return
	}

	rep, err := d.run(w, r, domain, &t)
	if err != nil {
		writeDataErr(w, r, err)

		return
	}

	writeReply(w, r, rep)
}

// run makes the one call to the backend that the request asks for, which is
// RefuseRequest when it has no such call.
func (d *DataPlane) run(w http.ResponseWriter, r *http.Request, domain string, t *target) (*reply, error) {
	c := &call{os: d.os, domain: domain, base: t.base, query: r.URL.Query(), accept: r.Header.Get("Accept")}

	action, err := d.route(w, r, c, splitPath(t.path))
	if err != nil {
		return c.refuse(r.Context(), err)
	}

	return action(r.Context(), c)
}

// route finds the action of a request and reads its input into c.
func (d *DataPlane) route(w http.ResponseWriter, r *http.Request, c *call, segs []string) (action, error) {
	key, index, id, err := parseRoute(segs)
	if err != nil {
		return nil, err
	}

	ep, known := d.routes[key]
	if !known {
		return nil, driver.Unsupported("the API [%s]", key.api)
	}

	act := ep.methods[r.Method]
	if act == nil {
		return nil, wrongMethod(r, slices.Sorted(maps.Keys(ep.methods)))
	}

	if perr := ep.checkParams(c.query); perr != nil {
		return nil, perr
	}

	c.index, c.id = index, id
	c.body, err = readBody(w, r)

	return act, err
}

// readBody reads the request body, unpacking gzip.
func readBody(w http.ResponseWriter, r *http.Request) ([]byte, error) {
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxDataBody))
	if err == nil && strings.EqualFold(strings.TrimSpace(r.Header.Get("Content-Encoding")), "gzip") {
		raw, err = gunzip(raw)
	}

	if err != nil {
		return nil, unreadableBody(err)
	}

	if len(raw) == 0 {
		return nil, nil
	}

	media, _, _ := strings.Cut(r.Header.Get("Content-Type"), ";")

	switch strings.ToLower(strings.TrimSpace(media)) {
	case contentTypeJSON, "application/x-ndjson":
		return raw, nil
	default:
		return nil, unsupportedMedia(r)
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

	return io.ReadAll(http.MaxBytesReader(nil, io.NopCloser(zr), maxDataBody))
}

// writeReply writes a reply.
func writeReply(w http.ResponseWriter, r *http.Request, rep *reply) {
	if rep.location != "" {
		w.Header().Set("Location", rep.location)
	}

	if rep.body == nil {
		w.Header().Set("Content-Type", contentTypeText)
		w.WriteHeader(rep.status)

		_, _ = io.WriteString(w, rep.text) //nolint:gosec // G705: a text/plain table, not an HTML sink

		return
	}

	raw, err := encodeBody(r, rep.body)
	if err != nil {
		awsjson.WriteRESTMessage(w, dataErrors(), err)

		return
	}

	w.Header().Set("Content-Type", contentTypeUTF8)
	w.WriteHeader(rep.status)

	_, _ = w.Write(raw) //nolint:gosec // G705: a JSON body, not an HTML sink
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

	switch t := v.(type) {
	case map[string]any:
		v = pathfilter.Response(t, includes, excludes)
	case []any:
		v = pathfilter.ResponseList(t, includes, excludes)
	}

	enc := json.NewEncoder(&out)
	enc.SetEscapeHTML(false)

	return out, enc.Encode(v)
}
