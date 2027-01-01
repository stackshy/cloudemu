package server_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	awssdk "github.com/aws/aws-sdk-go-v2/aws"
	v4 "github.com/aws/aws-sdk-go-v2/aws/signer/v4"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/servetest"
	"github.com/stackshy/cloudemu/v2/providers/kubernetes"
	ocmprovider "github.com/stackshy/cloudemu/v2/providers/openshift/ocm"
	"github.com/stackshy/cloudemu/v2/server"
	awsserver "github.com/stackshy/cloudemu/v2/server/aws"
	azureserver "github.com/stackshy/cloudemu/v2/server/azure"
	gcpserver "github.com/stackshy/cloudemu/v2/server/gcp"
	k8sserver "github.com/stackshy/cloudemu/v2/server/kubernetes"
	ociserver "github.com/stackshy/cloudemu/v2/server/oci"
	ocmserver "github.com/stackshy/cloudemu/v2/server/openshift/ocm"
	iamdriver "github.com/stackshy/cloudemu/v2/services/iam/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

// routed is a handler that declares the routes it is given.
type routed struct {
	name   string
	routes []server.Route
}

func (*routed) ServeHTTP(http.ResponseWriter, *http.Request) {}
func (h *routed) Routes() []server.Route                     { return h.routes }

// other is a second handler type, so an overlap error can name two types.
type other struct{ routed }

func route(service string, m server.Match) server.Route {
	return server.Route{Service: service, Match: m}
}

func owns(fn func(*http.Request) bool) server.Route {
	return server.Route{Service: "owns", Owns: fn}
}

func newRouter(t *testing.T, hs ...*routed) *server.Router {
	t.Helper()

	list := make([]server.Handler, len(hs))
	for i, h := range hs {
		list[i] = h
	}

	rt, err := server.NewRouter(list)
	require.NoError(t, err)

	return rt
}

type probe struct {
	name   string
	method string
	target string
	header map[string]string
	form   url.Values
	want   string
}

func (p *probe) request() *http.Request {
	method := p.method
	if method == "" {
		method = http.MethodGet
	}

	r := httptest.NewRequestWithContext(context.Background(), method, p.target, http.NoBody)
	for k, v := range p.header {
		if k == "Host" {
			r.Host = v
			continue
		}

		r.Header.Set(k, v)
	}

	if p.form != nil {
		r.Form = p.form
	}

	return r
}

func checkProbes(t *testing.T, rt *server.Router, probes []probe) {
	t.Helper()

	for i := range probes {
		p := &probes[i]
		t.Run(p.name, func(t *testing.T) {
			_, rte, h := rt.Resolve(p.request())

			got := "<nil>"
			if h != nil {
				got = nameOf(h)

				require.NotNil(t, rte)
			}

			assert.Equal(t, p.want, got)
		})
	}
}

func nameOf(h server.Handler) string {
	switch v := h.(type) {
	case *routed:
		return v.name
	case *other:
		return v.name
	default:
		return "?"
	}
}

func sigV4(service string) string {
	return "AWS4-HMAC-SHA256 Credential=AKID/20260101/us-east-1/" + service +
		"/aws4_request, SignedHeaders=host;x-amz-date, Signature=00"
}

