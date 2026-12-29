package identity_test

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/stackshy/cloudemu/v2/config"
	ociprovider "github.com/stackshy/cloudemu/v2/providers/oci"
	ociidentity "github.com/stackshy/cloudemu/v2/providers/oci/identity"
	ociserver "github.com/stackshy/cloudemu/v2/server/oci"
	"github.com/stackshy/cloudemu/v2/server/wire/ocirest"
)

const (
	dynamicGroupsPath = "/20160918/dynamicGroups"
	instanceRule      = "ALL {instance.compartment.id = 'ocid1.compartment.oc1..dev'}"
	functionRule      = "ANY {resource.type = 'fnfunc'}"
)

// createDynamicGroupBody is a CreateDynamicGroup request for the fleet group.
func createDynamicGroupBody(name string) string {
	return `{"compartmentId":"` + tenancy + `","name":"` + name +
		`","description":"every instance in dev","matchingRule":"` + instanceRule +
		`","freeformTags":{"team":"infra"}}`
}

func TestDynamicGroupEndpoints(t *testing.T) {
	ts := newServer(t)

	status, header, raw := call(t, ts, http.MethodPost, dynamicGroupsPath, createDynamicGroupBody("fleet"))
	require.Equal(t, http.StatusOK, status, string(raw))
	assert.NotEmpty(t, header.Get(ocirest.HeaderRequestID))

	created := decode[map[string]any](t, raw)
	assert.Equal(t, "fleet", created["name"])
	assert.Equal(t, tenancy, created["compartmentId"])
	assert.Equal(t, "every instance in dev", created["description"])
	assert.Equal(t, instanceRule, created["matchingRule"])
	assert.Equal(t, "ACTIVE", created["lifecycleState"])
	assert.NotEmpty(t, created["timeCreated"])
	assert.Equal(t, map[string]any{"team": "infra"}, created["freeformTags"])
	assert.Equal(t, map[string]any{}, created["definedTags"])

	id, _ := created["id"].(string)
	assert.True(t, strings.HasPrefix(id, "ocid1.dynamicgroup.oc1.."), "got %q", id)

	status, _, raw = call(t, ts, http.MethodGet, dynamicGroupsPath+"?compartmentId="+tenancy, "")
	require.Equal(t, http.StatusOK, status, string(raw))

	list := decode[[]map[string]any](t, raw)
	require.Len(t, list, 1)
	assert.Equal(t, id, list[0]["id"])

	status, _, raw = call(t, ts, http.MethodGet, dynamicGroupsPath+"/"+id, "")
	require.Equal(t, http.StatusOK, status, string(raw))
	assert.Equal(t, created, decode[map[string]any](t, raw))

	status, _, raw = call(t, ts, http.MethodPut, dynamicGroupsPath+"/"+id,
		`{"description":"functions","matchingRule":"`+functionRule+`"}`)
	require.Equal(t, http.StatusOK, status, string(raw))

	updated := decode[map[string]any](t, raw)
	assert.Equal(t, "functions", updated["description"])
	assert.Equal(t, functionRule, updated["matchingRule"])
	assert.Equal(t, "fleet", updated["name"])
	assert.Equal(t, map[string]any{"team": "infra"}, updated["freeformTags"], "tags left alone")

	status, _, raw = call(t, ts, http.MethodDelete, dynamicGroupsPath+"/"+id, "")
	assert.Equal(t, http.StatusNoContent, status, string(raw))

	status, _, raw = call(t, ts, http.MethodGet, dynamicGroupsPath+"/"+id, "")
	assert.Equal(t, http.StatusNotFound, status)
	assert.Equal(t, "NotAuthorizedOrNotFound", decode[ocirest.ErrorBody](t, raw).Code)
}

