package oci_test

import (
	"fmt"
	"net/http"
	"testing"

	"github.com/oracle/oci-go-sdk/v65/common"

	"github.com/stackshy/cloudemu/v2/internal/servetest"
)

// TestUnknownPathNotImplemented sends the SDK to a collection no OCI service
// has: it must read a NotImplemented service error with the request id.
func TestUnknownPathNotImplemented(t *testing.T) {
	net := newSDKNet(t)

	gap := &servetest.Gap{Issues: []string{"E1"}, Symptom: "text/plain"}

	servetest.Expect(t, gap, "unknown path", func() error {
		req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, "/frobs", http.NoBody)
		if err != nil {
			return err
		}

		resp, err := net.Call(t.Context(), req)
		if resp != nil && resp.Body != nil {
			defer resp.Body.Close()
		}

		failure, ok := common.IsServiceError(err)
		if !ok {
			return fmt.Errorf("GET /frobs: %w, want a service error", err)
		}

		if failure.GetHTTPStatusCode() != http.StatusNotImplemented || failure.GetCode() != "NotImplemented" ||
			failure.GetOpcRequestID() == "" {
			return fmt.Errorf("GET /frobs: %d %s, request id %q, Content-Type %s; want 501 NotImplemented with a request id",
				failure.GetHTTPStatusCode(), failure.GetCode(), failure.GetOpcRequestID(), resp.Header.Get("Content-Type"))
		}

		return nil
	})
}