// TestRouterResolveTiers checks that each tier beats the ones after it and
// that, inside a tier, the more specific route wins whatever the order of
// declaration.
func TestRouterResolveTiers(t *testing.T) {
	always := func(*http.Request) bool { return true }
	hasX := func(r *http.Request) bool { return r.Header.Get("X-Owned") != "" }

	rt := newRouter(t,
		&routed{name: "catchall", routes: []server.Route{{Service: "catchall", Catchall: true, Owns: always}}},
		&routed{name: "owns", routes: []server.Route{owns(hasX)}},
		&routed{name: "path", routes: []server.Route{route("path", server.Match{PathPrefix: "/"})}},
		&routed{name: "arm", routes: []server.Route{route("arm", server.Match{ARM: &server.ARMType{Namespace: "Microsoft.Network"}})}},
		&routed{name: "arm-type", routes: []server.Route{route("arm", server.Match{
			ARM: &server.ARMType{Namespace: "Microsoft.Network", Type: "virtualNetworks"},
		})}},
		&routed{name: "signing", routes: []server.Route{route("sqs", server.Match{SigningName: "sqs"})}},
		&routed{name: "target", routes: []server.Route{route("dynamodb", server.Match{TargetPrefix: "DynamoDB_"})}},
		&routed{name: "version", routes: []server.Route{route("ec2", server.Match{QueryVersion: "2016-11-15"})}},
		&routed{name: "wildcard-host", routes: []server.Route{route("blob", server.Match{Hosts: []string{"*.blob.example"}})}},
		&routed{name: "exact-host", routes: []server.Route{route("blob", server.Match{Hosts: []string{"Special.Blob.Example"}})}},
	)

	nsPath := "/subscriptions/s/resourceGroups/g/providers/Microsoft.Network"

	checkProbes(t, rt, []probe{
		{name: "host beats every other tier", target: "/providers/Microsoft.Network/x",
			header: map[string]string{"Host": "acct.blob.example:443", "X-Amz-Target": "DynamoDB_20120810.GetItem"}, want: "wildcard-host"},
		{name: "exact host beats wildcard", target: "/", header: map[string]string{"Host": "special.blob.example"}, want: "exact-host"},
		{name: "wildcard needs a label", target: "/x", header: map[string]string{"Host": "blob.example"}, want: "path"},
		{name: "signing name", target: "/x",
			header: map[string]string{"Authorization": sigV4("sqs"), "X-Amz-Date": "20260101T000000Z"}, want: "signing"},
		{name: "target prefix", target: nsPath + "/virtualNetworks/v",
			header: map[string]string{"X-Amz-Target": "DynamoDB_20120810.GetItem"}, want: "target"},
		{name: "query version from the URL", target: "/?Action=DescribeRegions&Version=2016-11-15", want: "version"},
		{name: "query version from a parsed form", method: http.MethodPost, target: "/",
			form: url.Values{"Version": {"2016-11-15"}}, want: "version"},
		{name: "arm type beats namespace", target: nsPath + "/virtualNetworks/v", want: "arm-type"},
		{name: "arm is case-insensitive", target: strings.ToLower(nsPath) + "/VIRTUALNETWORKS/v", want: "arm-type"},
		{name: "arm namespace alone", target: nsPath + "/networkSecurityGroups/n", want: "arm"},
		{name: "arm counts a double slash as one", target: "/subscriptions/s/resourceGroups/g/providers/Microsoft.Network//virtualNetworks/v", want: "arm-type"},
		{name: "arm reads the innermost pair", target: nsPath + "/virtualNetworks/v/providers/Microsoft.Insights/x", want: "path"},
		{name: "path beats owns", target: "/x", header: map[string]string{"X-Owned": "1"}, want: "path"},
	})

	rt = newRouter(t,
		&routed{name: "catchall", routes: []server.Route{{Service: "catchall", Catchall: true, Owns: always}}},
		&routed{name: "owns-1", routes: []server.Route{owns(hasX)}},
		&routed{name: "owns-2", routes: []server.Route{owns(always)}},
	)

	checkProbes(t, rt, []probe{
		{name: "owns in declared order", target: "/x", header: map[string]string{"X-Owned": "1"}, want: "owns-1"},
		{name: "second owns", target: "/x", want: "owns-2"},
	})

	rt = newRouter(t, &routed{name: "catchall", routes: []server.Route{{Service: "catchall", Catchall: true, Owns: always}}})
	checkProbes(t, rt, []probe{{name: "catch-all last", target: "/anything", want: "catchall"}})

	rt = newRouter(t, &routed{name: "path", routes: []server.Route{route("path", server.Match{PathPrefix: "/a/"})}})
	checkProbes(t, rt, []probe{{name: "unknown", target: "/b", want: "<nil>"}})
}

// TestRouterGRPCService checks that a gRPC call reaches only the route of its
// service, and an HTTP request to the same path never does.
func TestRouterGRPCService(t *testing.T) {
	rt := newRouter(t,
		&routed{name: "path", routes: []server.Route{route("path", server.Match{PathPrefix: "/"})}},
		&routed{name: "grpc", routes: []server.Route{route("grpc", server.Match{GRPCService: "a.v1.Tables"})}},
	)

	for _, tt := range []struct{ service, want string }{{"a.v1.Tables", "grpc"}, {"a.v1.Other", "<nil>"}, {"", "path"}} {
		r := httptest.NewRequest(http.MethodPost, "/a.v1.Tables/Create", http.NoBody)
		if tt.service != "" {
			r = r.WithContext(server.WithGRPCCall(r.Context(), server.GRPCCall{Service: tt.service, Method: "Create"}))
		}

		got := "<nil>"
		if _, _, h := rt.Resolve(r); h != nil {
			got = nameOf(h)
		}

		assert.Equal(t, tt.want, got, "service %q", tt.service)
	}
}

