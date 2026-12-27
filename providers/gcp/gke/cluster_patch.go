package gke

import (
	"encoding/json"
	"maps"
	"slices"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
)

// FieldPatch replaces the cluster field at Path, named by its API JSON keys,
// e.g. ["nodePoolAutoConfig", "networkTags"].
type FieldPatch struct {
	Path  []string
	Value json.RawMessage
}

// applyPatches writes every patch onto the cluster.
func applyPatches(c *Cluster, patches []FieldPatch) {
	for _, p := range patches {
		applyPatch(c, p.Path, p.Value)
	}
}

func applyPatch(c *Cluster, path []string, value json.RawMessage) {
	head, rest := path[0], path[1:]

	switch {
	case head == betaAPIsKey && len(rest) == 0:
		c.Extra = withExtra(c.Extra, head, addBetaAPIs(c.Extra[head], value))
	case len(rest) == 0:
		c.Extra = withExtra(c.Extra, head, value)
	case head == "networkConfig":
		c.NetworkConfigExtra = withExtra(c.NetworkConfigExtra, rest[0], value)
	case head == "ipAllocationPolicy":
		c.IPAllocationPolicy = patchStruct(c.IPAllocationPolicy, rest, value)
	case head == privateClusterConfigKey:
		c.PrivateClusterConfig = patchStruct(c.PrivateClusterConfig, rest, value)
	case head == "autopilot":
		c.Autopilot = patchStruct(c.Autopilot, rest, value)
	default:
		c.Extra = withExtra(c.Extra, head, patchRaw(c.Extra[head], rest, value))
	}
}

// privateClusterConfigKey is the cluster's private cluster block.
const privateClusterConfigKey = "privateClusterConfig"

// betaAPIsKey is the cluster's {"enabledApis": [...]} block.
const betaAPIsKey = "enableK8sBetaApis"

// addBetaAPIs adds the requested beta APIs to the enabled ones. GKE cannot
// disable a beta API once enabled, so an update carries only what to add.
func addBetaAPIs(enabled, requested json.RawMessage) json.RawMessage {
	type block struct {
		EnabledAPIs []string `json:"enabledApis"`
	}

	var have, want block
	// A missing or malformed block adds nothing.
	_ = json.Unmarshal(enabled, &have)
	_ = json.Unmarshal(requested, &want)

	for _, api := range want.EnabledAPIs {
		if !slices.Contains(have.EnabledAPIs, api) {
			have.EnabledAPIs = append(have.EnabledAPIs, api)
		}
	}

	out, err := json.Marshal(have)
	if err != nil {
		return enabled
	}

	return out
}

// patchRaw sets value at path inside the JSON object raw.
func patchRaw(raw json.RawMessage, path []string, value json.RawMessage) json.RawMessage {
	if len(path) == 0 {
		return value
	}

	obj := map[string]json.RawMessage{}
	// A block that is not an object is replaced by one.
	_ = json.Unmarshal(raw, &obj)

	if obj == nil {
		obj = map[string]json.RawMessage{}
	}

	obj[path[0]] = patchRaw(obj[path[0]], path[1:], value)

	out, err := json.Marshal(obj)
	if err != nil {
		return raw
	}

	return out
}

// patchStruct returns a copy of the typed block with value set at path. A value
// the block cannot hold leaves it unchanged.
func patchStruct[T any](block *T, path []string, value json.RawMessage) *T {
	var raw json.RawMessage
	if block != nil {
		raw, _ = json.Marshal(block)
	}

	out := new(T)
	if err := json.Unmarshal(patchRaw(raw, path, value), out); err != nil {
		return block
	}

	return out
}

// removePodRanges drops the named secondary ranges from the cluster's
// additional pod ranges.
func removePodRanges(c *Cluster, remove []string) {
	if len(remove) == 0 || c.IPAllocationPolicy == nil {
		return
	}

	var cfg map[string][]string
	if json.Unmarshal(c.IPAllocationPolicy.AdditionalPodRangesConfig, &cfg) != nil {
		return
	}

	out := maps.Clone(cfg)
	out["podRangeNames"] = slices.DeleteFunc(slices.Clone(out["podRangeNames"]), func(n string) bool {
		return slices.Contains(remove, n)
	})

	raw, err := json.Marshal(out)
	if err != nil {
		return
	}

	p := *c.IPAllocationPolicy
	p.AdditionalPodRangesConfig = raw
	c.IPAllocationPolicy = &p
}

// checkAutoscalingLimit rejects an autoscaling maximum over the pool limit of
// any pool the update reaches.
func (m *Mock) checkAutoscalingLimit(location, cluster, pool string, maxNodes int64) error {
	m.mu.RLock()
	defer m.mu.RUnlock()

	pools := m.poolsWithLocked(location, cluster, nil, nil)
	for i := range pools {
		if pool != "" && pools[i].Name != pool {
			continue
		}

		if err := checkPoolZoneCount("desired_node_pool_autoscaling.max_node_count", pools[i].MachineType, maxNodes); err != nil {
			return err
		}
	}

	if pool != "" && !slices.ContainsFunc(pools, func(p NodePool) bool { return p.Name == pool }) {
		return cerrors.Newf(cerrors.NotFound, "node pool %q not found in cluster %q", pool, cluster)
	}

	return nil
}

// updatePools applies the pool-level fields of a cluster update to the targeted
// pool, or to every pool when none is named.
func (m *Mock) updatePools(location, cluster string, in *UpdateClusterInput) {
	if in.ImageType == "" && len(in.NodeImage) == 0 && in.Autoscaling == nil {
		return
	}

	defer m.syncNodes(location, cluster)

	m.mu.Lock()
	defer m.mu.Unlock()

	prefix := location + "/" + cluster + "/"

	for _, k := range sortedKeys(m.nodePools) {
		np, ok := m.nodePools.Get(k)
		if ok && hasPrefix(k, prefix) && (in.NodePoolID == "" || np.Name == in.NodePoolID) {
			applyPoolFields(&np, in)
			m.nodePools.Set(k, np)
		}
	}
}

// applyPoolFields writes the pool-level fields of a cluster update onto np.
func applyPoolFields(np *NodePool, in *UpdateClusterInput) {
	if in.ImageType != "" {
		np.ImageType = in.ImageType
	}

	if len(in.NodeImage) > 0 {
		np.NodeConfigExtra = withExtra(np.NodeConfigExtra, nodeImageConfigKey, in.NodeImage)
	}

	if a := in.Autoscaling; a != nil {
		np.AutoscalingOn, np.AutoscalingMin, np.AutoscalingMax = a.Enabled, a.MinNodeCount, a.MaxNodeCount
		np.AutoscalingConfigured = true
	}
}
