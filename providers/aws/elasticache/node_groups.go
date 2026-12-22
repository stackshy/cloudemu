package elasticache

import (
	"fmt"
	"slices"
	"strconv"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	cachedriver "github.com/stackshy/cloudemu/v2/services/cache/driver"
)

const (
	clusterModeEnabled    = "enabled"
	clusterModeDisabled   = "disabled"
	clusterModeCompatible = "compatible"

	roleReplica = "replica"
	rolePrimary = "primary"

	totalHashSlots       = 16384
	maxNodeGroups        = 90
	maxReplicasPerShard  = 5
	maxNodeGroupIDDigits = 4
	firstNodeID          = "0001"
	firstReplicaIndex    = 2
	azLetters            = "abcdef"
)

// shardPlan is the validated shape of one shard to build.
type shardPlan struct {
	id         string
	slots      string
	replicas   int
	primaryAZ  string
	replicaAZs []string
}

func invalidCombination(format string, args ...any) *Fault {
	return newFault(cerrors.InvalidArgument, FaultInvalidParameterCombination, format, args...)
}

func invalidValue(format string, args ...any) *Fault {
	return newFault(cerrors.InvalidArgument, FaultInvalidParameterValue, format, args...)
}

// resolveClusterMode decides whether a create asks for a cluster-mode-enabled
// group: an explicit ClusterMode wins; otherwise more than one shard, a
// NodeGroupConfiguration, or a ".cluster.on" parameter group implies it.
func resolveClusterMode(cfg *cachedriver.ReplicationGroupConfig) (string, error) {
	switch cfg.ClusterMode {
	case clusterModeEnabled, clusterModeDisabled, clusterModeCompatible:
		return cfg.ClusterMode, nil
	case "":
	default:
		return "", invalidValue("Invalid value for ClusterMode: %s", cfg.ClusterMode)
	}

	if cfg.NumNodeGroups > 1 || len(cfg.NodeGroups) > 0 || strings.HasSuffix(cfg.ParameterGroupName, clusterOnSuffix) {
		return clusterModeEnabled, nil
	}

	return clusterModeDisabled, nil
}

// planShards validates the shard-related create parameters and returns the
// shards to build.
func planShards(cfg *cachedriver.ReplicationGroupConfig, mode string) ([]shardPlan, error) {
	clustered := mode == clusterModeEnabled

	if err := validateShardParams(cfg, clustered); err != nil {
		return nil, err
	}

	count := max(cfg.NumNodeGroups, 1)
	if len(cfg.NodeGroups) > 0 {
		count = len(cfg.NodeGroups)
	}

	if count > maxNodeGroups {
		return nil, newFault(cerrors.InvalidArgument, FaultNodeGroupsQuotaExceeded,
			"the requested number of node groups (%d) exceeds the limit of %d", count, maxNodeGroups)
	}

	replicas := 0
	if cfg.ReplicasPerNodeGroup != nil {
		replicas = *cfg.ReplicasPerNodeGroup
	}

	if !clustered && cfg.ReplicasPerNodeGroup == nil {
		replicas = max(cfg.NumCacheNodes, 1) - 1
	}

	slots := evenSlots(count)
	plans := make([]shardPlan, count)

	for i := range plans {
		plans[i] = shardPlan{id: fmt.Sprintf("%04d", i+1), slots: slots[i], replicas: replicas}
		if !clustered {
			plans[i].slots = ""
		}
	}

	return applyShardConfigs(plans, cfg.NodeGroups, clustered)
}

func validateShardParams(cfg *cachedriver.ReplicationGroupConfig, clustered bool) error {
	if err := validateShardCounts(cfg); err != nil {
		return err
	}

	if err := validateShardCombination(cfg); err != nil {
		return err
	}

	if clustered && !cfg.AutomaticFailoverEnabled {
		return invalidCombination("Automatic failover must be enabled for cluster mode enabled replication groups")
	}

	if !clustered && (cfg.NumNodeGroups > 1 || len(cfg.NodeGroups) > 1) {
		return invalidCombination("a cluster mode disabled replication group has exactly one node group")
	}

	return nil
}

// validateShardCombination rejects shard parameters that cannot be combined.
func validateShardCombination(cfg *cachedriver.ReplicationGroupConfig) error {
	if cfg.NumCacheNodes > 0 && (cfg.NumNodeGroups > 1 || cfg.ReplicasPerNodeGroup != nil || len(cfg.NodeGroups) > 0) {
		return invalidCombination("NumCacheClusters cannot be combined with NumNodeGroups, " +
			"ReplicasPerNodeGroup or NodeGroupConfiguration")
	}

	if len(cfg.NodeGroups) > 0 && cfg.NumNodeGroups > 0 && cfg.NumNodeGroups != len(cfg.NodeGroups) {
		return invalidCombination("NumNodeGroups (%d) does not match the %d NodeGroupConfiguration entries",
			cfg.NumNodeGroups, len(cfg.NodeGroups))
	}

	return nil
}

