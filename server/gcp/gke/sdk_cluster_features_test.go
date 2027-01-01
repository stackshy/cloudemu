// Regression tests for the cluster create/update field fidelity of a typical
// VPC-native, private, release-channel google_container_cluster: the version
// resolved from initialClusterVersion, and the blocks GKE stores, computes and
// returns (ipAllocationPolicy, privateClusterConfig, releaseChannel,
// workloadIdentityConfig, autopilot, addonsConfig, masterAuthorizedNetworksConfig).

package gke_test

import (
	"context"
	"strings"
	"testing"

	"google.golang.org/api/container/v1"
)

func createFeatureCluster(t *testing.T, c *container.Cluster) (*container.Service, string, *container.Cluster) {
	t.Helper()

	svc, project := newSDKClient(t)
	loc := "us-central1"

	if _, err := svc.Projects.Locations.Clusters.Create(parent(project, loc), &container.CreateClusterRequest{
		Cluster: c,
	}).Context(context.Background()).Do(); err != nil {
		t.Fatalf("create: %v", err)
	}

	name := clusterName(project, loc, c.Name)

	got, err := svc.Projects.Locations.Clusters.Get(name).Context(context.Background()).Do()
	if err != nil {
		t.Fatalf("get: %v", err)
	}

	return svc, name, got
}

func TestSDKGKEInitialClusterVersionHonored(t *testing.T) {
	tests := []struct {
		name, requested, channel, want string
	}{
		{"exact", "1.29.0-gke.0", "", "1.29.0-gke.0"},
		{"prefix", "1.28", "", "1.28.0-gke.0"},
		{"channel default", "", "STABLE", "1.29.0-gke.0"},
		{"latest", "latest", "", "1.31.1-gke.0"},
		{"dash is the default", "-", "", "1.30.0-gke.0"},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			c := &container.Cluster{Name: "v", InitialClusterVersion: tc.requested}
			if tc.channel != "" {
				c.ReleaseChannel = &container.ReleaseChannel{Channel: tc.channel}
			}

			_, _, got := createFeatureCluster(t, c)

			if got.CurrentMasterVersion != tc.want || got.CurrentNodeVersion != tc.want {
				t.Fatalf("master/node = %q/%q, want %q", got.CurrentMasterVersion, got.CurrentNodeVersion, tc.want)
			}

			if len(got.NodePools) == 0 || got.NodePools[0].Version != tc.want {
				t.Fatalf("default pool version = %+v, want %q", got.NodePools, tc.want)
			}
		})
	}
}

func TestSDKGKEInitialClusterVersionUnsupported(t *testing.T) {
	svc, project := newSDKClient(t)

	_, err := svc.Projects.Locations.Clusters.Create(parent(project, "us-central1"), &container.CreateClusterRequest{
		Cluster: &container.Cluster{Name: "bad", InitialClusterVersion: "9.9.9-gke.1"},
	}).Context(context.Background()).Do()
	if err == nil || !strings.Contains(err.Error(), "unsupported") {
		t.Fatalf("expected unsupported-version error, got %v", err)
	}
}

