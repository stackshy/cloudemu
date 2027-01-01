package virtualmachines_test

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stackshy/cloudemu/v2"
	azureserver "github.com/stackshy/cloudemu/v2/server/azure"
)

// A path longer than a run command is not that run command.
func TestRunCommandPathDepth(t *testing.T) {
	const base = "/subscriptions/00000000-0000-0000-0000-000000000000/providers/Microsoft.Compute/locations/eastus/runCommands/"

	p := cloudemu.NewAzure()
	ts := httptest.NewServer(azureserver.New(azureserver.Drivers{VirtualMachines: p.VirtualMachines}))
	t.Cleanup(ts.Close)

	for path, want := range map[string]int{
		"RunShellScript":       http.StatusOK,
		"RunShellScript/extra": http.StatusNotFound,
	} {
		res, err := ts.Client().Get(ts.URL + base + path + "?api-version=2024-07-01")
		if err != nil {
			t.Fatalf("GET %s: %v", path, err)
		}

		if err := res.Body.Close(); err != nil {
			t.Fatalf("close: %v", err)
		}

		if res.StatusCode != want {
			t.Errorf("GET %s: got %d, want %d", path, res.StatusCode, want)
		}
	}
}
