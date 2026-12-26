package aks

import (
	"context"
	"testing"

	"github.com/stackshy/cloudemu/v2/services/aks/driver"
)

func TestClusterTierStoredAndDefaulted(t *testing.T) {
	ctx := context.Background()

	t.Run("explicit tier round-trips", func(t *testing.T) {
		m := newTestMock()
		cluster, err := m.CreateOrUpdateCluster(ctx, driver.ClusterInput{
			Subscription:  "sub-1",
			ResourceGroup: "rg-1",
			Name:          "k8s-standard",
			Location:      "eastus",
			Tier:          "Standard",
		})
		requireNoError(t, err)
		assertEqual(t, "Standard", cluster.Tier)

		got, err := m.GetCluster(ctx, "rg-1", "k8s-standard")
		requireNoError(t, err)
		assertEqual(t, "Standard", got.Tier)
	})

	t.Run("empty tier defaults to Free", func(t *testing.T) {
		m := newTestMock()
		cluster, err := m.CreateOrUpdateCluster(ctx, driver.ClusterInput{
			Subscription:  "sub-1",
			ResourceGroup: "rg-1",
			Name:          "k8s-free",
			Location:      "eastus",
		})
		requireNoError(t, err)
		assertEqual(t, "Free", cluster.Tier)
	})
}

func TestAgentPoolScaleSetPriority(t *testing.T) {
	ctx := context.Background()

	t.Run("spot priority round-trips", func(t *testing.T) {
		m := newTestMock()
		_, err := m.CreateOrUpdateCluster(ctx, driver.ClusterInput{
			Subscription:  "sub-1",
			ResourceGroup: "rg-1",
			Name:          "k8s-spot",
			Location:      "eastus",
		})
		requireNoError(t, err)

		pool, err := m.CreateOrUpdateAgentPool(ctx, "rg-1", "k8s-spot", driver.AgentPoolInput{
			Name:             "spotpool",
			VMSize:           "Standard_D2s_v3",
			Count:            int32Ptr(3),
			ScaleSetPriority: "Spot",
		})
		requireNoError(t, err)
		assertEqual(t, "Spot", pool.ScaleSetPriority)

		got, err := m.GetAgentPool(ctx, "rg-1", "k8s-spot", "spotpool")
		requireNoError(t, err)
		assertEqual(t, "Spot", got.ScaleSetPriority)

		pools, err := m.ListAgentPools(ctx, "rg-1", "k8s-spot")
		requireNoError(t, err)
		assertEqual(t, 1, len(pools))
		assertEqual(t, "Spot", pools[0].ScaleSetPriority)
	})

	t.Run("empty priority defaults to Regular", func(t *testing.T) {
		m := newTestMock()
		_, err := m.CreateOrUpdateCluster(ctx, driver.ClusterInput{
			Subscription:  "sub-1",
			ResourceGroup: "rg-1",
			Name:          "k8s-reg",
			Location:      "eastus",
		})
		requireNoError(t, err)

		pool, err := m.CreateOrUpdateAgentPool(ctx, "rg-1", "k8s-reg", driver.AgentPoolInput{
			Name:   "regpool",
			VMSize: "Standard_D2s_v3",
			Count:  int32Ptr(2),
		})
		requireNoError(t, err)
		assertEqual(t, "Regular", pool.ScaleSetPriority)
	})
}