func TestDynamicGroupErrors(t *testing.T) {
	ts := newServer(t)

	status, _, raw := call(t, ts, http.MethodPost, dynamicGroupsPath, createDynamicGroupBody("fleet"))
	require.Equal(t, http.StatusOK, status, string(raw))

	status, _, raw = call(t, ts, http.MethodPost, "/20160918/groups",
		`{"compartmentId":"`+tenancy+`","name":"`+adminName+`","description":"d"}`)
	require.Equal(t, http.StatusOK, status, string(raw))

	// The other direction: a user group cannot take a dynamic group's name.
	status, _, raw = call(t, ts, http.MethodPost, "/20160918/groups",
		`{"compartmentId":"`+tenancy+`","name":"FLEET","description":"d"}`)
	assert.Equal(t, http.StatusConflict, status, string(raw))

	const unknown = dynamicGroupsPath + "/ocid1.dynamicgroup.oc1..nope"

	tests := []struct {
		name   string
		method string
		path   string
		body   string
		status int
	}{
		{
			name: "create without a compartment", method: http.MethodPost, path: dynamicGroupsPath,
			body: `{"name":"other","matchingRule":"` + instanceRule + `"}`, status: http.StatusBadRequest,
		},
		{
			name: "create without a matching rule", method: http.MethodPost, path: dynamicGroupsPath,
			body: `{"compartmentId":"` + tenancy + `","name":"other"}`, status: http.StatusBadRequest,
		},
		{
			name: "create with a whitespace matching rule", method: http.MethodPost, path: dynamicGroupsPath,
			body: `{"compartmentId":"` + tenancy + `","name":"other","matchingRule":"   "}`, status: http.StatusBadRequest,
		},
		{
			name: "create with a group's name", method: http.MethodPost, path: dynamicGroupsPath,
			body: createDynamicGroupBody(adminName), status: http.StatusConflict,
		},
		{
			name: "create with a bad name", method: http.MethodPost, path: dynamicGroupsPath,
			body: createDynamicGroupBody("has space"), status: http.StatusBadRequest,
		},
		{
			name: "create a duplicate", method: http.MethodPost, path: dynamicGroupsPath,
			body: createDynamicGroupBody("FLEET"), status: http.StatusConflict,
		},
		{
			name: "create with malformed json", method: http.MethodPost, path: dynamicGroupsPath,
			body: `{`, status: http.StatusBadRequest,
		},
		{
			name: "list without a compartment", method: http.MethodGet, path: dynamicGroupsPath,
			status: http.StatusBadRequest,
		},
		{name: "get unknown", method: http.MethodGet, path: unknown, status: http.StatusNotFound},
		{
			name: "update unknown", method: http.MethodPut, path: unknown,
			body: `{"description":"x"}`, status: http.StatusNotFound,
		},
		{name: "delete unknown", method: http.MethodDelete, path: unknown, status: http.StatusNotFound},
		{name: "unsupported verb", method: http.MethodPatch, path: unknown, status: http.StatusMethodNotAllowed},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			status, _, raw := call(t, ts, tc.method, tc.path, tc.body)
			assert.Equal(t, tc.status, status, string(raw))
			assert.NotEmpty(t, decode[ocirest.ErrorBody](t, raw).Code, "an OCI-shaped JSON error")
		})
	}
}

// TestDynamicGroupsServedByTheOCIServer is the regression for the path once
// falling through to the dispatcher's plain-text 501: the full OCI server now
// routes it to the identity handler.
func TestDynamicGroupsServedByTheOCIServer(t *testing.T) {
	ts := httptest.NewServer(ociserver.New(ociserver.DriversFrom(ociprovider.New())))
	defer ts.Close()

	status, _, raw := call(t, ts, http.MethodPost, dynamicGroupsPath, createDynamicGroupBody("fleet"))
	require.Equal(t, http.StatusOK, status, string(raw))

	id, _ := decode[map[string]any](t, raw)["id"].(string)

	status, _, raw = call(t, ts, http.MethodGet, dynamicGroupsPath+"/"+id, "")
	require.Equal(t, http.StatusOK, status, string(raw))
	assert.Equal(t, instanceRule, decode[map[string]any](t, raw)["matchingRule"])
}

// A dynamic group created on the wire is the record the portable driver calls
// a role, so the typed Go API sees it by name.
func TestDynamicGroupIsAPortableRole(t *testing.T) {
	drv := ociidentity.New(config.NewOptions())
	ts := httptest.NewServer(newHandler(drv))
	defer ts.Close()

	status, _, raw := call(t, ts, http.MethodPost, dynamicGroupsPath, createDynamicGroupBody("fleet"))
	require.Equal(t, http.StatusOK, status, string(raw))

	role, err := drv.GetRole(t.Context(), "fleet")
	require.NoError(t, err)
	assert.Equal(t, decode[map[string]any](t, raw)["id"], role.ID)
	assert.Equal(t, instanceRule, role.AssumeRolePolicyDoc)
}