func TestSDKGKEClusterBlocksRoundTrip(t *testing.T) {
	_, _, got := createFeatureCluster(t, &container.Cluster{
		Name:             "native",
		InitialNodeCount: 1,
		IpAllocationPolicy: &container.IPAllocationPolicy{
			UseIpAliases:               true,
			ClusterSecondaryRangeName:  "pods",
			ServicesSecondaryRangeName: "services",
		},
		PrivateClusterConfig: &container.PrivateClusterConfig{
			EnablePrivateNodes:  true,
			MasterIpv4CidrBlock: "172.16.0.0/28",
		},
		ReleaseChannel:         &container.ReleaseChannel{Channel: "REGULAR"},
		WorkloadIdentityConfig: &container.WorkloadIdentityConfig{WorkloadPool: "mock-project.svc.id.goog"},
		MasterAuthorizedNetworksConfig: &container.MasterAuthorizedNetworksConfig{
			Enabled:    true,
			CidrBlocks: []*container.CidrBlock{{CidrBlock: "10.0.0.0/8", DisplayName: "corp"}},
		},
		AddonsConfig: &container.AddonsConfig{
			HttpLoadBalancing: &container.HttpLoadBalancing{Disabled: true},
		},
		NetworkConfig: &container.NetworkConfig{DatapathProvider: "ADVANCED_DATAPATH"},
	})

	ip := got.IpAllocationPolicy
	if ip == nil || !ip.UseIpAliases || ip.ClusterSecondaryRangeName != "pods" || ip.ServicesSecondaryRangeName != "services" {
		t.Fatalf("ipAllocationPolicy = %+v", ip)
	}

	if ip.ClusterIpv4CidrBlock == "" || ip.ServicesIpv4CidrBlock == "" {
		t.Fatalf("computed ranges missing: %+v", ip)
	}

	if got.ClusterIpv4Cidr != ip.ClusterIpv4CidrBlock || got.ServicesIpv4Cidr != ip.ServicesIpv4CidrBlock {
		t.Fatalf("top-level ranges %q/%q != policy %q/%q", got.ClusterIpv4Cidr, got.ServicesIpv4Cidr,
			ip.ClusterIpv4CidrBlock, ip.ServicesIpv4CidrBlock)
	}

	pc := got.PrivateClusterConfig
	if pc == nil || !pc.EnablePrivateNodes || pc.MasterIpv4CidrBlock != "172.16.0.0/28" {
		t.Fatalf("privateClusterConfig = %+v", pc)
	}

	if pc.PrivateEndpoint != "172.16.0.2" || pc.PublicEndpoint == "" || pc.PeeringName == "" {
		t.Fatalf("computed private endpoints = %+v", pc)
	}

	if got.ReleaseChannel == nil || got.ReleaseChannel.Channel != "REGULAR" {
		t.Fatalf("releaseChannel = %+v", got.ReleaseChannel)
	}

	if got.WorkloadIdentityConfig == nil || got.WorkloadIdentityConfig.WorkloadPool != "mock-project.svc.id.goog" {
		t.Fatalf("workloadIdentityConfig = %+v", got.WorkloadIdentityConfig)
	}

	m := got.MasterAuthorizedNetworksConfig
	if m == nil || !m.Enabled || len(m.CidrBlocks) != 1 || m.CidrBlocks[0].CidrBlock != "10.0.0.0/8" {
		t.Fatalf("masterAuthorizedNetworksConfig = %+v", m)
	}

	a := got.AddonsConfig
	if a == nil || a.HttpLoadBalancing == nil || !a.HttpLoadBalancing.Disabled {
		t.Fatalf("addonsConfig.httpLoadBalancing = %+v", a)
	}

	if a.HorizontalPodAutoscaling == nil || a.NetworkPolicyConfig == nil || !a.NetworkPolicyConfig.Disabled {
		t.Fatalf("addon defaults missing: %+v", a)
	}

	if got.NetworkConfig == nil || got.NetworkConfig.DatapathProvider != "ADVANCED_DATAPATH" || got.NetworkConfig.Network == "" {
		t.Fatalf("networkConfig = %+v", got.NetworkConfig)
	}
}

func TestSDKGKEAutopilotDefaults(t *testing.T) {
	_, _, got := createFeatureCluster(t, &container.Cluster{
		Name:      "auto",
		Autopilot: &container.Autopilot{Enabled: true},
	})

	if got.Autopilot == nil || !got.Autopilot.Enabled {
		t.Fatalf("autopilot = %+v", got.Autopilot)
	}

	if got.ReleaseChannel == nil || got.ReleaseChannel.Channel != "REGULAR" {
		t.Fatalf("releaseChannel = %+v, want REGULAR", got.ReleaseChannel)
	}

	if got.WorkloadIdentityConfig == nil || got.WorkloadIdentityConfig.WorkloadPool != "mock-project.svc.id.goog" {
		t.Fatalf("workloadIdentityConfig = %+v", got.WorkloadIdentityConfig)
	}
}

