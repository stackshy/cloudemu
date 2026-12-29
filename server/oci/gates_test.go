package oci

import (
	"testing"

	"github.com/stackshy/cloudemu/v2/internal/servetest"
	"github.com/stackshy/cloudemu/v2/server"
)

// TestGuardStagesPerCloudOCI pins the adapter behind every stage of the pipeline.
func TestGuardStagesPerCloudOCI(t *testing.T) {
	g := newGates(&Drivers{})

	servetest.CheckStages(t, &g, "server/oci", map[server.Stage]string{
		server.StageAuthenticate: "oci.signatureAuthenticator",
		server.StageAdmit:        "server.NoAdmission",
		server.StageScope:        "oci.scopeResolver",
		server.StageAuthorize:    "server.AuthorizationNotModeled",
		server.StageContainers:   "oci.containerChecker",
		server.StageLocks:        "server.NoLocks",
		"audit":                  "server.NoAudit",
	})
}
