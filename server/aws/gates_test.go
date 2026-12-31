package aws

import (
	"net/http"
	"net/http/httptest"
	"testing"

	cloudemu "github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/servetest"
	"github.com/stackshy/cloudemu/v2/server"
)

// TestGuardStagesPerCloudAWS pins the adapter behind every stage of the pipeline
// and the stages whose requests are in CloudTrail.
func TestGuardStagesPerCloudAWS(t *testing.T) {
	g := newGates(&Drivers{}, &RegionSet{})

	servetest.CheckStages(t, &g, "server/aws", map[server.Stage]string{
		server.StageAuthenticate: "aws.sigV4Authenticator",
		server.StageAdmit:        "server.NoAdmission",
		server.StageScope:        "aws.scopeResolver",
		server.StageAuthorize:    "*aws.authorizer",
		server.StageContainers:   "server.NoContainers",
		server.StageLocks:        "server.NoLocks",
		"audit":                  "aws.resultSink",
	})

	servetest.CheckAudited(t, &g, server.StageAuthenticate, server.StageAuthorize, server.StageHandler)
}

// TestScopeAfterAuthenticate: a request that does not authenticate builds no
// region, whichever one it names.
func TestScopeAfterAuthenticate(t *testing.T) {
	set := NewRegionSet(cloudemu.NewAWS(config.WithEnforceAuth()), DriversFrom)

	for _, region := range []string{"eu-west-1", "zz-fake-1"} {
		r := httptest.NewRequest(http.MethodGet, "/bucket/key", http.NoBody)
		r.Header.Set("X-Amz-Date", "20260101T000000Z")
		r.Header.Set("Authorization", "AWS4-HMAC-SHA256 Credential=AKIAFORGED/20260101/"+region+
			"/s3/aws4_request, SignedHeaders=host;x-amz-date, Signature=deadbeef")

		_, call, finish, err := set.Server().Pipeline().Run(r)
		finish(server.Result{})

		if err == nil || call.Stage != server.StageAuthenticate {
			t.Errorf("%s: stopped at %s with %v, want %s", region, call.Stage, err, server.StageAuthenticate)
		}
	}

	if live := set.LiveProviders(); len(live) != 1 {
		t.Errorf("live regions = %d, want only the default one", len(live))
	}
}
