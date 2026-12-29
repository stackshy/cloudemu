package elbv2_test

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/stackshy/cloudemu/v2/internal/servetest"
	"github.com/stackshy/cloudemu/v2/server/aws/elbv2"
	lbdriver "github.com/stackshy/cloudemu/v2/services/loadbalancer/driver"
)

// A backend without the optional trust store / capacity interfaces answers
// UnsupportedProtocol instead of panicking.
func TestTrustStoreOpsUnsupportedBackend(t *testing.T) {
	h := elbv2.New(struct{ lbdriver.LoadBalancer }{})

	for _, op := range []string{
		"CreateTrustStore", "DescribeTrustStores", "ModifyTrustStore", "DeleteTrustStore", "GetTrustStoreCaCertificatesBundle",
		"AddTrustStoreRevocations", "RemoveTrustStoreRevocations", "DescribeTrustStoreRevocations",
		"GetTrustStoreRevocationContent", "DescribeTrustStoreAssociations", "DeleteSharedTrustStoreAssociation",
		"GetResourcePolicy", "DescribeCapacityReservation", "ModifyCapacityReservation",
	} {
		req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(url.Values{"Action": {op}}.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.Header.Set("Authorization",
			"AWS4-HMAC-SHA256 Credential=t/20260101/us-east-1/elasticloadbalancing/aws4_request, SignedHeaders=host, Signature=x")

		if !servetest.Claims(h, req) {
			t.Fatalf("%s: handler does not claim the action", op)
		}

		// The server parses the form before it routes.
		if err := req.ParseForm(); err != nil {
			t.Fatal(err)
		}

		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)

		if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "UnsupportedProtocol") {
			t.Errorf("%s: %d %s", op, rec.Code, rec.Body.String())
		}
	}
}
