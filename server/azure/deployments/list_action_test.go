package deployments

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	template "github.com/stackshy/cloudemu/v2/internal/armtemplate"
)

func TestListActionForwardsBodyAndProviderError(t *testing.T) {
	h := &Handler{}
	h.SetRouter(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]string
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body["signedServices"] != "b" {
			t.Fatalf("body: %v, error: %v", body, err)
		}
		if r.Method != http.MethodPost || r.URL.Path != "/resource/listAccountSas" {
			t.Fatalf("unexpected request %s %s", r.Method, r.URL)
		}
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(`{"error":{"code":"InvalidResourceType","message":"unsupported action"}}`))
	}))
	req := httptest.NewRequest(http.MethodPut, "/", nil)
	_, err := h.listCaller(req)("/resource", "listAccountSas", "2023-01-01", map[string]any{"signedServices": "b"})
	var got *template.Error
	if !errors.As(err, &got) || got.Code != "InvalidResourceType" || got.Message != "unsupported action" {
		t.Fatalf("action error: %v", err)
	}
}