// TestRouterARMNestedTypes checks that a nested ARM type matches the type
// segments between resource names, case-insensitively, and beats its parent
// type.
func TestRouterARMNestedTypes(t *testing.T) {
	arm := func(name string, types ...string) *routed {
		return &routed{name: name, routes: server.ARMRoutes("Microsoft.DocumentDB", nil, types...)}
	}

	rt := newRouter(t, arm("account", "databaseAccounts", "locations"), arm("sql", "databaseAccounts/sqlDatabases"))
	base := "/subscriptions/s/resourceGroups/g/providers/Microsoft.DocumentDB/databaseAccounts"

	checkProbes(t, rt, []probe{
		{name: "nested type", target: base + "/a1/sqlDatabases/d1/containers/c1", want: "sql"},
		{name: "nested collection", target: base + "/a1/SQLDATABASES", want: "sql"},
		{name: "another child", target: base + "/a1/mongodbDatabases/d1", want: "account"},
		{name: "parent resource", target: base + "/a1", want: "account"},
		{name: "child name in the type slot", target: base + "/sqlDatabases", want: "account"},
		{name: "second type", target: "/subscriptions/s/providers/Microsoft.DocumentDB/locations/l1", want: "account"},
	})
}

// TestRouterHostPatterns checks that a * in a host pattern matches one or
// more characters anywhere, and that an exact host or a longer pattern wins.
func TestRouterHostPatterns(t *testing.T) {
	rt := newRouter(t,
		&routed{name: "any", routes: []server.Route{route("any", server.Match{Hosts: []string{"*"}})}},
		&routed{name: "invoke", routes: []server.Route{route("invoke", server.Match{Hosts: []string{"*.execute-api.*"}})}},
		&routed{name: "exact", routes: []server.Route{route("exact", server.Match{Hosts: []string{"x1.execute-api.localhost"}})}},
	)

	checkProbes(t, rt, []probe{
		{name: "pattern in the middle", target: "/", header: map[string]string{"Host": "a1.execute-api.us-east-1.amazonaws.com"}, want: "invoke"},
		{name: "port ignored", target: "/", header: map[string]string{"Host": "a1.Execute-API.localhost:4566"}, want: "invoke"},
		{name: "exact beats pattern", target: "/", header: map[string]string{"Host": "x1.execute-api.localhost"}, want: "exact"},
		{name: "star needs a character before", target: "/", header: map[string]string{"Host": ".execute-api.localhost"}, want: "any"},
		{name: "star needs a character after", target: "/", header: map[string]string{"Host": "a1.execute-api."}, want: "any"},
	})
}

// TestRouterGroups checks that the members of a group are tried in declared
// order, that a member's Owns and Probe both decide, that a fallback member
// takes the rest, and that a group no member claims lets routing go on.
func TestRouterGroups(t *testing.T) {
	keys := server.Match{Hosts: []string{"*.invoke.example"}}
	hasA := func(r *http.Request) bool { return r.Header.Get("X-A") != "" }
	hasB := func(r *http.Request) bool { return r.Header.Get("X-B") != "" }
	notGet := func(r *http.Request) bool { return r.Method != http.MethodGet }

	rt := newRouter(t,
		&routed{name: "a", routes: []server.Route{{Service: "a", Match: keys, Group: "g", Probe: hasA}}},
		&routed{name: "b", routes: []server.Route{{Service: "b", Match: keys, Group: "g", Owns: notGet, Probe: hasB}}},
		&routed{name: "c", routes: []server.Route{{Service: "c", Match: keys, Group: "g"}}},
		&routed{name: "d", routes: []server.Route{{Service: "d", Match: server.Match{Hosts: []string{"*"}}, Group: "h", Probe: hasB}}},
		&routed{name: "path", routes: []server.Route{route("path", server.Match{PathPrefix: "/"})}},
	)

	host := "api.invoke.example"

	checkProbes(t, rt, []probe{
		{name: "first member's probe", target: "/", header: map[string]string{"Host": host, "X-A": "1", "X-B": "1"}, want: "a"},
		{name: "second member", method: http.MethodPost, target: "/", header: map[string]string{"Host": host, "X-B": "1"}, want: "b"},
		{name: "owns narrows a member", target: "/", header: map[string]string{"Host": host, "X-B": "1"}, want: "c"},
		{name: "fallback", target: "/", header: map[string]string{"Host": host}, want: "c"},
		{name: "group without fallback", target: "/", header: map[string]string{"Host": "other.example", "X-B": "1"}, want: "d"},
		{name: "declined group goes on", target: "/", header: map[string]string{"Host": "other.example"}, want: "path"},
	})

	_, err := server.NewRouter([]server.Handler{&routed{name: "p", routes: []server.Route{
		{Service: "p", Match: keys, Probe: hasA},
	}}})
	require.ErrorIs(t, err, server.ErrBadRoute, "a probe outside a group")

	_, err = server.NewRouter([]server.Handler{
		&routed{name: "a", routes: []server.Route{{Service: "a", Match: keys, Group: "g", Probe: hasA}}},
		&routed{name: "b", routes: []server.Route{{Service: "b", Match: server.Match{Hosts: []string{"*.other.example"}}, Group: "g"}}},
	})
	require.ErrorIs(t, err, server.ErrBadRoute, "members declare the same keys")
}

