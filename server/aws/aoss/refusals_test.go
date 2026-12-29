package aoss_test

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stackshy/cloudemu/v2/config"
	aossprov "github.com/stackshy/cloudemu/v2/providers/aws/aoss"
	aosssrv "github.com/stackshy/cloudemu/v2/server/aws/aoss"
)

// TestPolicyDocumentRefusals pins the answers to a policy document that is
// empty or not JSON, also when another field of the request is wrong too.
func TestPolicyDocumentRefusals(t *testing.T) {
	h := aosssrv.New(aossprov.New(config.NewOptions()))

	for _, op := range []string{
		"CreateSecurityPolicy", "UpdateSecurityPolicy", "CreateAccessPolicy", "UpdateAccessPolicy",
		"CreateLifecyclePolicy", "UpdateLifecyclePolicy",
	} {
		for policy, message := range map[string]string{"": "policy is required", "{": "policy is not valid JSON"} {
			r := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(`{"type":"gone","policy":"`+policy+`"}`))
			r.Header.Set("X-Amz-Target", "OpenSearchServerless."+op)
			r.Header.Set("Content-Type", "application/x-amz-json-1.0")

			w := httptest.NewRecorder()
			h.ServeHTTP(w, r)

			body, err := io.ReadAll(w.Body)
			if err != nil {
				t.Fatal(err)
			}

			want := `{"Message":"` + message + `","__type":"ValidationException"}`
			if got := strings.TrimSpace(string(body)); w.Code != http.StatusBadRequest || got != want {
				t.Errorf("%s with policy %q = %d %s, want 400 %s", op, policy, w.Code, got, want)
			}
		}
	}
}
