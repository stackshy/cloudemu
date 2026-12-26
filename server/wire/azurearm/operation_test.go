package azurearm_test

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire/azurearm"
	opdriver "github.com/stackshy/cloudemu/v2/services/operations/driver"
)

const (
	pollPath   = "/subscriptions/s/providers/microsoft.compute/locations/eastus/operationstatuses/op-1"
	resultPath = "/subscriptions/s/providers/microsoft.compute/locations/eastus/operationresults/op-1"
	pollURL    = "/subscriptions/s/providers/Microsoft.Compute/locations/eastus/operationStatuses/op-1" // pollPath as ARM spells it
	resultURL  = "/subscriptions/s/providers/Microsoft.Compute/locations/eastus/operationResults/op-1"  // resultPath as ARM spells it
	groupPath  = "/subscriptions/s/operationresults/rg"
)

func armRecord() *opdriver.Operation {
	at := time.Date(2025, 6, 1, 12, 0, 0, 0, time.UTC)

	return &opdriver.Operation{Name: pollPath, Kind: opdriver.KindARM, Created: at, Started: at, Ended: at}
}

func blocked() *opdriver.Error {
	return &opdriver.Error{Code: cerrors.FailedPrecondition, Reason: "ResourceGroupDeletionBlocked", Message: "vnet is in use"}
}

func checkGolden(t *testing.T, name string, w *httptest.ResponseRecorder) {
	t.Helper()

	want, err := os.ReadFile(filepath.Join("testdata", name+".golden"))
	if err != nil {
		t.Fatal(err)
	}

	if got := w.Body.String(); got != string(want) {
		t.Errorf("%s:\n got %s\nwant %s", name, got, want)
	}
}

func TestAcceptAsyncOperationHeaders(t *testing.T) {
	const (
		q    = "?api-version=2024-03-01"
		base = "http://arm.test"
	)

	for _, tc := range []struct {
		name  string
		op    *opdriver.Operation
		query string
		want  http.Header
	}{
		{"no operation", nil, q, http.Header{}},
		{
			"status only", &opdriver.Operation{Name: pollPath, Service: "Microsoft.Compute", Kind: opdriver.KindARM}, q,
			http.Header{"Azure-AsyncOperation": {base + pollURL + q}, "Retry-After": {"0"}},
		},
		{
			"status and result", &opdriver.Operation{Name: pollPath, Service: "Microsoft.Compute", Kind: opdriver.KindARM, ResultPath: resultPath}, q,
			http.Header{"Azure-AsyncOperation": {base + pollURL + q}, "Location": {base + resultPath + q}, "Retry-After": {"0"}},
		},
		{
			"result only", &opdriver.Operation{Name: resultPath, Service: "Microsoft.Compute", Kind: opdriver.KindARM, ResultPath: resultPath}, q,
			http.Header{"Location": {base + resultURL + q}, "Retry-After": {"0"}},
		},
		{
			"group result", &opdriver.Operation{Name: groupPath, Service: "Microsoft.Resources", Kind: opdriver.KindARM, ResultPath: groupPath}, q,
			http.Header{"Location": {base + groupPath + q}, "Retry-After": {"0"}},
		},
		{
			"operation location", &opdriver.Operation{Name: pollPath, Service: "Microsoft.Compute", Kind: opdriver.KindARMOpLocation}, q,
			http.Header{"Operation-Location": {base + pollURL + q}, "Retry-After": {"0"}},
		},
		{
			"no api-version", &opdriver.Operation{Name: pollPath, Service: "Microsoft.Compute", Kind: opdriver.KindARM}, "",
			http.Header{"Azure-AsyncOperation": {base + pollURL}, "Retry-After": {"0"}},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := httptest.NewRequest(http.MethodPut, base+"/subscriptions/s/resourceGroups/rg"+tc.query, nil)
			r = r.WithContext(opdriver.WithSlot(r.Context()))

			if tc.op != nil {
				opdriver.SlotFrom(r.Context()).Fill(*tc.op)
			}

			w := httptest.NewRecorder()
			azurearm.AcceptAsync(w, r)

			if got := w.Header(); !reflect.DeepEqual(got, tc.want) {
				t.Errorf("headers = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestWriteOperationStatusGolden(t *testing.T) {
	failed, canceled := armRecord(), armRecord()
	failed.Err, canceled.Canceled = blocked(), true

	for name, op := range map[string]*opdriver.Operation{
		"operation_status": armRecord(), "operation_status_failed": failed, "operation_status_canceled": canceled,
	} {
		w := httptest.NewRecorder()
		azurearm.WriteOperationStatus(w, op, nil)

		if w.Code != http.StatusOK {
			t.Errorf("%s: status %d, want 200", name, w.Code)
		}

		checkGolden(t, name, w)
	}
}

// TestOperationStatusErrorWithoutReason: a failure whose provider named no
// reason gets the code WriteCErr answers for it.
func TestOperationStatusErrorWithoutReason(t *testing.T) {
	op := armRecord()
	op.Err = &opdriver.Error{Code: cerrors.NotFound, Message: "gone"}

	w := httptest.NewRecorder()
	azurearm.WriteOperationStatus(w, op, nil)

	var body struct{ Error struct{ Code string } }
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil || body.Error.Code != "ResourceNotFound" {
		t.Errorf("error code = %q (%v), want ResourceNotFound", body.Error.Code, err)
	}
}

// rendered is a renderer that answers with its fields.
type rendered struct {
	body json.RawMessage
	err  error
}

func (r rendered) RenderOperationResult(*opdriver.Operation) (json.RawMessage, error) {
	return r.body, r.err
}

func TestWriteOperationResult(t *testing.T) {
	failed := armRecord()
	failed.Err = blocked()

	for _, tc := range []struct {
		name     string
		op       *opdriver.Operation
		renderer azurearm.ResultRenderer
		code     int
		body     string
	}{
		{"no renderer", armRecord(), nil, http.StatusOK, ""},
		{"no result", armRecord(), rendered{}, http.StatusOK, ""},
		{"result", armRecord(), rendered{body: json.RawMessage(`{"commandOutput":"ok"}`)}, http.StatusOK, `{"commandOutput":"ok"}` + "\n"},
		{"render error", armRecord(), rendered{err: errors.New("boom")}, http.StatusInternalServerError, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := httptest.NewRecorder()
			azurearm.WriteOperationResult(w, tc.op, tc.renderer)

			if w.Code != tc.code || (tc.code == http.StatusOK && w.Body.String() != tc.body) {
				t.Errorf("%d %q, want %d %q", w.Code, w.Body, tc.code, tc.body)
			}
		})
	}

	w := httptest.NewRecorder()
	azurearm.WriteOperationResult(w, failed, rendered{body: json.RawMessage(`{}`)})

	if w.Code != http.StatusConflict {
		t.Errorf("failed operation: status %d, want 409", w.Code)
	}

	checkGolden(t, "operation_result_failed", w)
}
