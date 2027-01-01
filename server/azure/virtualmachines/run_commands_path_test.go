package virtualmachines_test

import (
	"encoding/json"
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

	for path, want := range map[string]struct {
		status   int
		id, code string
	}{
		"RunShellScript":       {status: http.StatusOK, id: "RunShellScript"},
		"RunShellScript/extra": {status: http.StatusNotFound, code: "InvalidResourceType"},
	} {
		res, err := ts.Client().Get(ts.URL + base + path + "?api-version=2024-07-01")
		if err != nil {
			t.Fatalf("GET %s: %v", path, err)
		}

		var got struct {
			ID    string                `json:"id"`
			Error struct{ Code string } `json:"error"`
		}

		err = json.NewDecoder(res.Body).Decode(&got)
		_ = res.Body.Close()

		if err != nil || res.StatusCode != want.status || got.ID != want.id || got.Error.Code != want.code {
			t.Errorf("GET %s: got %d %+v %v, want %+v", path, res.StatusCode, got, err, want)
		}
	}
}
