package ocirest_test

import (
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire/ocirest"
	opdriver "github.com/stackshy/cloudemu/v2/services/operations/driver"
)

func workRequestRecord() *opdriver.Operation {
	at := time.Date(2025, 6, 1, 12, 0, 0, 0, time.UTC)

	return &opdriver.Operation{
		Name: "ocid1.workrequest.oc1.iad.a", Kind: opdriver.KindWorkRequest, Service: "vcn",
		Parent: "ocid1.compartment.oc1..c", Type: "CREATE_VCN", Progress: 100,
		Resources: []opdriver.Resource{{Type: "vcn", Action: "CREATED", ID: "ocid1.vcn.oc1.iad.v", URL: "/20160918/vcns/v"}},
		Created:   at, Started: at, Ended: at,
	}
}

func TestWorkRequestOperationGolden(t *testing.T) {
	want, err := os.ReadFile("testdata/operation_work_request.golden")
	require.NoError(t, err)

	w := httptest.NewRecorder()
	ocirest.WriteJSON(w, httptest.NewRequest(http.MethodGet, "/", nil), http.StatusOK, ocirest.WorkRequest(workRequestRecord()))
	assert.Equal(t, string(want), w.Body.String())
}

func TestWorkRequestOperationStatus(t *testing.T) {
	for want, op := range map[string]*opdriver.Operation{
		"SUCCEEDED": {Service: "vcn"},
		"COMPLETED": {Service: "objectstorage"},
		"FAILED":    {Service: "objectstorage", Err: &opdriver.Error{Code: cerrors.Internal}},
		"CANCELED":  {Service: "vcn", Canceled: true},
	} {
		assert.Equal(t, want, ocirest.WorkRequest(op).Status)
	}
}

func TestAcceptWorkRequestOperation(t *testing.T) {
	r := httptest.NewRequest(http.MethodPost, "/20160918/vcns", nil)
	r = r.WithContext(opdriver.WithSlot(r.Context()))

	w := httptest.NewRecorder()
	ocirest.AcceptWorkRequest(w, r)
	assert.Empty(t, w.Header(), "a call that started no operation")

	opdriver.SlotFrom(r.Context()).Fill(*workRequestRecord())
	ocirest.AcceptWorkRequest(w, r)
	assert.Equal(t, "ocid1.workrequest.oc1.iad.a", w.Header().Get(ocirest.HeaderWorkRequestID))
}
