package gke

import (
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	gkedriver "github.com/stackshy/cloudemu/v2/services/gke/driver"
)

const (
	// defaultMaxPodsPerNode is GKE's per-node pod limit when none is requested.
	defaultMaxPodsPerNode = 110
	// defaultMaxSurge is the surge-upgrade default real GKE reports on a pool.
	defaultMaxSurge = 1
)

func maxPodsOrDefault(n *int64) int64 {
	if n == nil || *n == 0 {
		return defaultMaxPodsPerNode
	}

	return *n
}

// upgradeSettingsOrDefault fills the strategy GKE reports and, for a pool that
// set none, the default surge of one node.
func upgradeSettingsOrDefault(in *gkedriver.UpgradeSettings) gkedriver.UpgradeSettings {
	if in == nil {
		return gkedriver.UpgradeSettings{MaxSurge: defaultMaxSurge, Strategy: gkedriver.StrategySurge}
	}

	out := *in
	if out.Strategy == "" {
		out.Strategy = gkedriver.StrategySurge
		if len(out.BlueGreen) > 0 {
			out.Strategy = gkedriver.StrategyBlueGreen
		}
	}

	return out
}

func validateUpgradeSettings(u *gkedriver.UpgradeSettings) error {
	if u == nil {
		return nil
	}

	if u.MaxSurge < 0 || u.MaxUnavailable < 0 {
		return cerrors.New(cerrors.InvalidArgument,
			"Invalid value for field 'node_pool.upgrade_settings': max_surge and max_unavailable must be non-negative.")
	}

	switch u.Strategy {
	case "", gkedriver.StrategyBlueGreen:
		return nil
	case gkedriver.StrategySurge:
		if u.MaxSurge == 0 && u.MaxUnavailable == 0 {
			return cerrors.New(cerrors.InvalidArgument,
				"Invalid value for field 'node_pool.upgrade_settings': max_surge and max_unavailable cannot both be 0.")
		}

		return nil
	default:
		return cerrors.Newf(cerrors.InvalidArgument,
			"Invalid value for field 'node_pool.upgrade_settings.strategy': %q.", u.Strategy)
	}
}

// validateNodePoolSpec checks a node pool request: name, counts, settings.
func validateNodePoolSpec(spec *gkedriver.NodePoolSpec) error {
	if err := validateName("node_pool.name", spec.Name); err != nil {
		return err
	}

	if err := validateNodeCount("node_pool.initial_node_count", spec.InitialNodeCount); err != nil {
		return err
	}

	if spec.MaxPodsPerNode != nil && *spec.MaxPodsPerNode < 0 {
		return cerrors.Newf(cerrors.InvalidArgument,
			"Invalid value for field 'node_pool.max_pods_constraint.max_pods_per_node': %d.", *spec.MaxPodsPerNode)
	}

	if err := validatePoolLimits(spec); err != nil {
		return err
	}

	if err := validateNodeConfigExtra(spec.NodeConfigExtra); err != nil {
		return err
	}

	return validateUpgradeSettings(spec.UpgradeSettings)
}

// validatePoolLimits bounds the requested size and autoscaling maximum.
func validatePoolLimits(spec *gkedriver.NodePoolSpec) error {
	if spec.InitialNodeCount != nil {
		if err := checkPoolZoneCount("node_pool.initial_node_count", spec.MachineType, *spec.InitialNodeCount); err != nil {
			return err
		}
	}

	return checkPoolZoneCount("node_pool.autoscaling.max_node_count", spec.MachineType, spec.AutoscalingMax)
}

// validateDefaultPool checks the cluster-level fields that shape the default
// pool: its count against the zone limit and its node config.
func validateDefaultPool(in *gkedriver.CreateClusterInput) error {
	machineType := ""

	if nc := in.NodeConfig; nc != nil {
		if err := validateNodeConfigExtra(nc.Extra); err != nil {
			return err
		}

		machineType = nc.MachineType
	}

	if in.InitialNodeCount == nil {
		return nil
	}

	return checkPoolZoneCount("cluster.initial_node_count", machineType, *in.InitialNodeCount)
}

// validateClusterCreate checks a create request before anything is stored.
func validateClusterCreate(in *gkedriver.CreateClusterInput) error {
	if err := validateName("cluster.name", in.Name); err != nil {
		return err
	}

	if err := validateNodeCount("cluster.initial_node_count", in.InitialNodeCount); err != nil {
		return err
	}

	if err := validateDefaultPool(in); err != nil {
		return err
	}

	location := in.Location
	if location == "" {
		return nil
	}

	if err := validateLocations(location, in.Locations); err != nil {
		return err
	}

	for i := range in.NodePools {
		if err := validateNodePoolSpec(&in.NodePools[i]); err != nil {
			return err
		}

		if err := validateLocations(location, in.NodePools[i].Locations); err != nil {
			return err
		}
	}

	return validateUniquePoolNames(in.NodePools)
}

// validateUniquePoolNames rejects a create that names one node pool twice.
func validateUniquePoolNames(pools []gkedriver.NodePoolSpec) error {
	seen := make(map[string]bool, len(pools))

	for i := range pools {
		name := pools[i].Name
		if seen[name] {
			return cerrors.Newf(cerrors.InvalidArgument,
				"Invalid value for field 'cluster.node_pools[%d].name': %q. Node pool names must be unique within a cluster.", i, name)
		}

		seen[name] = true
	}

	return nil
}