// TestRouterTemplates checks template segments, prefixes, methods and query
// keys, and that the most specific path wins whatever the declared order.
func TestRouterTemplates(t *testing.T) {
	rt := newRouter(t,
		&routed{name: "rest", routes: []server.Route{route("t", server.Match{Template: "/v1/**"})}},
		&routed{name: "middle-rest", routes: []server.Route{route("t", server.Match{Template: "/auth/**/token"})}},
		&routed{name: "var", routes: []server.Route{route("t", server.Match{Template: "/v1/projects/{p}"})}},
		&routed{name: "literal", routes: []server.Route{route("t", server.Match{Template: "/v1/projects/special"})}},
		&routed{name: "optional", routes: []server.Route{route("t", server.Match{Template: "/v2/things/{id?}/{sub?}"})}},
		&routed{name: "get-only", routes: []server.Route{route("t", server.Match{Template: "/v3/items", Methods: []string{http.MethodGet}})}},
		&routed{name: "query", routes: []server.Route{route("t", server.Match{Template: "/v3/items", Query: map[string]string{"alt": "media"}})}},
		&routed{name: "flag", routes: []server.Route{route("t", server.Match{Template: "/v3/items", Query: map[string]string{"upload": ""}})}},
		&routed{name: "prefix", routes: []server.Route{route("t", server.Match{PathPrefix: "/api/x"})}},
		&routed{name: "root", routes: []server.Route{route("t", server.Match{Template: "/"})}},
	)

	checkProbes(t, rt, []probe{
		{name: "literal beats var", target: "/v1/projects/special", want: "literal"},
		{name: "var", target: "/v1/projects/p1", want: "var"},
		{name: "var needs a segment", target: "/v1/projects/", want: "rest"},
		{name: "rest takes the deeper path", target: "/v1/projects/p1/zones", want: "rest"},
		{name: "rest matches none", target: "/v1", want: "rest"},
		{name: "rest in the middle", target: "/auth/realms/r/token", want: "middle-rest"},
		{name: "optional none", target: "/v2/things", want: "optional"},
		{name: "optional both", target: "/v2/things/a/b/", want: "optional"},
		{name: "optional too deep", target: "/v2/things/a/b/c", want: "<nil>"},
		{name: "optional skips an empty segment", target: "/v2/things//b", want: "<nil>"},
		{name: "method filter", target: "/v3/items", want: "get-only"},
		{name: "other method falls to query routes", method: http.MethodPost, target: "/v3/items?alt=media", want: "query"},
		{name: "query routes beat the method route", target: "/v3/items?upload", want: "flag"},
		{name: "prefix is a plain string prefix", target: "/api/xyz", want: "prefix"},
		{name: "root", target: "/", want: "root"},
		{name: "no match", method: http.MethodPost, target: "/v3/items", want: "<nil>"},
	})
}

// TestRouterEscapedSlash checks that a path parameter with an escaped slash, such
// as an ARN, is one segment of a template.
func TestRouterEscapedSlash(t *testing.T) {
	rt := newRouter(t,
		&routed{name: "control", routes: []server.Route{route("t", server.Match{Template: "/flows/**"})}},
		&routed{name: "run", routes: []server.Route{route("t", server.Match{Template: "/flows/{id}/executions/{arn}"})}},
	)

	checkProbes(t, rt, []probe{
		{name: "plain", target: "/flows/f1/executions/run-1", want: "run"},
		{name: "escaped slash", target: "/flows/f1/executions/arn:aws:bedrock:flow%2Ff1%2Frun", want: "run"},
		{name: "plain slash", target: "/flows/f1/executions/a/b", want: "control"},
	})
}

