package vpc_test

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/features/chaos"
	awsvpc "github.com/stackshy/cloudemu/v2/providers/aws/vpc"
	gcpvpc "github.com/stackshy/cloudemu/v2/providers/gcp/vpc"
	"github.com/stackshy/cloudemu/v2/server/gcp/vpc"
	netdriver "github.com/stackshy/cloudemu/v2/services/networking/driver"
)

// refusedInserts are inserts that the provider's rules refuse with 400.
func refusedInserts() map[string]string {
	return map[string]string{
		"global/networks":                 `{"name":"Bad"}`,
		"regions/us-central1/subnetworks": `{"name":"s","purpose":"WEB"}`,
		"global/firewalls":                `{"name":"f"}`,
		"regions/us-central1/routers":     `{"name":"r"}`,
		"global/routes":                   `{"name":"r"}`,
	}
}

func insertCode(net netdriver.Networking, path, body string) int {
	rec := httptest.NewRecorder()
	vpc.New(net, nil).ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/compute/v1/projects/p/"+path, strings.NewReader(body)))

	return rec.Code
}

// TestWrappedDriverKeepsNetworkRules: the rules live behind an optional
// capability of the driver, so they must still apply when it is wrapped.
func TestWrappedDriverKeepsNetworkRules(t *testing.T) {
	wrapped := chaos.WrapNetworking(gcpvpc.New(config.NewOptions()), chaos.New(config.RealClock{}))

	for path, body := range refusedInserts() {
		if got := insertCode(wrapped, path, body); got != http.StatusBadRequest {
			t.Errorf("POST %s %s = %d, want 400", path, body, got)
		}
	}
}

// TestInsertsNeedTheProviderRules: a networking driver without the rules
// answers 501 rather than storing a resource nothing has checked.
func TestInsertsNeedTheProviderRules(t *testing.T) {
	for path, body := range refusedInserts() {
		if got := insertCode(awsvpc.New(config.NewOptions()), path, body); got != http.StatusNotImplemented {
			t.Errorf("POST %s = %d, want 501", path, got)
		}
	}
}
