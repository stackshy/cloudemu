package openshift

import (
	"testing"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/servetest"
	"github.com/stackshy/cloudemu/v2/providers/openshift/ocm"
	"github.com/stackshy/cloudemu/v2/server"
)

// TestGuardStagesPerCloudOpenShift pins the adapter behind every stage of the pipeline.
func TestGuardStagesPerCloudOpenShift(t *testing.T) {
	g := newGates(ocm.New(config.NewOptions()), config.RealClock{}, Access{EnforceAuth: true})

	servetest.CheckStages(t, &g, "server/openshift", map[server.Stage]string{
		server.StageAuthenticate: "openshift.bearerAuthenticator",
		server.StageAdmit:        "server.NoAdmission",
		server.StageScope:        "openshift.scopeResolver",
		server.StageAuthorize:    "server.AuthorizationNotModeled",
		server.StageContainers:   "server.NoContainers",
		server.StageLocks:        "server.NoLocks",
		"audit":                  "server.NoAudit",
	})
}