// TestRouterNormalizers checks that normalizers run in order before matching
// and that Resolve returns the request they produced.
func TestRouterNormalizers(t *testing.T) {
	rewrite := func(from, to string) server.Normalizer {
		return func(r *http.Request) *http.Request {
			if r.URL.Path != from {
				return r
			}

			c := r.Clone(r.Context())
			c.URL.Path = to

			return c
		}
	}

	h := &routed{name: "b", routes: []server.Route{route("t", server.Match{Template: "/c"})}}

	rt, err := server.NewRouter([]server.Handler{h}, rewrite("/a", "/b"), rewrite("/b", "/c"))
	require.NoError(t, err)

	req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/a", http.NoBody)
	got, rte, handler := rt.Resolve(req)

	assert.Equal(t, "/c", got.URL.Path)
	assert.Equal(t, "/a", req.URL.Path, "the caller's request is not changed")
	assert.Same(t, h, handler)
	require.NotNil(t, rte)
	assert.Equal(t, "/c", rte.Match.Template)
}

// TestRouterOverlapNamesBoth checks that two routes with the same keys and a
// common method fail the build, naming both handlers and services.
func TestRouterOverlapNamesBoth(t *testing.T) {
	a := &routed{name: "a", routes: []server.Route{route("alpha", server.Match{Template: "/x/{id}", Methods: []string{http.MethodGet}})}}
	b := &other{routed{name: "b", routes: []server.Route{route("beta", server.Match{Template: "/x/{id}"})}}}

	_, err := server.NewRouter([]server.Handler{a, b})
	require.ErrorIs(t, err, server.ErrRouteOverlap)
	assert.Contains(t, err.Error(), "*server_test.routed (alpha)")
	assert.Contains(t, err.Error(), "*server_test.other (beta)")

	c := &other{routed{name: "c", routes: []server.Route{route("gamma", server.Match{Template: "/x/{id}", Methods: []string{http.MethodPut}})}}}
	_, err = server.NewRouter([]server.Handler{a, c})
	require.NoError(t, err, "disjoint methods do not overlap")

	d := &other{routed{name: "d", routes: []server.Route{route("delta", server.Match{Template: "/x/{id}", Hosts: []string{"h"}})}}}
	_, err = server.NewRouter([]server.Handler{a, d})
	require.NoError(t, err, "different keys do not overlap")
}

// TestRouterRejectsBadRoutes checks the rules NewRouter enforces.
func TestRouterRejectsBadRoutes(t *testing.T) {
	always := func(*http.Request) bool { return true }

	tests := map[string]server.Route{
		"no service":             {Match: server.Match{PathPrefix: "/"}},
		"no key":                 {Service: "s", Match: server.Match{Methods: []string{http.MethodGet}}},
		"template and prefix":    {Service: "s", Match: server.Match{PathPrefix: "/a", Template: "/a"}},
		"catch-all without owns": {Service: "s", Catchall: true},
		"arm without namespace":  {Service: "s", Match: server.Match{ARM: &server.ARMType{Type: "t"}}},
		"arm empty type segment": {Service: "s", Match: server.Match{ARM: &server.ARMType{Namespace: "n", Type: "a//b"}}},
		"relative template":      {Service: "s", Match: server.Match{Template: "a/b"}},
		"segment after optional": {Service: "s", Match: server.Match{Template: "/a/{b?}/c"}},
		"optional and rest":      {Service: "s", Match: server.Match{Template: "/a/**/{b?}"}},
		"grpc and path":          {Service: "s", Match: server.Match{GRPCService: "a.B", PathPrefix: "/"}},
		"bad segment":            {Service: "s", Match: server.Match{Template: "/a/b*"}},
		"empty segment":          {Service: "s", Match: server.Match{Template: "/a//b"}},
	}

	for name, r := range tests {
		t.Run(name, func(t *testing.T) {
			_, err := server.NewRouter([]server.Handler{&routed{name: name, routes: []server.Route{r}}})
			require.ErrorIs(t, err, server.ErrBadRoute)
		})
	}

	_, err := server.NewRouter([]server.Handler{&routed{name: "none"}})
	require.ErrorIs(t, err, server.ErrBadRoute, "a handler must declare routes")

	_, err = server.NewRouter([]server.Handler{undeclared{}})
	require.ErrorIs(t, err, server.ErrBadRoute, "a handler without Routes")

	_, err = server.NewRouter([]server.Handler{&routed{name: "ok", routes: []server.Route{{Service: "s", Owns: always}}}})
	require.NoError(t, err)
}

