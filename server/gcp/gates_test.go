package gcp

import (
	"testing"

	"github.com/stackshy/cloudemu/v2/internal/servetest"
	"github.com/stackshy/cloudemu/v2/server"
)

// TestGuardStagesPerCloudGCP pins the adapter behind every stage of the pipeline.
func TestGuardStagesPerCloudGCP(t *testing.T) {
	g := newGates(&Drivers{}, nil)

	servetest.CheckStages(t, &g, "server/gcp", map[server.Stage]string{
		server.StageAuthenticate: "gcp.bearerAuthenticator",
		server.StageAdmit:        "server.NoAdmission",
		server.StageScope:        "gcp.scopeResolver",
		server.StageAuthorize:    "server.AuthorizationNotModeled",
		server.StageContainers:   "server.NoContainers",
		server.StageLocks:        "server.NoLocks",
		"audit":                  "*gcp.auditor",
	})
}
