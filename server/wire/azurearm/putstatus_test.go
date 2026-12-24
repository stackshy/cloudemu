package azurearm

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// putFake answers GET 200 once "exists" is set and replays a fixed PUT reply.
type putFake struct {
	exists     bool
	putStatus  int
	putBody    string
	putHeaders map[string]string
	parentLoc  string
}

func (f *putFake) serve(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodGet {
		if strings.HasSuffix(r.URL.Path, "/vnets/v") && f.parentLoc != "" {
			WriteJSON(w, http.StatusOK, map[string]string{"location": f.parentLoc})
			return
		}

		if !f.exists {
			WriteError(w, http.StatusNotFound, "ResourceNotFound", "missing")
			return
		}

		WriteJSON(w, http.StatusOK, map[string]string{})

		return
	}

	for k, v := range f.putHeaders {
		w.Header().Set(k, v)
	}

	if f.putBody == "" {
		w.WriteHeader(f.putStatus)
		return
	}

	w.WriteHeader(f.putStatus)
	_, _ = w.Write([]byte(f.putBody))
}

func runPut(t *testing.T, path string, f *putFake) *httptest.ResponseRecorder {
	t.Helper()

	r := httptest.NewRequest(http.MethodPut, path, strings.NewReader("{}"))
	rp, ok := ParsePath(r.URL.Path)
	if !ok {
		t.Fatalf("bad path %s", path)
	}

	w := httptest.NewRecorder()
	ServePut(w, r, rp, PutTarget{Provider: "Microsoft.Network", DefaultLocation: "eastus", OperationID: func() string { return "op" }}, f.serve)

	return w
}

const putPath = "/subscriptions/s/resourceGroups/rg/providers/Microsoft.Network/vnets/v"

func TestServePutStatusAndHeaders(t *testing.T) {
	cases := []struct {
		name       string
		fake       putFake
		path       string
		wantStatus int
		wantOp     string // substring of Azure-AsyncOperation, "" for none
		wantBody   string
	}{
		{"create", putFake{putStatus: http.StatusOK, putBody: `{"location":"West US"}`}, putPath, http.StatusCreated,
			"/locations/westus/operationStatuses/op", `"location":"West US"`},
		{"replace", putFake{exists: true, putStatus: http.StatusOK, putBody: `{"location":"northeurope"}`}, putPath, http.StatusOK,
			"/locations/northeurope/", "northeurope"},
		{"child takes the parent's region", putFake{putStatus: http.StatusOK, putBody: `{"name":"s"}`, parentLoc: "uksouth"},
			putPath + "/subnets/s", http.StatusCreated, "/locations/uksouth/", `"name":"s"`},
		{"no region falls back", putFake{putStatus: http.StatusOK, putBody: `{}`}, putPath + "/subnets/s", http.StatusCreated,
			"/locations/eastus/", "{}"},
		{"error passes through", putFake{putStatus: http.StatusBadRequest, putBody: `{"error":{"code":"X"}}`}, putPath,
			http.StatusBadRequest, "", `"code":"X"`},
		{"accepted keeps its status", putFake{putStatus: http.StatusAccepted}, putPath, http.StatusAccepted, "", ""},
		{"non-JSON body is not sent", putFake{putStatus: http.StatusOK, putBody: "<script>x</script>"}, putPath,
			http.StatusCreated, "/operationStatuses/", ""},
		{"handler header kept", putFake{putStatus: http.StatusOK, putBody: `{}`,
			putHeaders: map[string]string{"Azure-AsyncOperation": "https://h/own"}}, putPath, http.StatusCreated, "https://h/own", "{}"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := tc.fake
			w := runPut(t, tc.path, &f)

			if w.Code != tc.wantStatus {
				t.Fatalf("status %d, want %d", w.Code, tc.wantStatus)
			}

			op := w.Header().Get(asyncOperationHeader)
			if v := w.Header()[asyncOperationHeader]; len(v) > 0 { //nolint:staticcheck // ARM's spelling is not canonical
				op = v[0]
			}
			if (tc.wantOp == "") != (op == "") || !strings.Contains(op, tc.wantOp) {
				t.Fatalf("Azure-AsyncOperation %q, want it to contain %q", op, tc.wantOp)
			}

			if tc.wantOp != "" && w.Header().Get(retryAfterHeader) != "0" && tc.name != "handler header kept" {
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
