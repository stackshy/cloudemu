package containerinstances_test

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/enginetest"
	azureserver "github.com/stackshy/cloudemu/v2/server/azure"
)

// TestTagWhileEngineRuns tags a container group while the engine still stops
// the containers of another.
func TestTagWhileEngineRuns(t *testing.T) {
	rec := &enginetest.Recorder{}
	cloud := cloudemu.NewAzure(config.WithAzureSubscriptions(subID), config.WithContainerEngine(rec.Container()))

	srv := httptest.NewServer(azureserver.New(azureserver.DriversFrom(cloud)))
	t.Cleanup(srv.Close)
	ensureRG(t, srv.URL, subID, rgName)

	for _, name := range []string{"cg1", "cg2"} {
		doReq(t, srv.URL, http.MethodPut, groupURL(name)+apiVer, strings.NewReader(createBody), http.StatusCreated)
	}

	send := func(method, path, body string, want int) error {
		req, err := http.NewRequestWithContext(t.Context(), method, srv.URL+path, strings.NewReader(body))
		if err != nil {
			return err
		}

		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			return err
		}
		defer resp.Body.Close()

		if resp.StatusCode != want {
			return fmt.Errorf("%s %s answered %d, want %d", method, path, resp.StatusCode, want)
		}

		return nil
	}

	rec.During(t, "container.Stop", func() error {
		return send(http.MethodPost, groupURL("cg1")+"/stop"+apiVer, "", http.StatusNoContent)
	}, func() error {
		return send(http.MethodPatch, groupURL("cg2")+apiVer, `{"tags":{"k":"v"}}`, http.StatusOK)
	})
}
