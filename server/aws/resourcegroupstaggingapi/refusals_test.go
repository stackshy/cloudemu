package resourcegroupstaggingapi_test

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stackshy/cloudemu/v2"
	awsserver "github.com/stackshy/cloudemu/v2/server/aws"
)

// TestRefusals pins the answers to a request the Resource Groups Tagging API
// refuses as a whole.
func TestRefusals(t *testing.T) {
	many := `["` + strings.Repeat(`arn:aws:s3:::b","`, 20) + `arn:aws:s3:::b"]`

	h := awsserver.New(awsserver.DriversFrom(cloudemu.NewAWS()))

	for _, tc := range []struct{ op, body, want string }{
		{"GetTagValues", `{}`, `{"Message":"Key is required","__type":"ValidationException"}`},
		{"TagResources", `{"Tags":{"k":"v"}}`, `{"Message":"1 validation error detected: ResourceARNList must have at least 1 element","__type":"ValidationException"}`},
		{"UntagResources", `{"TagKeys":["k"]}`, `{"Message":"1 validation error detected: ResourceARNList must have at least 1 element","__type":"ValidationException"}`},
		{"TagResources", `{"ResourceARNList":` + many + `,"Tags":{"k":"v"}}`, `{"Message":"1 validation error detected: Value at 'resourceARNList' failed to satisfy constraint: Member must have length less than or equal to 20","__type":"ValidationException"}`},
		{"UntagResources", `{"ResourceARNList":` + many + `,"TagKeys":["k"]}`, `{"Message":"1 validation error detected: Value at 'resourceARNList' failed to satisfy constraint: Member must have length less than or equal to 20","__type":"ValidationException"}`},
	} {
		r := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(tc.body))
		r.Header.Set("X-Amz-Target", "ResourceGroupsTaggingAPI_20170126."+tc.op)
		r.Header.Set("Content-Type", "application/x-amz-json-1.1")

		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)

		if got := strings.TrimSpace(w.Body.String()); w.Code != http.StatusBadRequest || got != tc.want {
			t.Errorf("%s %.80s = %d %s, want 400 %s", tc.op, tc.body, w.Code, got, tc.want)
		}
	}
}
