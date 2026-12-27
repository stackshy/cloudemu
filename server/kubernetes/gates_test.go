package kubernetes

import (
	"testing"

	"github.com/stackshy/cloudemu/v2/internal/servetest"
	k8s "github.com/stackshy/cloudemu/v2/providers/kubernetes"
	"github.com/stackshy/cloudemu/v2/server"
)

// TestGuardStagesPerCloudKubernetes pins the adapter behind every stage of the pipeline.
func TestGuardStagesPerCloudKubernetes(t *testing.T) {
	g := newGates(k8s.NewAPIServer(), Access{EnforceAuth: true})

	servetest.CheckStages(t, &g, "server/kubernetes", map[server.Stage]string{
		server.StageAuthenticate: "*kubernetes.authenticator",
		server.StageAdmit:        "server.NoAdmission",
		server.StageScope:        "kubernetes.scopeResolver",
		server.StageAuthorize:    "server.AuthorizationNotModeled",
		server.StageContainers:   "server.NoContainers",
		server.StageLocks:        "server.NoLocks",
		"audit":                  "server.NoAudit",
	})
}