func TestSDKGKEPrivateEndpointHidesPublic(t *testing.T) {
	_, _, got := createFeatureCluster(t, &container.Cluster{
		Name: "priv",
		PrivateClusterConfig: &container.PrivateClusterConfig{
			EnablePrivateNodes: true, EnablePrivateEndpoint: true, MasterIpv4CidrBlock: "10.9.0.0/28",
		},
	})

	if pc := got.PrivateClusterConfig; pc.PublicEndpoint != "" || pc.PrivateEndpoint != "10.9.0.2" {
		t.Fatalf("privateClusterConfig = %+v", pc)
	}
}

func TestSDKGKEUpdateClusterBlocks(t *testing.T) {
	svc, name, _ := createFeatureCluster(t, &container.Cluster{
		Name:           "upd",
		ReleaseChannel: &container.ReleaseChannel{Channel: "REGULAR"},
	})
	ctx := context.Background()

	if _, err := svc.Projects.Locations.Clusters.Update(name, &container.UpdateClusterRequest{
		Update: &container.ClusterUpdate{
			DesiredReleaseChannel: &container.ReleaseChannel{Channel: "STABLE"},
			DesiredMasterAuthorizedNetworksConfig: &container.MasterAuthorizedNetworksConfig{
				Enabled:    true,
				CidrBlocks: []*container.CidrBlock{{CidrBlock: "192.168.0.0/16"}},
			},
			DesiredAddonsConfig: &container.AddonsConfig{
				HttpLoadBalancing: &container.HttpLoadBalancing{Disabled: true},
			},
		},
	}).Context(ctx).Do(); err != nil {
		t.Fatalf("update: %v", err)
	}

	got, err := svc.Projects.Locations.Clusters.Get(name).Context(ctx).Do()
	if err != nil {
		t.Fatalf("get: %v", err)
	}

	if got.ReleaseChannel.Channel != "STABLE" {
		t.Fatalf("releaseChannel = %+v", got.ReleaseChannel)
	}

	if m := got.MasterAuthorizedNetworksConfig; m == nil || !m.Enabled || m.CidrBlocks[0].CidrBlock != "192.168.0.0/16" {
		t.Fatalf("masterAuthorizedNetworksConfig = %+v", m)
	}

	if a := got.AddonsConfig; a == nil || !a.HttpLoadBalancing.Disabled || a.HorizontalPodAutoscaling == nil {
		t.Fatalf("addonsConfig = %+v", a)
	}

	// Disabling authorized networks in place.
	if _, err = svc.Projects.Locations.Clusters.Update(name, &container.UpdateClusterRequest{
		Update: &container.ClusterUpdate{
			DesiredMasterAuthorizedNetworksConfig: &container.MasterAuthorizedNetworksConfig{
				Enabled: false, ForceSendFields: []string{"Enabled"},
			},
		},
	}).Context(ctx).Do(); err != nil {
		t.Fatalf("update: %v", err)
	}

	got, _ = svc.Projects.Locations.Clusters.Get(name).Context(ctx).Do()
	if got.MasterAuthorizedNetworksConfig == nil || got.MasterAuthorizedNetworksConfig.Enabled {
		t.Fatalf("masterAuthorizedNetworksConfig = %+v, want disabled", got.MasterAuthorizedNetworksConfig)
	}
}

func TestSDKGKEPassthroughBlocksRoundTrip(t *testing.T) {
	_, _, got := createFeatureCluster(t, &container.Cluster{
		Name:                "pass",
		BinaryAuthorization: &container.BinaryAuthorization{EvaluationMode: "PROJECT_SINGLETON_POLICY_ENFORCE"},
		ShieldedNodes:       &container.ShieldedNodes{Enabled: true},
	})

	if got.BinaryAuthorization == nil || got.BinaryAuthorization.EvaluationMode != "PROJECT_SINGLETON_POLICY_ENFORCE" {
		t.Fatalf("binaryAuthorization = %+v", got.BinaryAuthorization)
	}

	if got.ShieldedNodes == nil || !got.ShieldedNodes.Enabled {
		t.Fatalf("shieldedNodes = %+v", got.ShieldedNodes)
	}
}