func TestDynamicGroupWireEdgeCases(t *testing.T) {
	ts := newServer(t)

	// No tags in the body still answers an object, never null.
	status, _, raw := call(t, ts, http.MethodPost, dynamicGroupsPath,
		`{"compartmentId":"`+tenancy+`","name":"bare","description":"d","matchingRule":"`+instanceRule+`"}`)
	require.Equal(t, http.StatusOK, status, string(raw))

	created := decode[map[string]any](t, raw)
	assert.Equal(t, map[string]any{}, created["freeformTags"])

	id, _ := created["id"].(string)
	one := dynamicGroupsPath + "/" + id

	// A name in an update body is ignored: OCI never renames a dynamic group.
	status, _, raw = call(t, ts, http.MethodPut, one, `{"name":"renamed","freeformTags":{"env":"dev"}}`)
	require.Equal(t, http.StatusOK, status, string(raw))

	updated := decode[map[string]any](t, raw)
	assert.Equal(t, "bare", updated["name"])
	assert.Equal(t, instanceRule, updated["matchingRule"], "an absent field is left alone")
	assert.Equal(t, map[string]any{"env": "dev"}, updated["freeformTags"])

	// An empty tag map clears the tags.
	status, _, raw = call(t, ts, http.MethodPut, one, `{"freeformTags":{}}`)
	require.Equal(t, http.StatusOK, status, string(raw))
	assert.Equal(t, map[string]any{}, decode[map[string]any](t, raw)["freeformTags"])

	tests := []struct {
		name   string
		method string
		path   string
		body   string
		status int
	}{
		{name: "update with malformed json", method: http.MethodPut, path: one, body: `{`, status: http.StatusBadRequest},
		{
			name: "update with a whitespace matching rule", method: http.MethodPut, path: one,
			body: `{"matchingRule":"   "}`, status: http.StatusBadRequest,
		},
		{
			name: "update with an empty matching rule", method: http.MethodPut, path: one,
			body: `{"matchingRule":""}`, status: http.StatusBadRequest,
		},
		{name: "post to one dynamic group", method: http.MethodPost, path: one, body: `{}`, status: http.StatusMethodNotAllowed},
		{name: "delete the collection", method: http.MethodDelete, path: dynamicGroupsPath, status: http.StatusMethodNotAllowed},
		{name: "put the collection", method: http.MethodPut, path: dynamicGroupsPath, body: `{}`, status: http.StatusMethodNotAllowed},
		{name: "an action on a dynamic group", method: http.MethodPost, path: one + "/actions/reset", status: http.StatusNotFound},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			status, _, raw := call(t, ts, tc.method, tc.path, tc.body)
			assert.Equal(t, tc.status, status, string(raw))
			assert.NotEmpty(t, decode[ocirest.ErrorBody](t, raw).Code)
		})
	}

	// Deleting twice: the second is a 404, and the name can then be reused.
	status, _, _ = call(t, ts, http.MethodDelete, one, "")
	require.Equal(t, http.StatusNoContent, status)

	status, _, _ = call(t, ts, http.MethodDelete, one, "")
	assert.Equal(t, http.StatusNotFound, status)

	status, _, raw = call(t, ts, http.MethodPost, dynamicGroupsPath,
		`{"compartmentId":"`+tenancy+`","name":"bare","description":"d","matchingRule":"`+instanceRule+`"}`)
	require.Equal(t, http.StatusOK, status, string(raw))
	assert.NotEqual(t, id, decode[map[string]any](t, raw)["id"])
}

func TestDynamicGroupListShapes(t *testing.T) {
	ts := newServer(t)
	listPath := dynamicGroupsPath + "?compartmentId=" + tenancy

	// An empty collection is [] on the wire, not null.
	status, _, raw := call(t, ts, http.MethodGet, listPath, "")
	require.Equal(t, http.StatusOK, status)
	assert.JSONEq(t, `[]`, string(raw))

	for _, name := range []string{"alpha", "bravo", "charlie"} {
		status, _, raw = call(t, ts, http.MethodPost, dynamicGroupsPath, createDynamicGroupBody(name))
		require.Equal(t, http.StatusOK, status, string(raw))
	}

	status, header, raw := call(t, ts, http.MethodGet, listPath+"&limit=2", "")
	require.Equal(t, http.StatusOK, status)
	assert.Len(t, decode[[]map[string]any](t, raw), 2)
	require.Equal(t, "2", header.Get(ocirest.HeaderNextPage))

	status, header, raw = call(t, ts, http.MethodGet, listPath+"&limit=2&page=2", "")
	require.Equal(t, http.StatusOK, status)
	assert.Len(t, decode[[]map[string]any](t, raw), 1)
	assert.Empty(t, header.Get(ocirest.HeaderNextPage), "the last page carries no cursor")

	// Another compartment sees none of them.
	status, _, raw = call(t, ts, http.MethodGet, dynamicGroupsPath+"?compartmentId=ocid1.compartment.oc1..other", "")
	require.Equal(t, http.StatusOK, status)
	assert.JSONEq(t, `[]`, string(raw))
}

// terraform-provider-oci sends "description":"" when the attribute is set to
// an empty string. The update must store it, or every later plan drifts.
func TestDynamicGroupUpdateClearsTheDescription(t *testing.T) {
	ts := newServer(t)

	status, _, raw := call(t, ts, http.MethodPost, dynamicGroupsPath, createDynamicGroupBody("fleet"))
	require.Equal(t, http.StatusOK, status, string(raw))

	one := dynamicGroupsPath + "/" + decode[map[string]any](t, raw)["id"].(string)

	status, _, raw = call(t, ts, http.MethodPut, one, `{"description":"","matchingRule":"`+functionRule+`"}`)
	require.Equal(t, http.StatusOK, status, string(raw))

	updated := decode[map[string]any](t, raw)
	assert.Empty(t, updated["description"])
	assert.Equal(t, functionRule, updated["matchingRule"])

	status, _, raw = call(t, ts, http.MethodGet, one, "")
	require.Equal(t, http.StatusOK, status, string(raw))
	assert.Empty(t, decode[map[string]any](t, raw)["description"])

	// A body without the field leaves the description as it is.
	status, _, raw = call(t, ts, http.MethodPut, one, `{"description":"back"}`)
	require.Equal(t, http.StatusOK, status, string(raw))

	status, _, raw = call(t, ts, http.MethodPut, one, `{"freeformTags":{"a":"b"}}`)
	require.Equal(t, http.StatusOK, status, string(raw))
	assert.Equal(t, "back", decode[map[string]any](t, raw)["description"])
}
