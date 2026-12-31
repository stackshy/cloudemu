package azure

import (
	"testing"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/servetest"
	"github.com/stackshy/cloudemu/v2/providers/azure/monitor"
	"github.com/stackshy/cloudemu/v2/server"
)

// TestGuardStagesPerCloudAzure pins the adapter behind every stage of the pipeline
// and the stages whose requests are in the Activity Log.
func TestGuardStagesPerCloudAzure(t *testing.T) {
	g := newGates(&Drivers{}, &wiring{})

	servetest.CheckStages(t, &g, "server/azure", map[server.Stage]string{
		server.StageAuthenticate: "azure.bearerAuthenticator",
		server.StageAdmit:        "azure.versionAdmitter",
		server.StageScope:        "azure.scopeResolver",
		server.StageAuthorize:    "server.AuthorizationNotModeled",
		server.StageContainers:   "azure.containerChecker",
		server.StageLocks:        "azure.lockChecker",
		"audit":                  "azure.activityLog",
	})

	g = newGates(&Drivers{Monitor: monitor.New(config.NewOptions())}, &wiring{})
	servetest.CheckAudited(t, &g, server.StageContainers, server.StageLocks, server.StageHandler)
}
