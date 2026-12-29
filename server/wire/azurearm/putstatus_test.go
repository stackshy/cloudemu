package azurearm

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	opdriver "github.com/stackshy/cloudemu/v2/services/operations/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

// putFake answers GET 200 once "exists" is set and replays a fixed PUT reply.
// A PUT with op set starts an operation, as an intercepted driver call does.
type putFake struct {
	exists     bool
	putStatus  int
	putBody    string
	op         bool
	putHeaders map[string]string
	region     string // the region the PUT ran in
}

func (f *putFake) serve(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodGet {
		if !f.exists {
			WriteError(w, Entry{Status: http.StatusNotFound, Code: "ResourceNotFound"}, "missing")
			return
		}

		WriteJSON(w, http.StatusOK, map[string]string{})

		return
	}

	req, _ := scope.FromContext(r.Context())
	f.region = req.Region

	for k, v := range f.putHeaders {
		w.Header().Set(k, v)
	}

	if f.op {
		const url = "/subscriptions/s/providers/Microsoft.Network/locations/westus/operationStatuses/op"

		opdriver.SlotFrom(r.Context()).Fill(opdriver.Operation{
			Name: strings.ToLower(url), ResultPath: url, Service: "Microsoft.Network", Kind: opdriver.KindARM,
		})
	}

	w.WriteHeader(f.putStatus)
	_, _ = w.Write([]byte(f.putBody))
}

const putPath = "/subscriptions/s/resourceGroups/rg/providers/Microsoft.Network/vnets/v"

func runPut(f *putFake, body string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(http.MethodPut, putPath, strings.NewReader(body))
	r = r.WithContext(opdriver.WithSlot(r.Context()))

	w := httptest.NewRecorder()
	ServePut(w, r, f.serve)

	return w
}

func TestServePutStatusAndHeaders(t *testing.T) {
	const poll = "/locations/westus/operationStatuses/op"

	cases := []struct {
		name       string
		fake       putFake
		wantStatus int
		wantOp     string // substring of Azure-AsyncOperation, "" for none
		wantBody   string
	}{
		{"create", putFake{putStatus: http.StatusOK, putBody: `{"location":"West US"}`, op: true}, http.StatusCreated,
			poll, `"location":"West US"`},
		{"replace", putFake{exists: true, putStatus: http.StatusOK, putBody: `{"name":"v"}`, op: true}, http.StatusOK, poll, `"name":"v"`},
		{"no operation", putFake{putStatus: http.StatusOK, putBody: `{}`}, http.StatusCreated, "", "{}"},
		{"error passes through", putFake{putStatus: http.StatusBadRequest, putBody: `{"error":{"code":"X"}}`},
			http.StatusBadRequest, "", `"code":"X"`},
		{"accepted keeps its status", putFake{putStatus: http.StatusAccepted}, http.StatusAccepted, "", ""},
		{"non-JSON body is not sent", putFake{putStatus: http.StatusOK, putBody: "<script>x</script>", op: true},
			http.StatusCreated, poll, ""},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			w := runPut(&tc.fake, "{}")

			if w.Code != tc.wantStatus {
				t.Fatalf("status %d, want %d", w.Code, tc.wantStatus)
			}

			op := strings.Join(w.Header()[asyncOperationHeader], "") //nolint:staticcheck // ARM's spelling is not canonical
			if (tc.wantOp != "") != (op != "") || !strings.Contains(op, tc.wantOp) {
				t.Fatalf("Azure-AsyncOperation %q, want it to contain %q", op, tc.wantOp)
			}

			if tc.wantOp != "" && w.Header().Get(retryAfterHeader) != "0" {
				t.Fatalf("Retry-After %q, want 0", w.Header().Get(retryAfterHeader))
			}

			if !strings.Contains(w.Body.String(), tc.wantBody) || (tc.wantBody == "" && w.Body.Len() != 0) {
				t.Fatalf("body %q, want %q", w.Body.String(), tc.wantBody)
			}

			if w.Body.Len() > 0 && w.Header().Get(contentTypeHeader) != ContentType {
				t.Fatalf("content type %q", w.Header().Get(contentTypeHeader))
			}
		})
	}
}

// TestServePutRegion: the call runs in the region of the body, which its poll
// URL names.
func TestServePutRegion(t *testing.T) {
	for body, want := range map[string]string{`{"location":"West US 2"}`: "westus2", `{}`: "", `not json`: ""} {
		f := putFake{putStatus: http.StatusOK, putBody: "{}"}
		runPut(&f, body)

		if f.region != want {
			t.Errorf("PUT %s ran in %q, want %q", body, f.region, want)
		}
	}
}
