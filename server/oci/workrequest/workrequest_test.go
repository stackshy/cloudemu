package workrequest_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/ociwork"
	"github.com/stackshy/cloudemu/v2/providers/operations"
	"github.com/stackshy/cloudemu/v2/server/oci/workrequest"
	"github.com/stackshy/cloudemu/v2/server/wire/ocirest"
)

func newStore() *operations.Mock {
	return operations.New(config.NewFakeClock(time.Date(2026, 8, 8, 12, 0, 0, 0, time.UTC)), operations.Limits{})
}

// accept records a finished work request and returns its id.
func accept(t *testing.T, s *operations.Mock, operation, compartmentID string) string {
	t.Helper()

	op, err := s.Record(ociwork.Request(config.NewOptions(config.WithRegion("us-ashburn-1")), "compute", compartmentID, operation))
	require.NoError(t, err)

	return op.Name
}

func TestHandlerMatches(t *testing.T) {
	h := workrequest.NewHandler(newStore())

	tests := []struct {
		name   string
		method string
		path   string
		expect bool
	}{
		{name: "core version prefix", method: http.MethodGet, path: "/20160918/workRequests/ocid1.workrequest.oc1.iad.a", expect: true},
		{name: "another service version prefix", method: http.MethodGet, path: "/20180222/workRequests/ocid1.workrequest.oc1.iad.a", expect: true},
		{name: "collection", method: http.MethodGet, path: "/20160918/workRequests", expect: true},
		{name: "errors sub-collection", method: http.MethodGet, path: "/20160918/workRequests/abc/errors", expect: true},
		{name: "non-GET is not claimed", method: http.MethodPost, path: "/20160918/workRequests", expect: false},
		{name: "unrelated path", method: http.MethodGet, path: "/20160918/instances", expect: false},
		{name: "too many trailing segments", method: http.MethodGet, path: "/20160918/workRequests/a/b/c", expect: false},
		{name: "unversioned object storage poll", method: http.MethodGet, path: "/workRequests/ocid1.workrequest.oc1.iad.a", expect: true},
		{name: "object key named workRequests", method: http.MethodGet, path: "/n/ns/b/tfb/o/workRequests/x", expect: false},
		{name: "bucket named workRequests", method: http.MethodGet, path: "/n/ns/b/workRequests", expect: false},
		{name: "PAR redemption of a workRequests key", method: http.MethodGet, path: "/p/tok/n/ns/b/tfb/o/workRequests", expect: false},
		{name: "non-version prefix", method: http.MethodGet, path: "/v1/workRequests/abc", expect: false},
		{name: "workRequests after a resource", method: http.MethodGet, path: "/20160918/vcns/workRequests", expect: false},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(tc.method, tc.path, nil)
			assert.Equal(t, tc.expect, h.Matches(req))
		})
	}
}

func TestHandlerServesSingleRequest(t *testing.T) {
	s := newStore()
	id := accept(t, s, "CREATE_INSTANCE", "ocid1.compartment.oc1..abc")
	h := workrequest.NewHandler(s)

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/20160918/workRequests/"+id, nil))

	require.Equal(t, http.StatusOK, rec.Code)

	var wr ocirest.WorkRequestBody
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &wr))
	assert.Equal(t, id, wr.ID)
	assert.Equal(t, "SUCCEEDED", wr.Status)
}

func TestHandlerUnknownRequestIs404(t *testing.T) {
	h := workrequest.NewHandler(newStore())

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/20160918/workRequests/nope", nil))

	assert.Equal(t, http.StatusNotFound, rec.Code)

	var body ocirest.ErrorBody
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
	assert.Equal(t, "NotAuthorizedOrNotFound", body.Code)
}

func TestHandlerSubCollectionsAreEmpty(t *testing.T) {
	s := newStore()
	id := accept(t, s, "CREATE_INSTANCE", "c")
	h := workrequest.NewHandler(s)

	for _, sub := range []string{"errors", "logs"} {
		t.Run(sub, func(t *testing.T) {
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/20160918/workRequests/"+id+"/"+sub, nil))

			assert.Equal(t, http.StatusOK, rec.Code)
			assert.JSONEq(t, `[]`, rec.Body.String())
		})
	}
}

func TestHandlerListsByCompartment(t *testing.T) {
	s := newStore()
	accept(t, s, "CREATE_INSTANCE", "compartment-a")
	accept(t, s, "CREATE_VCN", "compartment-b")
	h := workrequest.NewHandler(s)

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet,
		"/20160918/workRequests?compartmentId=compartment-a", nil))

	require.Equal(t, http.StatusOK, rec.Code)

	var got []ocirest.WorkRequestBody
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &got))
	require.Len(t, got, 1)
	assert.Equal(t, "CREATE_INSTANCE", got[0].OperationType)
}

func TestHandlerListRequiresCompartmentID(t *testing.T) {
	// Real OCI ListWorkRequests 400s without compartmentId rather than
	// listing across every compartment.
	s := newStore()
	accept(t, s, "CREATE_INSTANCE", "compartment-a")
	h := workrequest.NewHandler(s)

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/20160918/workRequests", nil))

	require.Equal(t, http.StatusBadRequest, rec.Code)

	var body ocirest.ErrorBody
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
	assert.Equal(t, "InvalidParameter", body.Code)
}

func TestHandlerEchoesRequestID(t *testing.T) {
	s := newStore()
	id := accept(t, s, "CREATE_INSTANCE", "compartment-a")
	h := workrequest.NewHandler(s)

	req := httptest.NewRequest(http.MethodGet, "/20160918/workRequests/"+id, nil)
	req.Header.Set(ocirest.HeaderRequestID, "caller-supplied-id")

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	assert.Equal(t, "caller-supplied-id", rec.Header().Get(ocirest.HeaderRequestID))
}
