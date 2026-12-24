package azure

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/server/wire/azurearm"
)

const opSub = "/subscriptions/s1"

// opStub issues an operation on PUT /start and answers polls with the issue time.
func opStub() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPut {
			w.Header().Set("Location", "https://h"+opSub+"/providers/Microsoft.Compute/locations/eastus/operationresults/Op1?api-version=1")
			w.Header()["Azure-AsyncOperation"] = []string{"https://h" + opSub + "/providers/Microsoft.Compute/locations/eastus/operationStatuses/op2"}
			w.WriteHeader(http.StatusAccepted)

			return
		}

		start, _ := azurearm.OperationStart(r.Context())
		_, _ = w.Write([]byte(start.Format(time.RFC3339)))
	})
}

func TestAsyncOpsRejectsUnknownAndServesIssued(t *testing.T) {
	clock := config.NewFakeClock(time.Date(2030, 5, 6, 7, 8, 9, 0, time.UTC))
	h := newAsyncOps(opStub(), clock)

	do := func(method, path string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(method, path, nil))

		return rec
	}

	for _, p := range []string{
		opSub + "/providers/Microsoft.Compute/locations/eastus/operationStatuses/totally-bogus",
		opSub + "/providers/Microsoft.Compute/locations/eastus/operationresults/nope",
		opSub + "/operationresults/nope",
	} {
		if rec := do(http.MethodGet, p); rec.Code != http.StatusNotFound {
			t.Errorf("GET %s = %d, want 404", p, rec.Code)
		}
	}

	if rec := do(http.MethodPut, opSub+"/start"); rec.Code != http.StatusAccepted {
		t.Fatalf("PUT = %d", rec.Code)
	}

	clock.Advance(time.Hour)

	for _, p := range []string{
		opSub + "/providers/Microsoft.Compute/locations/eastus/operationresults/op1",
		opSub + "/providers/Microsoft.Compute/locations/eastus/operationStatuses/op2",
		// azurerm joins an endpoint ending in "/" with the issued path.
		"/" + opSub + "/providers/Microsoft.Compute/locations/eastus/operationStatuses/op2",
	} {
		rec := do(http.MethodGet, p)
		if rec.Code != http.StatusOK || rec.Body.String() != "2030-05-06T07:08:09Z" {
			t.Errorf("GET %s = %d %q, want 200 with the issue time", p, rec.Code, rec.Body.String())
		}
	}
}
