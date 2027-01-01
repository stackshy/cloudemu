package servicenetworking_test

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"google.golang.org/api/googleapi"
	"google.golang.org/api/option"
	servicenetworking "google.golang.org/api/servicenetworking/v1"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/features/inject"
	"github.com/stackshy/cloudemu/v2/features/recorder"
	gcpserver "github.com/stackshy/cloudemu/v2/server/gcp"
)

const (
	otherParent = "services/other.googleapis.com"
	connID      = "/connections/servicenetworking-googleapis-com"
	testNetwork = "projects/123456789012/global/networks/n1"
)

// newAPI starts a full GCP server and returns its URL and a real
// servicenetworking/v1 client for it.
func newAPI(t *testing.T) (string, *servicenetworking.ServicesConnectionsService) {
	t.Helper()

	ts := httptest.NewServer(gcpserver.NewFromProvider(cloudemu.NewGCP()))
	t.Cleanup(ts.Close)

	svc, err := servicenetworking.NewService(t.Context(), option.WithEndpoint(ts.URL), option.WithoutAuthentication())
	if err != nil {
		t.Fatal(err)
	}

	return ts.URL, svc.Services.Connections
}

// send makes a raw request, for bodies the typed client cannot send.
func send(t *testing.T, method, url, body string) (code int, respBody string) {
	t.Helper()

	req, err := http.NewRequestWithContext(t.Context(), method, url, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}

	req.Header.Set("Content-Type", "application/json")

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()

	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}

	return resp.StatusCode, string(raw)
}

// wantError checks the HTTP status, the google.rpc status name and a part of
// the message of an error response.
func wantError(t *testing.T, code int, body string, wantCode int, wantStatus, wantMessage string) {
	t.Helper()

	var e struct {
		Error struct {
			Code            int
			Status, Message string
		}
	}

	if err := json.Unmarshal([]byte(body), &e); err != nil {
		t.Fatalf("error body %q: %v", body, err)
	}

	if code != wantCode || e.Error.Code != wantCode || e.Error.Status != wantStatus ||
		!strings.Contains(e.Error.Message, wantMessage) {
		t.Fatalf("got HTTP %d %s, want %d %s with message containing %q", code, body, wantCode, wantStatus, wantMessage)
	}
}

func create(t *testing.T, c *servicenetworking.ServicesConnectionsService, service, network string, ranges ...string) {
	t.Helper()

	op, err := c.Create(service, &servicenetworking.Connection{Network: network, ReservedPeeringRanges: ranges}).Do()
	if err != nil {
		t.Fatalf("create %s on %s: %v", service, network, err)
	}

	if !op.Done || len(op.Response) == 0 {
		t.Fatalf("create op = %+v, want done with a response", op)
	}
}

func list(t *testing.T, c *servicenetworking.ServicesConnectionsService, service, network string) []*servicenetworking.Connection {
	t.Helper()

	got, err := c.List(service).Network(network).Do()
	if err != nil {
		t.Fatalf("list %s on %s: %v", service, network, err)
	}

	return got.Connections
}

// wantRanges checks that service has exactly one connection on network, with
// these ranges and the output-only fields the server fills in.
func wantRanges(t *testing.T, c *servicenetworking.ServicesConnectionsService, service, network string, ranges ...string) {
	t.Helper()

	got := list(t, c, service, network)
	if len(got) != 1 {
		t.Fatalf("%s on %s has %d connections, want 1", service, network, len(got))
	}

	if got[0].Network != network || got[0].Service != service || got[0].Peering != "servicenetworking-googleapis-com" ||
		!slices.Equal(got[0].ReservedPeeringRanges, ranges) {
		t.Fatalf("connection = %+v, want network %s, service %s, ranges %v", got[0], network, service, ranges)
	}
}

// TestConnectionsAreScopedToTheirService: two services peer with one network
// without touching each other's connection (GCP-1049).
func TestConnectionsAreScopedToTheirService(t *testing.T) {
	url, c := newAPI(t)

	create(t, c, parent, testNetwork, "r1")
	create(t, c, otherParent, testNetwork, "r2")

	wantRanges(t, c, parent, testNetwork, "r1")
	wantRanges(t, c, otherParent, testNetwork, "r2")

	if got := list(t, c, "services/-", testNetwork); len(got) != 2 {
		t.Fatalf("services/- lists %d connections, want both", len(got))
	}

	del := `{"consumerNetwork":"` + testNetwork + `"}`

	for _, name := range []string{
		"services/wrong.googleapis.com" + connID,
		parent + "/connections/wrong-peering-id",
	} {
		code, body := send(t, http.MethodPost, url+"/v1/"+name, del)
		wantError(t, code, body, http.StatusNotFound, "NOT_FOUND", name)
	}

	wantRanges(t, c, parent, testNetwork, "r1")

	// Terraform sends this peering name whatever the service is.
	if _, err := c.DeleteConnection(otherParent+connID,
		&servicenetworking.DeleteConnectionRequest{ConsumerNetwork: testNetwork}).Do(); err != nil {
		t.Fatalf("delete: %v", err)
	}

	if got := list(t, c, otherParent, testNetwork); len(got) != 0 {
		t.Fatalf("%d connections after delete, want 0", len(got))
	}

	wantRanges(t, c, parent, testNetwork, "r1")
}

