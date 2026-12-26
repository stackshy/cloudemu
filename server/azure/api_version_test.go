package azure_test

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/internal/servetest"
	azureserver "github.com/stackshy/cloudemu/v2/server/azure"
)

// TestMissingAPIVersionOnUnknownPath: ARM asks for api-version before it looks
// at the resource provider, so a path nothing serves answers 400
// MissingApiVersionParameter, not 501.
func TestMissingAPIVersionOnUnknownPath(t *testing.T) {
	ts := httptest.NewServer(azureserver.NewFromProvider(cloudemu.NewAzure()))
	defer ts.Close()

	for _, path := range []string{
		"/subscriptions/00000000-0000-0000-0000-000000000000/resourceGroups/rg/providers/Microsoft.Frob/widgets/w",
		"/subscriptions/00000000-0000-0000-0000-000000000000/frobs",
		"/providers/Microsoft.Frob/operations",
		"/tenants/t/frobs",
	} {
		gap := &servetest.Gap{Issues: []string{"D4"}, Symptom: "501"}

		servetest.Expect(t, gap, path, func() error {
			resp, err := ts.Client().Get(ts.URL + path)
			if err != nil {
				return err
			}
			defer resp.Body.Close()

			body, err := io.ReadAll(resp.Body)
			if err != nil {
				return err
			}

			if resp.StatusCode != http.StatusBadRequest || !strings.Contains(string(body), "MissingApiVersionParameter") {
				return fmt.Errorf("GET %s: %d %s, want 400 MissingApiVersionParameter", path, resp.StatusCode, body)
			}

			return nil
		})
	}
}
