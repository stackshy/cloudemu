// Version validation on cluster/node-pool update, and two-way sync of the
// authorized-networks representations.

package gke_test

import (
	"context"
	"strings"
	"testing"

	"google.golang.org/api/container/v1"
)

func TestSDKGKEUpdateVersionsResolvedAndValidated(t *testing.T) {
	svc, name, _ := createFeatureCluster(t, &container.Cluster{Name: "uv", InitialClusterVersion: "1.28"})
	ctx := context.Background()

	for _, upd := range []*container.ClusterUpdate{
		{DesiredMasterVersion: "9.9"},
		{DesiredNodeVersion: "9.9"},
	} {
		_, err := svc.Projects.Locations.Clusters.Update(name, &container.UpdateClusterRequest{Update: upd}).Context(ctx).Do()
		if err == nil || !strings.Contains(err.Error(), "unsupported") {
			t.Fatalf("update %+v: expected unsupported error, got %v", upd, err)
		}
	}

	if _, err := svc.Projects.Locations.Clusters.Update(name, &container.UpdateClusterRequest{
		Update: &container.ClusterUpdate{DesiredMasterVersion: "1.29", DesiredNodeVersion: "latest"},
	}).Context(ctx).Do(); err != nil {
		t.Fatalf("update: %v", err)
	}

	got, err := svc.Projects.Locations.Clusters.Get(name).Context(ctx).Do()
	if err != nil {
		t.Fatalf("get: %v", err)
	}

	if got.CurrentMasterVersion != "1.29.0-gke.0" || got.CurrentNodeVersion != "1.31.1-gke.0" {
		t.Fatalf("master/node = %q/%q", got.CurrentMasterVersion, got.CurrentNodeVersion)
	}

	pool := name + "/nodePools/default-pool"
	if _, err = svc.Projects.Locations.Clusters.NodePools.Update(pool, &container.UpdateNodePoolRequest{
		NodeVersion: "9.9",
	}).Context(ctx).Do(); err == nil || !strings.Contains(err.Error(), "unsupported") {
		t.Fatalf("node pool update: expected unsupported error, got %v", err)
	}
}

func TestSDKGKEAuthorizedNetworksSyncBothWays(t *testing.T) {
	svc, name, _ := createFeatureCluster(t, &container.Cluster{
		Name: "sync",
		ControlPlaneEndpointsConfig: &container.ControlPlaneEndpointsConfig{
			IpEndpointsConfig: &container.IPEndpointsConfig{
				Enabled: true,
				AuthorizedNetworksConfig: &container.MasterAuthorizedNetworksConfig{
					Enabled:    true,
					CidrBlocks: []*container.CidrBlock{{CidrBlock: "10.0.0.0/8"}},
				},
			},
		},
	})
	ctx := context.Background()

	if _, err := svc.Projects.Locations.Clusters.Update(name, &container.UpdateClusterRequest{
		Update: &container.ClusterUpdate{
			DesiredMasterAuthorizedNetworksConfig: &container.MasterAuthorizedNetworksConfig{
				Enabled:    true,
				CidrBlocks: []*container.CidrBlock{{CidrBlock: "192.168.0.0/16"}},
			},
		},
	}).Context(ctx).Do(); err != nil {
		t.Fatalf("update: %v", err)
	}

	got, err := svc.Projects.Locations.Clusters.Get(name).Context(ctx).Do()
	if err != nil {
		t.Fatalf("get: %v", err)
	}

	if m := got.MasterAuthorizedNetworksConfig; m == nil || m.CidrBlocks[0].CidrBlock != "192.168.0.0/16" {
		t.Fatalf("masterAuthorizedNetworksConfig = %+v", m)
	}

	cp := got.ControlPlaneEndpointsConfig
	if cp == nil || cp.IpEndpointsConfig == nil || !cp.IpEndpointsConfig.Enabled ||
		cp.IpEndpointsConfig.AuthorizedNetworksConfig.CidrBlocks[0].CidrBlock != "192.168.0.0/16" {
		t.Fatalf("controlPlaneEndpointsConfig = %+v", cp)
	}
}
