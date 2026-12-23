package gke_test

import (
	"context"
	"testing"

	"google.golang.org/api/container/v1"
)

// TestSDKGKENodeConfigBlocksRoundTrip proves the node_config blocks the
// emulator does not interpret come back on read, and that a node pool update
// replaces them.
func TestSDKGKENodeConfigBlocksRoundTrip(t *testing.T) {
	svc, project := newSDKClient(t)
	ctx := context.Background()
	loc := "us-central1"

	if _, err := svc.Projects.Locations.Clusters.Create(parent(project, loc), &container.CreateClusterRequest{
		Cluster: &container.Cluster{
			Name:                   "nc",
			InitialNodeCount:       1,
			Autoscaling:            &container.ClusterAutoscaling{AutoscalingProfile: "OPTIMIZE_UTILIZATION"},
			WorkloadIdentityConfig: &container.WorkloadIdentityConfig{WorkloadPool: project + ".svc.id.goog"},
			NodeConfig: &container.NodeConfig{
				Spot:                   true,
				Taints:                 []*container.NodeTaint{{Key: "k", Value: "v", Effect: "NO_EXECUTE"}},
				KubeletConfig:          &container.NodeKubeletConfig{CpuManagerPolicy: "static", PodPidsLimit: 2048},
				WorkloadMetadataConfig: &container.WorkloadMetadataConfig{Mode: "GKE_METADATA"},
				ShieldedInstanceConfig: &container.ShieldedInstanceConfig{EnableSecureBoot: true},
			},
		},
	}).Context(ctx).Do(); err != nil {
		t.Fatalf("create: %v", err)
	}

	got, err := svc.Projects.Locations.Clusters.Get(clusterName(project, loc, "nc")).Context(ctx).Do()
	if err != nil {
		t.Fatalf("get: %v", err)
	}

	for _, cfg := range []*container.NodeConfig{got.NodeConfig, got.NodePools[0].Config} {
		if !cfg.Spot || len(cfg.Taints) != 1 || cfg.Taints[0].Effect != "NO_EXECUTE" ||
			cfg.KubeletConfig == nil || cfg.KubeletConfig.PodPidsLimit != 2048 ||
			cfg.WorkloadMetadataConfig == nil || cfg.ShieldedInstanceConfig == nil {
			t.Fatalf("node config = %+v", cfg)
		}
	}

	if got.Autoscaling == nil || got.Autoscaling.AutoscalingProfile != "OPTIMIZE_UTILIZATION" {
		t.Fatalf("autoscaling = %+v", got.Autoscaling)
	}

	if got.CurrentNodeCount != 3 {
		t.Fatalf("currentNodeCount = %d, want 3 (one per zone)", got.CurrentNodeCount)
	}

	pool := clusterName(project, loc, "nc") + "/nodePools/default-pool"
	if _, err := svc.Projects.Locations.Clusters.NodePools.Update(pool, &container.UpdateNodePoolRequest{
		Taints:        &container.NodeTaints{Taints: []*container.NodeTaint{{Key: "n", Effect: "NO_SCHEDULE"}}},
		Labels:        &container.NodeLabels{Labels: map[string]string{"a": "b"}},
		KubeletConfig: &container.NodeKubeletConfig{CpuManagerPolicy: "none"},
	}).Context(ctx).Do(); err != nil {
		t.Fatalf("update pool: %v", err)
	}

	np, err := svc.Projects.Locations.Clusters.NodePools.Get(pool).Context(ctx).Do()
	if err != nil {
		t.Fatalf("get pool: %v", err)
	}

	if len(np.Config.Taints) != 1 || np.Config.Taints[0].Key != "n" || np.Config.Labels["a"] != "b" ||
		np.Config.KubeletConfig.CpuManagerPolicy != "none" || !np.Config.Spot {
		t.Fatalf("updated config = %+v", np.Config)
	}

	if _, err := svc.Projects.Locations.Clusters.Update(clusterName(project, loc, "nc"), &container.UpdateClusterRequest{
		Update: &container.ClusterUpdate{
			DesiredClusterAutoscaling:     &container.ClusterAutoscaling{AutoscalingProfile: "BALANCED"},
			DesiredVerticalPodAutoscaling: &container.VerticalPodAutoscaling{Enabled: true},
		},
	}).Context(ctx).Do(); err != nil {
		t.Fatalf("update cluster: %v", err)
	}

	got, err = svc.Projects.Locations.Clusters.Get(clusterName(project, loc, "nc")).Context(ctx).Do()
	if err != nil {
		t.Fatalf("get: %v", err)
	}

	if got.Autoscaling.AutoscalingProfile != "BALANCED" || got.VerticalPodAutoscaling == nil ||
		!got.VerticalPodAutoscaling.Enabled {
		t.Fatalf("after update: %+v %+v", got.Autoscaling, got.VerticalPodAutoscaling)
	}
}