// validateShardCounts checks the numeric shard parameters against their limits.
func validateShardCounts(cfg *cachedriver.ReplicationGroupConfig) error {
	if cfg.NumNodeGroups < 0 || cfg.NumNodeGroups > maxNodeGroups {
		return newFault(cerrors.InvalidArgument, FaultNodeGroupsQuotaExceeded,
			"NumNodeGroups must be between 1 and %d", maxNodeGroups)
	}

	if r := cfg.ReplicasPerNodeGroup; r != nil && (*r < 0 || *r > maxReplicasPerShard) {
		return invalidValue("ReplicasPerNodeGroup must be between 0 and %d", maxReplicasPerShard)
	}

	return nil
}

// applyShardConfigs overlays NodeGroupConfiguration entries on the default plans.
func applyShardConfigs(plans []shardPlan, cfgs []cachedriver.NodeGroupConfig, clustered bool) ([]shardPlan, error) {
	if len(cfgs) == 0 {
		return plans, nil
	}

	seen := map[string]bool{}
	withSlots := 0

	for i := range cfgs {
		if err := applyShardConfig(&plans[i], &cfgs[i], seen); err != nil {
			return nil, err
		}

		if cfgs[i].Slots != "" {
			withSlots++
		}
	}

	if withSlots == 0 {
		return plans, nil
	}

	if !clustered {
		return nil, invalidCombination("Slots apply only to cluster mode enabled replication groups")
	}

	if withSlots != len(cfgs) {
		return nil, invalidValue("Slots must be given for every node group or for none")
	}

	return plans, validateSlotCoverage(plans)
}

// applyShardConfig overlays one NodeGroupConfiguration on its plan.
func applyShardConfig(p *shardPlan, c *cachedriver.NodeGroupConfig, seen map[string]bool) error {
	if c.ID != "" {
		if !validNodeGroupID(c.ID) {
			return invalidValue("Invalid NodeGroupId: %s", c.ID)
		}

		p.id = padNodeGroupID(c.ID)
	}

	if seen[p.id] {
		return invalidValue("Duplicate NodeGroupId: %s", p.id)
	}

	seen[p.id] = true

	if c.ReplicaCount != nil {
		if *c.ReplicaCount < 0 || *c.ReplicaCount > maxReplicasPerShard {
			return invalidValue("ReplicaCount must be between 0 and %d", maxReplicasPerShard)
		}

		p.replicas = *c.ReplicaCount
	}

	if len(c.ReplicaAZs) > 0 && len(c.ReplicaAZs) != p.replicas {
		return invalidCombination("ReplicaAvailabilityZones count (%d) must match the replica count (%d)",
			len(c.ReplicaAZs), p.replicas)
	}

	p.primaryAZ, p.replicaAZs = c.PrimaryAZ, c.ReplicaAZs

	if c.Slots != "" {
		p.slots = c.Slots
	}

	return nil
}

func validNodeGroupID(id string) bool {
	if id == "" || len(id) > maxNodeGroupIDDigits {
		return false
	}

	_, err := strconv.ParseUint(id, 10, 32)

	return err == nil && !strings.ContainsAny(id, "+-")
}

func padNodeGroupID(id string) string {
	n, _ := strconv.Atoi(id)

	return fmt.Sprintf("%04d", n)
}

// parseSlots parses "start-end" into its bounds.
func parseSlots(s string) (lo, hi int, err error) {
	a, b, ok := strings.Cut(s, "-")
	if !ok {
		return 0, 0, invalidValue("Invalid Slots %q: expected start-end", s)
	}

	lo, e1 := strconv.Atoi(a)
	hi, e2 := strconv.Atoi(b)

	if e1 != nil || e2 != nil || lo < 0 || hi < lo || hi >= totalHashSlots {
		return 0, 0, invalidValue("Invalid Slots %q: must be within 0-%d", s, totalHashSlots-1)
	}

	return lo, hi, nil
}

// validateSlotCoverage requires the shards' ranges to tile 0-16383 exactly.
func validateSlotCoverage(plans []shardPlan) error {
	type rng struct{ lo, hi int }

	ranges := make([]rng, 0, len(plans))

	for i := range plans {
		lo, hi, err := parseSlots(plans[i].slots)
		if err != nil {
			return err
		}

		ranges = append(ranges, rng{lo, hi})
	}

	slices.SortFunc(ranges, func(a, b rng) int { return a.lo - b.lo })

	next := 0

	for _, r := range ranges {
		if r.lo != next {
			return invalidValue("Slots must cover 0-%d without gaps or overlap", totalHashSlots-1)
		}

		next = r.hi + 1
	}

	if next != totalHashSlots {
		return invalidValue("Slots must cover 0-%d without gaps or overlap", totalHashSlots-1)
	}

	return nil
}

