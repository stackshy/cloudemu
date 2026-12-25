package ocm_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	cloudemu "github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/persist"
	awsprovider "github.com/stackshy/cloudemu/v2/providers/aws"
	awsserver "github.com/stackshy/cloudemu/v2/server/aws"
	ocmserver "github.com/stackshy/cloudemu/v2/server/openshift/ocm"
)

// TestROSAClusterThroughOCMSurvivesRestore creates a ROSA cluster with the OCM
// requests the rosa CLI sends to the AWS endpoint, exports the AWS provider,
// restores it into a fresh one and reads the cluster back. OCM is one of the
// AWS global services, so it is saved with them.
func TestROSAClusterThroughOCMSurvivesRestore(t *testing.T) {
	ctx := context.Background()

	src := cloudemu.NewAWS(config.WithAccountID("000000000000"))
	ts := awsWithOCM(t, src)

	if tok := do(t, http.MethodPost, ts.URL+"/auth/realms/redhat-external/protocol/openid-connect/token",
		"grant_type=client_credentials"); tok.status != http.StatusOK {
		t.Fatalf("token: %d %s", tok.status, tok.body)
	}

	create := do(t, http.MethodPost, ts.URL+"/api/clusters_mgmt/v1/clusters",
		`{"name":"rosa-keep","region":{"id":"us-east-1"},"cloud_provider":{"id":"aws"},"product":{"id":"rosa"}}`)
	if create.status != http.StatusCreated {
		t.Fatalf("create: %d %s", create.status, create.body)
	}

	var cluster struct {
		ID string `json:"id"`
	}

	mustJSON(t, create.body, &cluster)

	services, err := src.SnapshotServices()
	if err != nil {
		t.Fatal(err)
	}

	snap, err := persist.ExportAll(ctx, map[string]persist.Services{"aws": services}, persist.Options{})
	if err != nil {
		t.Fatalf("export: %v", err)
	}

	raw, err := json.Marshal(snap)
	if err != nil {
		t.Fatal(err)
	}

	// Reset: a fresh provider, then restore the saved state into it.
	dst := cloudemu.NewAWS(config.WithAccountID("000000000000"))
	ts2 := awsWithOCM(t, dst)

	if got := do(t, http.MethodGet, ts2.URL+"/api/clusters_mgmt/v1/clusters/"+cluster.ID, ""); got.status != http.StatusNotFound {
		t.Fatalf("cluster before restore: %d, want 404", got.status)
	}

	var loaded persist.Snapshot
	if err := json.Unmarshal(raw, &loaded); err != nil {
		t.Fatal(err)
	}

	targets, err := dst.SnapshotServices()
	if err != nil {
		t.Fatal(err)
	}

	if err := persist.RestoreAll(ctx, &loaded, map[string]persist.Services{"aws": targets}); err != nil {
		t.Fatalf("restore: %v", err)
	}

	got := do(t, http.MethodGet, ts2.URL+"/api/clusters_mgmt/v1/clusters/"+cluster.ID, "")
	if got.status != http.StatusOK {
		t.Fatalf("cluster after restore: %d %s, want 200", got.status, got.body)
	}

	var back struct {
		Name  string `json:"name"`
		State string `json:"state"`
	}

	mustJSON(t, got.body, &back)

	if back.Name != "rosa-keep" || back.State != "ready" {
		t.Fatalf("cluster after restore = %s, want rosa-keep ready", got.body)
	}
}

// awsWithOCM serves the AWS endpoint with the provider's own OCM, as serve does.
func awsWithOCM(t *testing.T, p *awsprovider.Provider) *httptest.Server {
	t.Helper()

	d := awsserver.DriversFrom(p)
	d.OCM = ocmserver.New(p.OCM)

	ts := httptest.NewServer(awsserver.New(d))
	t.Cleanup(ts.Close)

	return ts
}