func TestConnectionOperationNames(t *testing.T) {
	const service = "servicenetworking"

	rec := recorder.New(config.RealClock{})
	inj := inject.NewInjector()
	svc := client(t, cloudemu.NewGCP(config.WithGCPProjects("demo"), config.WithInterceptors(rec, inj)))
	connect(t, svc)

	inj.Set(inject.Rule{Native: service, Operation: "DeleteConnection"},
		cerrors.New(cerrors.Unavailable, "injected fault"), inject.NewCountdown(1))

	c := svc.Services.Connections
	_, err := c.DeleteConnection(parent+connID, &servicenetworking.DeleteConnectionRequest{ConsumerNetwork: network}).Do()

	var apiErr *googleapi.Error
	if !errors.As(err, &apiErr) || apiErr.Code != http.StatusServiceUnavailable {
		t.Errorf("delete = %v, want injected 503", err)
	}

	got := list(t, c, parent, network)
	if len(got) != 1 || got[0].Network != network {
		t.Errorf("connections after failed delete = %+v, want the original connection", got)
	}

	for _, op := range []string{"DeleteConnection", "ListConnections"} {
		if count := rec.CallCountFor(service, op); count != 1 {
			t.Errorf("recorded %d calls to %s, want 1", count, op)
		}
	}
}

// TestMalformedBodiesAreRejected: a body that is not a Connection is 400 and
// changes nothing (GCP-1050).
func TestMalformedBodiesAreRejected(t *testing.T) {
	const network = `"network":"` + testNetwork + `"`

	tests := []struct {
		name, body, want string
	}{
		{name: "array", body: `["not","an","object"]`, want: "Root element must be a message"},
		{name: "null", body: `null`, want: "Root element must be a message"},
		{name: "number", body: `123`, want: "Root element must be a message"},
		{name: "syntax error", body: `{bad`, want: "Invalid JSON payload received"},
		{name: "cut off", body: `{` + network, want: "Invalid JSON payload received"},
		{name: "trailing data", body: `{` + network + `} garbage`, want: "Invalid JSON payload received"},
		{name: "ranges not an array", body: `{` + network + `,"reservedPeeringRanges":"r9"}`, want: "reservedPeeringRanges"},
		{name: "range not a string", body: `{` + network + `,"reservedPeeringRanges":[9]}`, want: "reservedPeeringRanges"},
		{name: "null range", body: `{` + network + `,"reservedPeeringRanges":[null]}`, want: "reservedPeeringRanges"},
		{name: "unknown field", body: `{` + network + `,"unknownField":1}`, want: `Unknown name "unknownField"`},
		{name: "too large", body: `{` + network + `,"service":"` + strings.Repeat("a", 2<<20) + `"}`, want: "size exceeds the limit"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			url, c := newAPI(t)
			base := url + "/v1/" + parent

			code, body := send(t, http.MethodPost, base+"/connections?network="+testNetwork, tt.body)
			wantError(t, code, body, http.StatusBadRequest, "INVALID_ARGUMENT", tt.want)

			if got := list(t, c, parent, "-"); len(got) != 0 {
				t.Fatalf("rejected create stored %+v", got[0])
			}

			create(t, c, parent, testNetwork, "r1")

			code, body = send(t, http.MethodPatch, base+connID+"?force=true&network="+testNetwork, tt.body)
			wantError(t, code, body, http.StatusBadRequest, "INVALID_ARGUMENT", tt.want)
			wantRanges(t, c, parent, testNetwork, "r1")
		})
	}

	t.Run("delete", func(t *testing.T) {
		url, c := newAPI(t)
		create(t, c, parent, testNetwork, "r1")

		code, body := send(t, http.MethodPost, url+"/v1/"+parent+connID+"?network="+testNetwork, `{bad`)
		wantError(t, code, body, http.StatusBadRequest, "INVALID_ARGUMENT", "Invalid JSON payload received")

		code, body = send(t, http.MethodPost, url+"/v1/"+parent+connID, `{}`)
		wantError(t, code, body, http.StatusBadRequest, "INVALID_ARGUMENT", "network")
		wantRanges(t, c, parent, testNetwork, "r1")
	})

	t.Run("network missing", func(t *testing.T) {
		url, _ := newAPI(t)

		code, body := send(t, http.MethodPost, url+"/v1/"+parent+"/connections", `{"reservedPeeringRanges":["r1"]}`)
		wantError(t, code, body, http.StatusBadRequest, "INVALID_ARGUMENT", "network")
	})

	// The proto3 JSON mapping also accepts the original field names.
	t.Run("proto field names are valid", func(t *testing.T) {
		url, c := newAPI(t)

		code, body := send(t, http.MethodPost, url+"/v1/"+parent+"/connections", `{`+network+`,"reserved_peering_ranges":["r1"]}`)
		if code != http.StatusOK {
			t.Fatalf("create = %d %s, want 200", code, body)
		}

		wantRanges(t, c, parent, testNetwork, "r1")

		code, body = send(t, http.MethodPost, url+"/v1/"+parent+connID, `{"consumer_network":"`+testNetwork+`"}`)
		if code != http.StatusOK {
			t.Fatalf("delete = %d %s, want 200", code, body)
		}
	})
}