type undeclared struct{}

func (undeclared) Routes() []server.Route                       { return nil }
func (undeclared) ServeHTTP(http.ResponseWriter, *http.Request) {}

// countingBody counts the reads of a body.
type countingBody struct {
	io.Reader
	reads  int
	closed bool
}

func (c *countingBody) Read(p []byte) (int, error) {
	c.reads++

	return c.Reader.Read(p)
}

func (c *countingBody) Close() error {
	c.closed = true

	return nil
}

// TestPeekBodyRestoresBody checks that PeekBody returns the body, leaves it
// readable from the start, reads it only once, and puts an oversized body
// back whole.
func TestPeekBodyRestoresBody(t *testing.T) {
	const payload = "Action=CreateQueue&QueueName=q1"

	body := &countingBody{Reader: strings.NewReader(payload)}
	r := httptest.NewRequestWithContext(context.Background(), http.MethodPost, "/", http.NoBody)
	r.Body = body

	got, err := server.PeekBody(r, int64(len(payload)))
	require.NoError(t, err)
	assert.Equal(t, payload, string(got))

	reads := body.reads

	again, err := server.PeekBody(r.Clone(r.Context()), int64(len(payload)))
	require.NoError(t, err)
	assert.Equal(t, payload, string(again))
	assert.Equal(t, reads, body.reads, "the second peek reads nothing")

	rest, err := io.ReadAll(r.Body)
	require.NoError(t, err)
	assert.Equal(t, payload, string(rest), "the handler reads the whole body")

	_, err = server.PeekBody(r, int64(len(payload))-1)
	require.ErrorIs(t, err, server.ErrBodyTooLarge)

	require.NoError(t, r.Body.Close())
	assert.True(t, body.closed, "closing closes the original body")

	big := httptest.NewRequestWithContext(context.Background(), http.MethodPost, "/", bytes.NewReader([]byte(payload)))

	_, err = server.PeekBody(big, 4)
	require.ErrorIs(t, err, server.ErrBodyTooLarge)

	whole, err := io.ReadAll(big.Body)
	require.NoError(t, err)
	assert.Equal(t, payload, string(whole), "an oversized body is put back whole")

	none, err := server.PeekBody(httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/", http.NoBody), 1)
	require.NoError(t, err)
	assert.Empty(t, none)

	failing := httptest.NewRequestWithContext(context.Background(), http.MethodPost, "/", http.NoBody)
	failing.Body = io.NopCloser(io.MultiReader(strings.NewReader("ab"), errReader{}))

	_, err = server.PeekBody(failing, 10)
	require.ErrorIs(t, err, errRead)
}

var errRead = errors.New("read failed")

type errReader struct{}

func (errReader) Read([]byte) (int, error) { return 0, errRead }

// declaredServers builds every server cloudemu has, over its full set of
// drivers. Building one fails when a handler declares no routes or two routes
// overlap. The Azure server does not show its handlers; server/azure lists
// them.
func declaredServers(t *testing.T) map[string][]server.Handler {
	t.Helper()

	k8s := kubernetes.NewAPIServer()

	aws := awsserver.DriversFrom(cloudemu.NewAWS())
	aws.K8sAPI = k8s

	az := azureserver.DriversFrom(cloudemu.NewAzure())
	az.K8sAPI = k8s
	azureserver.New(az)

	gcp := gcpserver.DriversFrom(cloudemu.NewGCP())
	gcp.K8sAPI = k8s

	oci := ociserver.DriversFrom(cloudemu.NewOCI())
	oci.K8sAPI = k8s

	return map[string][]server.Handler{
		"aws":        server.HandlersOf(awsserver.New(aws)),
		"gcp":        server.HandlersOf(gcpserver.New(gcp)),
		"oci":        server.HandlersOf(ociserver.New(oci)),
		"ocm":        {ocmserver.New(ocmprovider.New(config.NewOptions()))},
		"kubernetes": {k8sserver.New(k8s)},
	}
}

// TestGuardRoutesDeclared builds the server of every cloud: each handler
// declares routes, every route names its service and the codec of its errors, and
// no two routes overlap. server/azure checks the Azure codecs. Every cloud mounts
// the one Kubernetes server at /k8s/.
//
// API Gateway supplies its own codec: the body of a refused invocation is the
// gateway response the user configured.
func TestGuardRoutesDeclared(t *testing.T) {
	t.Run("kubernetes mounts", checkKubernetesMounts)

	t.Run("azure data planes", checkAzureDataPlaneAuth)

	own := map[string][]string{"aws": {"apigateway.invocationCodec", "apigatewayv2.invocationCodec"}}

	for name, hs := range declaredServers(t) {
		t.Run(name, func(t *testing.T) {
			assert.NotEmpty(t, hs)
			servetest.CheckCodecs(t, hs, own[name]...)

			_, err := server.NewRouter(hs)
			require.NoError(t, err)
		})
	}
}

// checkAzureDataPlaneAuth fails when a route of an Azure data plane does not
// say how its callers sign in. The data planes of entraOnly take the bearer
// tokens of Resource Manager and nothing else (D2-def-azure-data-plane-keys).
func checkAzureDataPlaneAuth(t *testing.T) {
	t.Helper()

	entraOnly := []string{
		scope.DataPlaneCognitive, scope.DataPlaneDatabricks, scope.DataPlaneKusto,
		scope.DataPlaneNotificationHubs, scope.DataPlaneSearch, scope.DataPlaneServiceBus,
	}
	checked := 0

	srv, ok := azureserver.New(azureserver.DriversFrom(cloudemu.NewAzure())).(*server.Server)
	require.True(t, ok)

	for _, h := range server.HandlersOf(srv) {
		for _, r := range h.Routes() {
			if r.DataPlane == "" || slices.Contains(entraOnly, r.DataPlane) {
				continue
			}

			checked++

			assert.NotEmpty(t, r.Auth, "%T: a %s route names no Auth", h, r.DataPlane)
		}
	}

	assert.NotZero(t, checked)
}

// checkKubernetesMounts fails when a cloud's server serves /k8s/ itself rather
// than mounting the Kubernetes server it is given.
func checkKubernetesMounts(t *testing.T) {
	t.Helper()

	shared := k8sserver.NewServer(kubernetes.NewAPIServer(), k8sserver.Access{EnforceAuth: true})

	for name, h := range sharedMounts(shared) {
		srv, ok := h.(*server.Server)
		require.True(t, ok, "%s: %T", name, h)

		mounts := 0

		for _, h := range server.HandlersOf(srv) {
			for _, r := range h.Routes() {
				if r.Match.PathPrefix != kubernetes.PathPrefix {
					continue
				}

				mounts++

				assert.Same(t, shared, r.Mount, "%s: %T serves /k8s/ itself", name, h)
			}
		}

		assert.Equal(t, 1, mounts, "%s: routes for /k8s/", name)
	}
}

// namedCodec is a codec told apart by its name.
type namedCodec string

func (c namedCodec) WriteError(w http.ResponseWriter, _ *http.Request, _ error) {
	_, _ = io.WriteString(w, string(c))
}
func (c namedCodec) WriteNotImplemented(w http.ResponseWriter, _ *http.Request) {
	_, _ = io.WriteString(w, string(c))
}

// TestPickCodec: a route with two protocols answers in the one the request
// speaks, and WithCodec leaves the codec a route already has.
func TestPickCodec(t *testing.T) {
	pick := server.PickCodec(func(r *http.Request) server.Codec { return namedCodec(r.Method) })
	routes := server.WithCodec(pick, []server.Route{{Service: "a"}, {Service: "b", Codec: namedCodec("own")}})

	for i, want := range []string{http.MethodPut, "own"} {
		for _, write := range []func(w http.ResponseWriter, r *http.Request){
			func(w http.ResponseWriter, r *http.Request) { routes[i].Codec.WriteError(w, r, errRead) },
			routes[i].Codec.WriteNotImplemented,
		} {
			rec := httptest.NewRecorder()
			write(rec, httptest.NewRequest(http.MethodPut, "/", http.NoBody))
			assert.Equal(t, want, rec.Body.String())
		}
	}
}

// TestRoutesLeaveBodyIntact checks that no route predicate of a cloud's
// handlers truncates a large body: a gate and the handler read the same
// request afterwards. server/azure checks the Azure handlers.
func TestRoutesLeaveBodyIntact(t *testing.T) {
	for name, hs := range declaredServers(t) {
		t.Run(name, func(t *testing.T) { servetest.CheckBodyIntact(t, hs) })
	}
}

// TestSignedGlobalServicesRoute sends a SigV4-signed IAM CreateUser and STS
// GetCallerIdentity to the AWS server with auth on. The call must be routed to
// its service and then verified: the router reads the form and leaves the body
// whole for the signature hash.
func TestSignedGlobalServicesRoute(t *testing.T) {
	p := cloudemu.NewAWS()
	require.NoError(t, createAdmin(t, p.IAM))

	key, err := p.IAM.CreateAccessKey(t.Context(), iamdriver.AccessKeyConfig{UserName: "admin"})
	require.NoError(t, err)

	d := awsserver.DriversFrom(p)
	d.EnforceAuth = true

	ts := httptest.NewServer(awsserver.New(d))
	defer ts.Close()

	for _, tc := range []struct{ service, action, want string }{
		{"iam", "Action=CreateUser&UserName=signed&Version=2010-05-08", "<UserName>signed</UserName>"},
		{"sts", "Action=GetCallerIdentity&Version=2011-06-15", "user/admin"},
	} {
		for secret, status := range map[string]int{key.SecretAccessKey: http.StatusOK, "wrong": http.StatusForbidden} {
			req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, ts.URL+"/", strings.NewReader(tc.action))
			require.NoError(t, err)
			req.Header.Set("Content-Type", "application/x-www-form-urlencoded")

			sum := sha256.Sum256([]byte(tc.action))
			creds := awssdk.Credentials{AccessKeyID: key.AccessKeyID, SecretAccessKey: secret}
			require.NoError(t, v4.NewSigner().SignHTTP(t.Context(), creds, req, hex.EncodeToString(sum[:]), tc.service, "us-east-1", time.Now()))

			resp, err := ts.Client().Do(req)
			require.NoError(t, err)

			body, err := io.ReadAll(resp.Body)
			require.NoError(t, err)
			require.NoError(t, resp.Body.Close())

			assert.Equal(t, status, resp.StatusCode, "%s: %s", tc.service, body)

			if status == http.StatusOK {
				assert.Contains(t, string(body), tc.want)
			}
		}
	}
}

