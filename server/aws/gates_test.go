package aws

import (
	"testing"

	"github.com/stackshy/cloudemu/v2/internal/servetest"
	"github.com/stackshy/cloudemu/v2/server"
)

// TestGuardStagesPerCloudAWS pins the adapter behind every stage of the pipeline.
func TestGuardStagesPerCloudAWS(t *testing.T) {
	g := newGates(&Drivers{}, &authzSets{})

	servetest.CheckStages(t, &g, "server/aws", map[server.Stage]string{
		server.StageAuthenticate: "aws.sigV4Authenticator",
		server.StageAdmit:        "server.NoAdmission",
		server.StageScope:        "aws.scopeResolver",
		server.StageAuthorize:    "*aws.authorizer",
		server.StageContainers:   "server.NoContainers",
		server.StageLocks:        "server.NoLocks",
		"audit":                  "aws.eventLog",
	})
}