// TestOutputOnlyFieldsAreIgnored: service and peering sent by the caller do
// not reach the stored connection (GCP-1053).
func TestOutputOnlyFieldsAreIgnored(t *testing.T) {
	_, c := newAPI(t)
	spoofed := &servicenetworking.Connection{
		Network: testNetwork, ReservedPeeringRanges: []string{"r1"},
		Service: "services/spoofed.googleapis.com", Peering: "spoofed-peering",
	}

	op, err := c.Create(parent, spoofed).Do()
	if err != nil {
		t.Fatalf("create: %v", err)
	}

	if strings.Contains(string(op.Response), "spoofed") {
		t.Fatalf("create response = %s, want the server's service and peering", op.Response)
	}

	wantRanges(t, c, parent, testNetwork, "r1")

	spoofed.ReservedPeeringRanges = []string{"r1", "r2"}
	if _, err := c.Patch(parent+connID, spoofed).Do(); err != nil {
		t.Fatalf("patch: %v", err)
	}

	wantRanges(t, c, parent, testNetwork, "r1", "r2")
}

// TestCreateDoesNotModifyAllocatedRanges: a second create of a connection
// fails when it names other ranges, and reconnects when it names the same
// ones or none (GCP-1052).
func TestCreateDoesNotModifyAllocatedRanges(t *testing.T) {
	url, c := newAPI(t)
	create(t, c, parent, testNetwork, "r1", "r2")

	for _, ranges := range []string{`["r3"]`, `["r1"]`, `["r1","r2","r3"]`} {
		code, body := send(t, http.MethodPost, url+"/v1/"+parent+"/connections",
			`{"network":"`+testNetwork+`","reservedPeeringRanges":`+ranges+`}`)
		wantError(t, code, body, http.StatusBadRequest, "FAILED_PRECONDITION",
			"Cannot modify allocated ranges in CreateConnection. Please use UpdateConnection. Existing allocated IP ranges: r1, r2.")
		wantRanges(t, c, parent, testNetwork, "r1", "r2")
	}

	create(t, c, parent, testNetwork, "r2", "r1")
	create(t, c, parent, testNetwork)
	wantRanges(t, c, parent, testNetwork, "r1", "r2")
}

