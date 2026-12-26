package azure

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/arm"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/runtime"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/sdkconfig"
	"github.com/stackshy/cloudemu/v2/server"
	"github.com/stackshy/cloudemu/v2/server/wire/azurearm"
)

const opSub = "/subscriptions/s1"

// opStub issues an operation on PUT /start and answers polls with the issue time.
type opStub struct{ http.HandlerFunc }

func (opStub) Matches(*http.Request) bool { return true }

func newOpStub() server.Handler {
	return opStub{func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPut {
			w.Header().Set("Location", "https://h"+opSub+"/providers/Microsoft.Compute/locations/eastus/operationresults/Op1?api-version=1")
			w.Header()["Azure-AsyncOperation"] = []string{"https://h" + opSub + "/providers/Microsoft.Compute/locations/eastus/operationStatuses/op2"}
			w.WriteHeader(http.StatusAccepted)

			return
		}

		start, _ := azurearm.OperationStart(r.Context())
		_, _ = w.Write([]byte(start.Format(time.RFC3339)))
	}}
}

func TestAsyncOpsRejectsUnknownAndServesIssued(t *testing.T) {
	clock := config.NewFakeClock(time.Date(2030, 5, 6, 7, 8, 9, 0, time.UTC))
	srv := server.MustNew(server.Gates{Cloud: "azure"}, newOpStub())
	h := newAsyncOps(srv, clock)
	srv.SetPreDispatch(h.poll)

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

// TestUnknownOperationNeedsToken: under EnforceAuth the SDK's poll of an
// operation nobody issued gets the gate's 401 with a token the emulator does
// not accept, and ARM's 404 with one it does.
func TestUnknownOperationNeedsToken(t *testing.T) {
	srv := New(Drivers{EnforceAuth: true, Tokens: realTokens()})
	ts := httptest.NewTLSServer(srv)
	t.Cleanup(ts.Close)

	for _, tc := range []struct {
		name, token, code string
		status            int
	}{
		{"refused token", "garbage", invalidTokenCode, http.StatusUnauthorized},
		{"accepted token", emulatorToken(t, srv, ts.Listener.Addr().String()), "NotFound", http.StatusNotFound},
	} {
		t.Run(tc.name, func(t *testing.T) {
			client, err := arm.NewClient("asyncops", "v1.0.0", sdkconfig.AzureTokenCredential(tc.token),
				sdkconfig.AzureClientOptions(ts.URL, ts.Client()))
			if err != nil {
				t.Fatal(err)
			}

			req, err := runtime.NewRequest(t.Context(), http.MethodGet, runtime.JoinPaths(client.Endpoint(), opSub,
				"/providers/Microsoft.Compute/locations/eastus/operationStatuses/nope")+"?api-version=2023-09-01")
			if err != nil {
				t.Fatal(err)
			}

			resp, err := client.Pipeline().Do(req)
			if err != nil {
				t.Fatal(err)
			}
			defer resp.Body.Close()

			var respErr *azcore.ResponseError
			if !errors.As(runtime.NewResponseError(resp), &respErr) || respErr.StatusCode != tc.status || respErr.ErrorCode != tc.code {
				t.Errorf("poll = %v, want %d %s", respErr, tc.status, tc.code)
			}
		})
	}
}
