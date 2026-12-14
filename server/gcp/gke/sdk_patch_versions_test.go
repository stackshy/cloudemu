// Real GKE patch versions (1.31.4-gke.1256000) are accepted as given; garbage
// is still rejected.

package gke_test

import (
	"context"
	"strings"
	"testing"

	"google.golang.org/api/container/v1"
)

const realPatchVersion = "1.31.4-gke.1256000"

func TestSDKGKERealPatchVersionAcceptedOnCreate(t *testing.T) {
	_, _, got := createFeatureCluster(t, &container.Cluster{Name: "patch", InitialClusterVersion: "1.30.5-gke.1014001"})

	if got.CurrentMasterVersion != "1.30.5-gke.1014001" || got.CurrentNodeVersion != "1.30.5-gke.1014001" {
		t.Fatalf("master/node = %q/%q", got.CurrentMasterVersion, got.CurrentNodeVersion)
	}
}

func TestSDKGKERealPatchVersionAcceptedOnUpdate(t *testing.T) {
	svc, name, _ := createFeatureCluster(t, &container.Cluster{Name: "patchu"})
	ctx := context.Background()

	if _, err := svc.Projects.Locations.Clusters.Update(name, &container.UpdateClusterRequest{
		Update: &container.ClusterUpdate{DesiredMasterVersion: realPatchVersion},
	}).Context(ctx).Do(); err != nil {
		t.Fatalf("master update: %v", err)
	}

	if _, err := svc.Projects.Locations.Clusters.NodePools.Update(name+"/nodePools/default-pool",
		&container.UpdateNodePoolRequest{NodeVersion: realPatchVersion}).Context(ctx).Do(); err != nil {
		t.Fatalf("node pool update: %v", err)
	}

	got, err := svc.Projects.Locations.Clusters.Get(name).Context(ctx).Do()
	if err != nil {
		t.Fatalf("get: %v", err)
	}

	if got.CurrentMasterVersion != realPatchVersion || got.NodePools[0].Version != realPatchVersion {
		t.Fatalf("master %q pool %q, want %q", got.CurrentMasterVersion, got.NodePools[0].Version, realPatchVersion)
	}
}

func TestSDKGKEGarbageVersionsStillRejected(t *testing.T) {
	svc, name, _ := createFeatureCluster(t, &container.Cluster{Name: "garb"})
	ctx := context.Background()

	for _, v := range []string{"9.9", "9.9.9-gke.1", "1.99", "1.31.4", "1.31.4-gke"} {
		_, err := svc.Projects.Locations.Clusters.Update(name, &container.UpdateClusterRequest{
			Update: &container.ClusterUpdate{DesiredMasterVersion: v},
		}).Context(ctx).Do()
		if err == nil || !strings.Contains(err.Error(), "unsupported") {
			t.Fatalf("version %q: expected unsupported, got %v", v, err)
		}
	}

	_, err := svc.Projects.Locations.Clusters.Create(parent("mock-project", "us-central1"), &container.CreateClusterRequest{
		Cluster: &container.Cluster{Name: "g2", InitialClusterVersion: "9.9.9-gke.1"},
	}).Context(ctx).Do()
	if err == nil || !strings.Contains(err.Error(), "unsupported") {
		t.Fatalf("create: expected unsupported, got %v", err)
	}
}
