package oci_test

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/stackshy/cloudemu/v2/config"
	ociprovider "github.com/stackshy/cloudemu/v2/providers/oci"
	ociserver "github.com/stackshy/cloudemu/v2/server/oci"
)

const missingCompartment = "ocid1.compartment.oc1..doesnotexist"

// containerHost is an OCI server with one resource of every service that can
// move, all in the tenancy.
type containerHost struct {
	t    *testing.T
	url  string
	path map[string]string // resource -> its path
}

func (h *containerHost) do(method, path string, body map[string]any) (status int, answer string) {
	h.t.Helper()

	raw, err := json.Marshal(body)
	require.NoError(h.t, err)

	if body == nil {
		raw = nil
	}

	req, err := http.NewRequestWithContext(h.t.Context(), method, h.url+path, bytes.NewReader(raw))
	require.NoError(h.t, err)
	req.Header.Set("Content-Type", "application/json")

	resp, err := http.DefaultClient.Do(req)
	require.NoError(h.t, err)

	defer resp.Body.Close()

	out, err := io.ReadAll(resp.Body)
	require.NoError(h.t, err)

	return resp.StatusCode, string(out)
}

// create makes a resource and returns the field of its answer that names it.
func (h *containerHost) create(path, field string, body map[string]any) string {
	h.t.Helper()

	body["compartmentId"] = config.DefaultTenancyOCID

	status, answer := h.do(http.MethodPost, path, body)
	require.Less(h.t, status, http.StatusMultipleChoices, path+" "+answer)

	if field == "" {
		return ""
	}

	var got map[string]any
	require.NoError(h.t, json.Unmarshal([]byte(answer), &got))

	id, _ := got[field].(string)
	require.NotEmpty(h.t, id, answer)

	return id
}

func newContainerHost(t *testing.T) *containerHost {
	t.Helper()

	ts := httptest.NewServer(ociserver.New(ociserver.DriversFrom(ociprovider.New())))
	t.Cleanup(ts.Close)

	h := &containerHost{t: t, url: ts.URL}

	_, ns := h.do(http.MethodGet, "/n", nil)
	ns = strings.Trim(strings.TrimSpace(ns), `"`)

	vcn := h.create("/20160918/vcns", "id", map[string]any{"cidrBlock": "10.0.0.0/16"})
	subnet := h.create("/20160918/subnets", "id", map[string]any{"vcnId": vcn, "cidrBlock": "10.0.1.0/24"})
	vault := h.create("/20180608/vaults", "id", map[string]any{"displayName": "v"})
	key := h.create("/20180608/keys?vaultId="+vault, "id", map[string]any{
		"displayName": "k", "keyShape": map[string]any{"algorithm": "AES", "length": 32},
	})
	secret := h.create("/20180608/secrets", "id", map[string]any{
		"vaultId": vault, "keyId": key, "secretName": "s",
		"secretContent": map[string]any{"contentType": "BASE64", "content": base64.StdEncoding.EncodeToString([]byte("v"))},
	})
	topic := h.create("/20181201/topics", "topicId", map[string]any{"name": "alerts"})

	h.create("/20190828/tables", "", map[string]any{
		"name": "users", "ddlStatement": "CREATE TABLE users (id INTEGER, PRIMARY KEY (id))",
		"tableLimits": map[string]any{"capacityMode": "ON_DEMAND"},
	})
	h.create("/n/"+ns+"/b", "name", map[string]any{"name": "photos"})

	_, images := h.do(http.MethodGet, "/20160918/images?compartmentId="+config.DefaultTenancyOCID, nil)

	var listed []struct {
		ID string `json:"id"`
	}
	require.NoError(t, json.Unmarshal([]byte(images), &listed), images)
	require.NotEmpty(t, listed)

	instance := h.create("/20160918/instances", "id", map[string]any{
		"availabilityDomain": "cloudemu:US-ASHBURN-1-AD-1", "shape": "VM.Standard.E4.Flex",
		"imageId": listed[0].ID, "createVnicDetails": map[string]any{"subnetId": subnet},
	})

	h.path = map[string]string{
		"instance": "/20160918/instances/" + instance,
		"vault":    "/20180608/vaults/" + vault,
		"key":      "/20180608/keys/" + key,
		"secret":   "/20180608/secrets/" + secret,
		"topic":    "/20181201/topics/" + topic,
		"table":    "/20190828/tables/users",
		"buckets":  "/n/" + ns + "/b",
		"bucket":   "/n/" + ns + "/b/photos",
	}

	return h
}