// TestPatchFollowsMaskAndForce: patch changes only the masked ranges, needs
// force to remove one, and never creates a connection (GCP-1051).
func TestPatchFollowsMaskAndForce(t *testing.T) {
	const network = `"network":"` + testNetwork + `"`

	tests := []struct {
		name, id, query, body string
		wantCode              int
		wantStatus, wantMsg   string
		wantRanges            []string
	}{
		{name: "mask without ranges", query: "updateMask=network", body: `{` + network + `}`,
			wantCode: http.StatusOK, wantRanges: []string{"r1", "r2"}},
		{name: "unmasked ranges are ignored", query: "updateMask=network", body: `{` + network + `,"reservedPeeringRanges":["r3"]}`,
			wantCode: http.StatusOK, wantRanges: []string{"r1", "r2"}},
		{name: "add a range", query: "updateMask=reservedPeeringRanges", body: `{` + network + `,"reservedPeeringRanges":["r1","r2","r3"]}`,
			wantCode: http.StatusOK, wantRanges: []string{"r1", "r2", "r3"}},
		{name: "proto mask name", query: "updateMask=reserved_peering_ranges", body: `{` + network + `,"reservedPeeringRanges":["r1","r2","r3"]}`,
			wantCode: http.StatusOK, wantRanges: []string{"r1", "r2", "r3"}},
		{name: "remove with force", id: "/connections/-", query: "force=true", body: `{` + network + `,"reservedPeeringRanges":["r1"]}`,
			wantCode: http.StatusOK, wantRanges: []string{"r1"}},
		{name: "network in the query", query: "network=" + testNetwork, body: `{"reservedPeeringRanges":["r1","r2","r3"]}`,
			wantCode: http.StatusOK, wantRanges: []string{"r1", "r2", "r3"}},
		{name: "remove without force", query: "updateMask=*", body: `{` + network + `,"reservedPeeringRanges":["r1"]}`,
			wantCode: http.StatusBadRequest, wantStatus: "FAILED_PRECONDITION", wantMsg: "r2", wantRanges: []string{"r1", "r2"}},
		{name: "omitted mask means every field", body: `{` + network + `}`,
			wantCode: http.StatusBadRequest, wantStatus: "FAILED_PRECONDITION", wantMsg: "force", wantRanges: []string{"r1", "r2"}},
		{name: "unknown mask field", query: "updateMask=nonexistentField", body: `{` + network + `}`,
			wantCode: http.StatusBadRequest, wantStatus: "INVALID_ARGUMENT", wantMsg: "nonexistentField", wantRanges: []string{"r1", "r2"}},
		{name: "force is not a boolean", query: "force=maybe", body: `{` + network + `,"reservedPeeringRanges":["r1"]}`,
			wantCode: http.StatusBadRequest, wantStatus: "INVALID_ARGUMENT", wantMsg: "force", wantRanges: []string{"r1", "r2"}},
		{name: "other peering", id: "/connections/wrong", query: "force=true", body: `{` + network + `,"reservedPeeringRanges":["r1"]}`,
			wantCode: http.StatusNotFound, wantStatus: "NOT_FOUND", wantMsg: "wrong", wantRanges: []string{"r1", "r2"}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			url, c := newAPI(t)
			create(t, c, parent, testNetwork, "r1", "r2")

			id := connID
			if tt.id != "" {
				id = tt.id
			}

			code, body := send(t, http.MethodPatch, url+"/v1/"+parent+id+"?"+tt.query, tt.body)
			if tt.wantCode != http.StatusOK {
				wantError(t, code, body, tt.wantCode, tt.wantStatus, tt.wantMsg)
			} else if code != http.StatusOK {
				t.Fatalf("patch = %d %s, want 200", code, body)
			}

			wantRanges(t, c, parent, testNetwork, tt.wantRanges...)
		})
	}

	t.Run("missing connection", func(t *testing.T) {
		url, c := newAPI(t)

		code, body := send(t, http.MethodPatch, url+"/v1/"+parent+connID, `{`+network+`,"reservedPeeringRanges":["r1"]}`)
		wantError(t, code, body, http.StatusNotFound, "NOT_FOUND", testNetwork)

		if got := list(t, c, parent, testNetwork); len(got) != 0 {
			t.Fatalf("patch created %+v", got[0])
		}
	})
}

func TestNetworkNamesAndURLs(t *testing.T) {
	url, c := newAPI(t)
	base := url + "/v1/" + parent + "/connections"
	const link = "https://www.googleapis.com/compute/v1/" + testNetwork

	code, body := send(t, http.MethodPost, base, `{"network":"garbage"}`)
	wantError(t, code, body, http.StatusBadRequest, "INVALID_ARGUMENT", "projects/{project}/global/networks/{network}")

	create(t, c, parent, testNetwork, "r1")
	create(t, c, parent, link, "r1")
	if got := list(t, c, parent, "-"); len(got) != 1 || got[0].Network != testNetwork {
		t.Fatalf("connections after reconnect by URL = %+v, want one canonical network", got)
	}

	if _, err := c.Patch(parent+connID, &servicenetworking.Connection{
		Network: link, ReservedPeeringRanges: []string{"r1", "r2"},
	}).Do(); err != nil {
		t.Fatal(err)
	}

	wantRanges(t, c, parent, testNetwork, "r1", "r2")

	if _, err := c.DeleteConnection(parent+connID, &servicenetworking.DeleteConnectionRequest{ConsumerNetwork: link}).Do(); err != nil {
		t.Fatal(err)
	}

	if got := list(t, c, parent, "-"); len(got) != 0 {
		t.Fatalf("after delete by URL = %+v, want no connections", got)
	}
}
