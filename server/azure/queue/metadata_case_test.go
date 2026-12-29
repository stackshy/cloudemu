package queue_test

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stackshy/cloudemu/v2"
	azureserver "github.com/stackshy/cloudemu/v2/server/azure"
)

// Queue metadata names come back lower-case in the raw Get Queue Metadata
// headers and the raw List Queues XML.
func TestQueueMetadataNamesStayLowercase(t *testing.T) {
	h := azureserver.NewFromProvider(cloudemu.NewAzure())

	do := func(method, target string, hdr map[string]string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, target, http.NoBody)
		req.Header.Set("User-Agent", "azsdk-go-azqueue/v1.0.1")

		for k, v := range hdr {
			req.Header[k] = []string{v}
		}

		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)

		if rec.Code >= http.StatusBadRequest {
			t.Fatalf("%s %s: %d %s", method, target, rec.Code, rec.Body.String())
		}

		return rec
	}

	do(http.MethodPut, "/metaq", map[string]string{"x-ms-meta-createdBy": "x"})

	rec := do(http.MethodGet, "/metaq?comp=metadata", nil)
	if _, ok := rec.Result().Header["x-ms-meta-createdby"]; !ok {
		t.Errorf("x-ms-meta-createdby missing in %v", rec.Result().Header)
	}

	rec = do(http.MethodGet, "/?comp=list&include=metadata", nil)
	if body := rec.Body.String(); !strings.Contains(body, "<createdby>x</createdby>") {
		t.Errorf("list queues metadata not lower-case: %s", body)
	}
}
