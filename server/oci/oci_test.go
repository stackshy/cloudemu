package oci_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/ociwork"
	ociprovider "github.com/stackshy/cloudemu/v2/providers/oci"
	"github.com/stackshy/cloudemu/v2/providers/operations"
	ociserver "github.com/stackshy/cloudemu/v2/server/oci"
	"github.com/stackshy/cloudemu/v2/server/wire/ocirest"
)

func TestNewServesWorkRequests(t *testing.T) {
	ops := operations.New(config.NewOptions().Clock, operations.Limits{})

	op, err := ops.Record(ociwork.Request(config.NewOptions(config.WithRegion("us-ashburn-1")),
		"compute", "ocid1.compartment.oc1..abc", "CREATE_INSTANCE"))
	require.NoError(t, err)

	ts := httptest.NewServer(ociserver.New(ociserver.Drivers{Operations: ops}))
	defer ts.Close()

	resp, err := ts.Client().Get(ts.URL + "/20160918/workRequests/" + op.Name)
	require.NoError(t, err)

	defer resp.Body.Close()

	require.Equal(t, http.StatusOK, resp.StatusCode)

	var wr ocirest.WorkRequestBody
	require.NoError(t, json.NewDecoder(resp.Body).Decode(&wr))
	assert.Equal(t, op.Name, wr.ID)
}

// TestNewWithoutOperationsHasNoPoller: a server assembled without a registry
// has no work requests to serve.
func TestNewWithoutOperationsHasNoPoller(t *testing.T) {
	ts := httptest.NewServer(ociserver.New(ociserver.Drivers{Region: "eu-frankfurt-1"}))
	defer ts.Close()

	resp, err := ts.Client().Get(ts.URL + "/20160918/workRequests?compartmentId=ocid1.compartment.oc1..abc")
	require.NoError(t, err)

	defer resp.Body.Close()

	assert.Equal(t, http.StatusNotImplemented, resp.StatusCode)
}

func TestUnroutedRequestIsNotImplemented(t *testing.T) {
	// No services have landed yet, so anything else falls through the empty
	// handler chain.
	srv := ociserver.New(ociserver.Drivers{})

	ts := httptest.NewServer(srv)
	defer ts.Close()

	resp, err := ts.Client().Get(ts.URL + "/20160918/instances?compartmentId=x")
	require.NoError(t, err)

	defer resp.Body.Close()

	assert.Equal(t, http.StatusNotImplemented, resp.StatusCode)
}

func TestDriversFromCarriesIdentity(t *testing.T) {
	p := ociprovider.New(
		config.WithTenancyOCID("ocid1.tenancy.oc1..custom"),
		config.WithCompartmentID("ocid1.compartment.oc1..dev"),
		config.WithRealm("oc2"),
		config.WithRegion("ap-mumbai-1"),
	)

	d := ociserver.DriversFrom(p)

	assert.Equal(t, "ocid1.tenancy.oc1..custom", d.TenancyOCID)
	assert.Equal(t, "ocid1.compartment.oc1..dev", d.CompartmentID)
	assert.Equal(t, "oc2", d.Realm)
	assert.Equal(t, "ap-mumbai-1", d.Region)
	assert.NotNil(t, d.ResourceDiscovery)
	assert.Nil(t, d.K8sAPI, "K8sAPI is injected by the caller, not the provider")
}

func TestDriversFromProviderBuildsServer(t *testing.T) {
	p := ociprovider.New()

	srv := ociserver.New(ociserver.DriversFrom(p))
	require.NotNil(t, srv)

	ts := httptest.NewServer(srv)
	defer ts.Close()

	resp, err := ts.Client().Get(ts.URL + "/20160918/workRequests?compartmentId=" + config.DefaultTenancyOCID)
	require.NoError(t, err)

	defer resp.Body.Close()

	assert.Equal(t, http.StatusOK, resp.StatusCode)
}

// New wires the Notifications handler's compartment check from Identity, so a
// topic create into a compartment that does not exist is 404 while the tenancy
// root, which always exists, is accepted.
func TestNotificationsCompartmentCheckIsWiredFromIdentity(t *testing.T) {
	srv := ociserver.New(ociserver.DriversFrom(ociprovider.New()))

	ts := httptest.NewServer(srv)
	defer ts.Close()

	create := func(compartmentID string) int {
		t.Helper()

		body := strings.NewReader(`{"name":"wired-` + strconv.Itoa(len(compartmentID)) +
			`","compartmentId":"` + compartmentID + `"}`)

		resp, err := ts.Client().Post(ts.URL+"/20181201/topics", "application/json", body)
		require.NoError(t, err)

		defer resp.Body.Close()

		return resp.StatusCode
	}

	assert.Equal(t, http.StatusNotFound, create("ocid1.compartment.oc1..bogus"))
	assert.Equal(t, http.StatusCreated, create(config.DefaultTenancyOCID))
}

// TestNoSQLHandlerIsRegistered checks the NoSQL surface is reachable once the
// driver is wired, and that the shared work request poller still owns its own
// path under the same API version.
func TestNoSQLHandlerIsRegistered(t *testing.T) {
	p := ociprovider.New(config.WithCompartmentID("ocid1.compartment.oc1..dev"))

	ts := httptest.NewServer(ociserver.New(ociserver.DriversFrom(p)))
	defer ts.Close()

	resp, err := ts.Client().Get(ts.URL + "/20190828/tables?compartmentId=ocid1.compartment.oc1..dev")
	require.NoError(t, err)

	defer resp.Body.Close()

	require.Equal(t, http.StatusOK, resp.StatusCode)

	var coll struct {
		Items []map[string]any `json:"items"`
	}

	require.NoError(t, json.NewDecoder(resp.Body).Decode(&coll))
	assert.Empty(t, coll.Items)

	polled, err := ts.Client().Get(ts.URL + "/20190828/workRequests?compartmentId=ocid1.compartment.oc1..dev")
	require.NoError(t, err)

	defer polled.Body.Close()

	assert.Equal(t, http.StatusOK, polled.StatusCode)
}