// TestCompartmentMustExist: a create, a move or a list that names a compartment
// nobody created gets 404 NotAuthorizedOrNotFound from the container stage, and
// a refused move leaves the resource where it was.
func TestCompartmentMustExist(t *testing.T) {
	h := newContainerHost(t)

	in := func(body map[string]any) map[string]any {
		out := map[string]any{"compartmentId": missingCompartment}
		for k, v := range body {
			out[k] = v
		}

		return out
	}

	for name, c := range map[string]struct {
		path string
		body map[string]any
	}{
		"launch instance": {"/20160918/instances", in(map[string]any{"displayName": "ghost"})},
		"launch configuration": {"/20160918/instanceConfigurations/ocid1.instanceconfiguration.oc1.iad.a/actions/launch", map[string]any{
			"instanceType": "compute", "launchDetails": map[string]any{"compartmentId": missingCompartment},
		}},
		"create volume": {"/20160918/volumes", in(map[string]any{"sizeInGBs": 50})},
		"create vault":  {"/20180608/vaults", in(map[string]any{"displayName": "v"})},
		"create key":    {"/20180608/keys", in(map[string]any{"displayName": "k"})},
		"create secret": {"/20180608/secrets", in(map[string]any{"secretName": "x"})},
		"create table": {"/20190828/tables", in(map[string]any{
			"name": "ghosts", "ddlStatement": "CREATE TABLE ghosts (id INTEGER, PRIMARY KEY (id))",
		})},
		"create bucket":       {h.path["buckets"], in(map[string]any{"name": "nope"})},
		"create topic":        {"/20181201/topics", in(map[string]any{"name": "ghost"})},
		"create subscription": {"/20181201/subscriptions", in(map[string]any{"protocol": "EMAIL", "endpoint": "ops@example.com"})},
		"create user":         {"/20160918/users", in(map[string]any{"name": "u", "description": "d"})},
		"create group":        {"/20160918/groups", in(map[string]any{"name": "g", "description": "d"})},
		"create policy": {"/20160918/policies", in(map[string]any{
			"name": "p", "description": "d", "statements": []string{"Allow group g to manage all-resources in tenancy"},
		})},
		"create compartment": {"/20160918/compartments", in(map[string]any{"name": "c", "description": "d"})},
		"create alarm":       {"/20180401/alarms", in(map[string]any{"displayName": "a"})},
		"post metric data": {"/20180401/metrics", map[string]any{"metricData": []map[string]any{
			{"compartmentId": config.DefaultTenancyOCID}, {"compartmentId": missingCompartment},
		}}},
	} {
		t.Run(name, func(t *testing.T) {
			status, answer := h.do(http.MethodPost, c.path, c.body)
			assert.Equal(t, http.StatusNotFound, status, answer)
			assert.Contains(t, answer, `"NotAuthorizedOrNotFound"`)
		})
	}

	for _, name := range []string{"instance", "vault", "key", "secret", "topic", "table", "bucket"} {
		t.Run("move "+name, func(t *testing.T) {
			path, body := h.path[name]+"/actions/changeCompartment", in(nil)

			switch name {
			case "bucket": // a bucket moves by an update
				path = h.path[name]
			case "table":
				body = map[string]any{"fromCompartmentId": config.DefaultTenancyOCID, "toCompartmentId": missingCompartment}
			}

			status, answer := h.do(http.MethodPost, path, body)
			assert.Equal(t, http.StatusNotFound, status, answer)
			assert.Contains(t, answer, `"NotAuthorizedOrNotFound"`)

			read := h.path[name]
			if name == "table" {
				read += "?compartmentId=" + config.DefaultTenancyOCID
			}

			status, answer = h.do(http.MethodGet, read, nil)
			assert.Equal(t, http.StatusOK, status, answer)
			assert.Contains(t, answer, config.DefaultTenancyOCID, "a refused move leaves the resource where it was")
		})
	}

	for _, path := range []string{"/20160918/users", "/20180401/alarms", "/20160918/vcns"} {
		t.Run("list "+path, func(t *testing.T) {
			status, answer := h.do(http.MethodGet, path+"?compartmentId="+missingCompartment, nil)
			assert.Equal(t, http.StatusNotFound, status, answer)
		})
	}
}

// TestObjectContentNamesNoCompartment: the content of an object is not read as a
// request that names a compartment.
func TestObjectContentNamesNoCompartment(t *testing.T) {
	h := newContainerHost(t)

	object := h.path["bucket"] + "/o/config.json"
	body := map[string]any{"compartmentId": missingCompartment}

	status, answer := h.do(http.MethodPut, object, body)
	require.Equal(t, http.StatusOK, status, answer)

	status, answer = h.do(http.MethodGet, object, nil)
	assert.Equal(t, http.StatusOK, status)
	assert.JSONEq(t, `{"compartmentId":"`+missingCompartment+`"}`, answer)
}
