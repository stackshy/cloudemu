package gcp

import (
	"testing"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/servetest"
	"github.com/stackshy/cloudemu/v2/providers/gcp/cloudlogging"
	"github.com/stackshy/cloudemu/v2/server"
)

// TestGuardStagesPerCloudGCP pins the adapter behind every stage of the pipeline
// and the stages whose requests are in Cloud Audit Logs.
func TestGuardStagesPerCloudGCP(t *testing.T) {
	g := newGates(&Drivers{}, nil)

	servetest.CheckStages(t, &g, "server/gcp", map[server.Stage]string{
		server.StageAuthenticate: "gcp.bearerAuthenticator",
		server.StageAdmit:        "server.NoAdmission",
		server.StageScope:        "gcp.scopeResolver",
		server.StageAuthorize:    "server.AuthorizationNotModeled",
		server.StageContainers:   "gcp.containerChecker",
		server.StageLocks:        "server.NoLocks",
		"audit":                  "*gcp.auditor",
	})

	g = newGates(&Drivers{CloudLogging: cloudlogging.New(config.NewOptions())}, nil)
	servetest.CheckAudited(t, &g, server.StageHandler)
}