// evenSlots splits the hash space into n ranges, the first shards taking the
// remainder as ElastiCache does (0-5461, 5462-10922, 10923-16383 for three).
func evenSlots(n int) []string {
	out := make([]string, n)
	base, extra := totalHashSlots/n, totalHashSlots%n
	start := 0

	for i := range out {
		size := base
		if i < extra {
			size++
		}

		out[i] = fmt.Sprintf("%d-%d", start, start+size-1)
		start += size
	}

	return out
}

// memberID names a shard member: "<rg>-001" for cluster mode disabled,
// "<rg>-<shard>-<node>" for cluster mode enabled.
func memberID(rgID, shardID string, clustered bool, idx int) string {
	if clustered {
		return fmt.Sprintf("%s-%s-%03d", rgID, shardID, idx)
	}

	return fmt.Sprintf("%s-%03d", rgID, idx)
}

func az(region string, i int) string {
	return region + string(azLetters[i%len(azLetters)])
}

// buildNodeGroups materializes the planned shards.
func buildNodeGroups(rgID, region string, clustered bool, plans []shardPlan) []cachedriver.NodeGroup {
	groups := make([]cachedriver.NodeGroup, 0, len(plans))

	for i := range plans {
		p := &plans[i]
		ng := cachedriver.NodeGroup{ID: p.id, Status: statusAvailable, Slots: p.slots}

		primaryAZ := p.primaryAZ
		if primaryAZ == "" {
			primaryAZ = az(region, 0)
		}

		ng.Members = append(ng.Members, cachedriver.NodeGroupMember{
			ClusterID: memberID(rgID, p.id, clustered, 1), NodeID: firstNodeID, Role: rolePrimary, AvailabilityZone: primaryAZ,
		})

		for r := range p.replicas {
			zone := az(region, r+1)
			if r < len(p.replicaAZs) {
				zone = p.replicaAZs[r]
			}

			ng.Members = append(ng.Members, cachedriver.NodeGroupMember{
				ClusterID: memberID(rgID, p.id, clustered, r+firstReplicaIndex), NodeID: firstNodeID, Role: roleReplica, AvailabilityZone: zone,
			})
		}

		groups = append(groups, ng)
	}

	return groups
}

// flattenMembers lists every member cluster id of the shards, in shard order.
func flattenMembers(groups []cachedriver.NodeGroup) []string {
	var out []string

	for i := range groups {
		for _, mem := range groups[i].Members {
			out = append(out, mem.ClusterID)
		}
	}

	slices.Sort(out)

	return out
}

// syncShape refreshes the derived fields (members, node count, endpoints) after
// the shards changed.
func syncShape(rg *cachedriver.ReplicationGroup) {
	rg.MemberClusters = flattenMembers(rg.NodeGroups)
	rg.NumCacheNodes = len(rg.MemberClusters)
}

func cloneNodeGroups(in []cachedriver.NodeGroup) []cachedriver.NodeGroup {
	out := make([]cachedriver.NodeGroup, len(in))

	for i := range in {
		out[i] = in[i]
		out[i].Members = slices.Clone(in[i].Members)
	}

	return out
}

func findNodeGroup(rg *cachedriver.ReplicationGroup, id string) int {
	return slices.IndexFunc(rg.NodeGroups, func(g cachedriver.NodeGroup) bool { return g.ID == id })
}

// nextMemberIndex returns the lowest unused member index of a shard.
func nextMemberIndex(rgID string, ng *cachedriver.NodeGroup, clustered bool) int {
	for i := 1; ; i++ {
		id := memberID(rgID, ng.ID, clustered, i)

		if !slices.ContainsFunc(ng.Members, func(m cachedriver.NodeGroupMember) bool { return m.ClusterID == id }) {
			return i
		}
	}
}

// resizeReplicas grows or shrinks a shard to the given replica count, removing
// the highest-numbered replicas first.
func resizeReplicas(rg *cachedriver.ReplicationGroup, ng *cachedriver.NodeGroup, replicas int, azs []string, region string) {
	clustered := rg.ClusterEnabled
	have := len(ng.Members) - 1

	for have < replicas {
		idx := nextMemberIndex(rg.ID, ng, clustered)
		zone := az(region, len(ng.Members))

		if have < len(azs) {
			zone = azs[have]
		}

		ng.Members = append(ng.Members, cachedriver.NodeGroupMember{
			ClusterID: memberID(rg.ID, ng.ID, clustered, idx), NodeID: firstNodeID, Role: roleReplica, AvailabilityZone: zone,
		})
		have++
	}

	for have > replicas {
		cut := -1

		for i := len(ng.Members) - 1; i >= 0; i-- {
			if ng.Members[i].Role == roleReplica {
				cut = i
				break
			}
		}

		ng.Members = slices.Delete(ng.Members, cut, cut+1)
		have--
	}
}
