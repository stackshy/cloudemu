// Newer Terraform providers change authorized networks through
// desiredControlPlaneEndpointsConfig rather than
// desiredMasterAuthorizedNetworksConfig.

package gke_test

import (
	"context"
	"testing"

	"google.golang.org/api/container/v1"
)

func TestSDKGKEUpdateControlPlaneEndpointsAuthorizedNetworks(t *testing.T) {
	svc, name, _ := createFeatureCluster(t, &container.Cluster{Name: "cpe"})
	ctx := context.Background()

	if _, err := svc.Projects.Locations.Clusters.Update(name, &container.UpdateClusterRequest{
		Update: &container.ClusterUpdate{
			DesiredControlPlaneEndpointsConfig: &container.ControlPlaneEndpointsConfig{
				IpEndpointsConfig: &container.IPEndpointsConfig{
					Enabled: true,
					AuthorizedNetworksConfig: &container.MasterAuthorizedNetworksConfig{
						Enabled:    true,
						CidrBlocks: []*container.CidrBlock{{CidrBlock: "172.20.0.0/16", DisplayName: "vpn"}},
					},
				},
			},
		},
	}).Context(ctx).Do(); err != nil {
		t.Fatalf("update: %v", err)
	}

	got, err := svc.Projects.Locations.Clusters.Get(name).Context(ctx).Do()
	if err != nil {
		t.Fatalf("get: %v", err)
	}

	cp := got.ControlPlaneEndpointsConfig
	if cp == nil || cp.IpEndpointsConfig == nil || cp.IpEndpointsConfig.AuthorizedNetworksConfig == nil ||
		cp.IpEndpointsConfig.AuthorizedNetworksConfig.CidrBlocks[0].CidrBlock != "172.20.0.0/16" {
		t.Fatalf("controlPlaneEndpointsConfig = %+v", cp)
	}

	if m := got.MasterAuthorizedNetworksConfig; m == nil || m.CidrBlocks[0].CidrBlock != "172.20.0.0/16" {
		t.Fatalf("masterAuthorizedNetworksConfig = %+v", m)
	}
}