// createAdmin creates the user admin, who may do everything.
func createAdmin(t *testing.T, iam iamdriver.IAM) error {
	t.Helper()

	if _, err := iam.CreateUser(t.Context(), iamdriver.UserConfig{Name: "admin"}); err != nil {
		return err
	}

	policy, err := iam.CreatePolicy(t.Context(), iamdriver.PolicyConfig{
		Name: "all", PolicyDocument: `{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Action":"*","Resource":"*"}]}`,
	})
	if err != nil {
		return err
	}

	return iam.AttachUserPolicy(t.Context(), "admin", policy.ARN)
}

// TestKubernetesListenerRoutesEveryPath checks that the Kubernetes server
// declares the paths outside /k8s/ it answers on its own listener: the OpenAPI
// documents and the Kubernetes 404 for the rest.
func TestKubernetesListenerRoutesEveryPath(t *testing.T) {
	api := kubernetes.NewAPIServer()

	for name, hs := range map[string][]server.Handler{
		"open":  server.HandlersOf(k8sserver.NewServer(api, k8sserver.Access{})),
		"gated": server.HandlersOf(k8sserver.NewServer(api, k8sserver.Access{EnforceAuth: true})),
	} {
		rt, err := server.NewRouter(hs)
		require.NoError(t, err)

		for _, target := range []string{"/k8s/c1/api/v1/pods", "/openapi/v3", "/openapi/v3/api/v1", "/healthz", "/"} {
			_, _, h := rt.Resolve(httptest.NewRequestWithContext(context.Background(), http.MethodGet, target, http.NoBody))
			assert.NotNil(t, h, "%s listener: %s reaches no route", name, target)
		}
	}
}

// BenchmarkRouterResolve resolves OCI requests on the OCI server's router.
func BenchmarkRouterResolve(b *testing.B) {
	d := ociserver.DriversFrom(cloudemu.NewOCI())
	d.K8sAPI = kubernetes.NewAPIServer()

	rt, err := server.NewRouter(server.HandlersOf(ociserver.New(d)))
	if err != nil {
		b.Fatal(err)
	}

	targets := []string{
		"/20160918/instances/ocid1.instance.oc1..x1",
		"/20160918/vcns",
		"/20160918/workRequests/ocid1.workrequest.oc1..x1",
		"/n/ns1/b/bkt1/o/dir/key.txt",
		"/20190301/secretbundles/ocid1.vaultsecret.oc1..x1",
		"/20160918/frobs",
	}

	reqs := make([]*http.Request, len(targets))
	for i, target := range targets {
		reqs[i] = httptest.NewRequestWithContext(context.Background(), http.MethodGet, target, http.NoBody)
	}

	b.ReportAllocs()

	for i := 0; b.Loop(); i++ {
		rt.Resolve(reqs[i%len(reqs)])
	}
}
