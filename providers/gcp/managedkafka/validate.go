package managedkafka

import (
	"maps"
	"math"
	"math/big"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	mkdriver "github.com/stackshy/cloudemu/v2/services/managedkafka/driver"
)

// Real-service limits, as documented on the google.golang.org/api/managedkafka/v1
// CapacityConfig / AccessConfig / ClustersCreateCall types.
const (
	minVcpuCount = 3

	gib = int64(1) << 30

	// minBytesPerVcpu / maxBytesPerVcpu bound the vCPU:GiB ratio to 1:1..1:8.
	minBytesPerVcpu = 1 * gib
	maxBytesPerVcpu = 8 * gib

	minNetworkConfigs = 1
	maxNetworkConfigs = 10

	// maxCAPools is the trustConfig.casConfigs limit.
	maxCAPools = 10

	// minBrokerDiskGib is brokerCapacityConfig.diskSizeGib's documented minimum.
	minBrokerDiskGib = 100

	// minBrokers and maxVcpuPerBroker size a cluster: it has
	// max(minBrokers, ceil(vCPUs / maxVcpuPerBroker)) brokers.
	minBrokers       = 3
	maxVcpuPerBroker = 15

	// maxLabels is Google Cloud's limit of labels on one resource.
	maxLabels = 64

	// maxTopicIDLen is Apache Kafka's own topic-name length limit.
	maxTopicIDLen = 249

	maskAll = "*"

	pathCapacity  = "capacityConfig"
	pathRebalance = "rebalanceConfig"
	pathLabels    = "labels"
	pathConfigs   = "configs"
	pathName      = "name"
	pathVersion   = "kafkaVersion"
	pathTLS       = "tlsConfig"
	pathUpdateOps = "updateOptions"
	pathBroker    = "brokerCapacityConfig"

	rebalanceUnspecified = "MODE_UNSPECIFIED"
	rebalanceNone        = "NO_REBALANCE"
	rebalanceOnScaleUp   = "AUTO_REBALANCE_ON_SCALE_UP"
	subnetPathSegments   = 6 // projects/{p}/regions/{r}/subnetworks/{s}
	subnetProjectsIdx    = 0
	subnetRegionsIdx     = 2
	subnetSubnetworksIdx = 4

	intBase = 10
	intBits = 64

	gzipMinLevel         = -1
	gzipMaxLevel         = 9
	lz4MinLevel          = 1
	lz4MaxLevel          = 17
	zstdMinLevel         = -131072
	zstdMaxLevel         = 22
	minLocalRetention    = -2
	minRetention         = -1
	minSegmentBytes      = 14
	minSegmentIndexBytes = 4
)

var (
	// clusterIDPattern is the RFC 1035 label the real API enforces (1-63 chars).
	clusterIDPattern = regexp.MustCompile(`^[a-z]([-a-z0-9]{0,61}[a-z0-9])?$`)

	// topicIDPattern is Apache Kafka's legal topic-name alphabet.
	topicIDPattern = regexp.MustCompile(`^[a-zA-Z0-9._-]+$`)

	// caPoolPattern is a CA Service pool name; it need not share the cluster's
	// project or location.
	caPoolPattern = regexp.MustCompile(`^projects/[^/]+/locations/[^/]+/caPools/[^/]+$`)

	// kmsKeyPattern is a Cloud KMS key name; it captures the location. Key ring
	// and key IDs follow Cloud KMS's own rule.
	kmsKeyPattern = regexp.MustCompile(`^projects/[^/]+/locations/([^/]+)/keyRings/[a-zA-Z0-9_-]{1,63}/cryptoKeys/[a-zA-Z0-9_-]{1,63}$`)

	// labelKeyPattern and labelValuePattern are Google Cloud's label rules:
	// lowercase and international letters, digits, underscores and dashes, at
	// most 63 characters, and a key starts with a letter.
	labelKeyPattern   = regexp.MustCompile(`^[\p{Ll}\p{Lo}][\p{Ll}\p{Lo}\p{N}_-]{0,62}$`)
	labelValuePattern = regexp.MustCompile(`^[\p{Ll}\p{Lo}\p{N}_-]{0,63}$`)

	// throttledReplicaPattern is one partitionId:brokerId entry of a throttled
	// replica list; Kafka also accepts an empty entry.
	throttledReplicaPattern = regexp.MustCompile(`^(\d+:\d+)?$`)

	// messageFormatPattern is the shape of a Kafka version, such as 0.11.0,
	// 2.8 or 3.0-IV1.
	messageFormatPattern = regexp.MustCompile(`^(0\.(8|9|10|11)|[1-9]\.\d+)(\.\d+)?(-IV\d+)?$`)
)

// topicConfigRules maps the topic-level properties of Apache Kafka 3.7 (and
// 4.3 names kept for compatibility) to value checks matching Kafka's own rules.
//
//nolint:gochecknoglobals // immutable lookup set
var topicConfigRules = map[string]func(string) bool{
	"cleanup.policy":                          cfgCleanupPolicy,
	"compression.gzip.level":                  cfgIntRange(gzipMinLevel, gzipMaxLevel),
	"compression.lz4.level":                   cfgIntRange(lz4MinLevel, lz4MaxLevel),
	"compression.type":                        cfgOneOf("uncompressed", "zstd", "lz4", "snappy", "gzip", "producer"),
	"compression.zstd.level":                  cfgIntRange(zstdMinLevel, zstdMaxLevel),
	"delete.retention.ms":                     cfgAtLeast(0),
	"file.delete.delay.ms":                    cfgAtLeast(0),
	"flush.messages":                          cfgAtLeast(1),
	"flush.ms":                                cfgAtLeast(0),
	"follower.replication.throttled.replicas": cfgThrottledReplicas,
	"index.interval.bytes":                    cfgInt32AtLeast(0),
	"leader.replication.throttled.replicas":   cfgThrottledReplicas,
	"local.retention.bytes":                   cfgAtLeast(minLocalRetention),
	"local.retention.ms":                      cfgAtLeast(minLocalRetention),
	"max.compaction.lag.ms":                   cfgAtLeast(1),
	"max.decompressed.message.bytes":          cfgAtLeast(0),
	"max.message.bytes":                       cfgInt32AtLeast(0),
	"message.downconversion.enable":           cfgBool,
	"message.format.version":                  messageFormatPattern.MatchString,
	"message.timestamp.after.max.ms":          cfgAtLeast(0),
	"message.timestamp.before.max.ms":         cfgAtLeast(0),
	"message.timestamp.difference.max.ms":     cfgAtLeast(0),
	"message.timestamp.type":                  cfgOneOf("CreateTime", "LogAppendTime"),
	"min.cleanable.dirty.ratio":               cfgRatio,
	"min.compaction.lag.ms":                   cfgAtLeast(0),
	"min.insync.replicas":                     cfgInt32AtLeast(1),
	"preallocate":                             cfgBool,
	"remote.log.copy.disable":                 cfgBool,
	"remote.log.delete.on.disable":            cfgBool,
	"remote.storage.enable":                   cfgBool,
	"retention.bytes":                         cfgAtLeast(minRetention),
	"retention.ms":                            cfgAtLeast(minRetention),
	"segment.bytes":                           cfgInt32AtLeast(minSegmentBytes),
	"segment.index.bytes":                     cfgInt32AtLeast(minSegmentIndexBytes),
	"segment.jitter.ms":                       cfgAtLeast(0),
	"segment.ms":                              cfgAtLeast(1),
	"unclean.leader.election.enable":          cfgBool,
}

func cfgBool(v string) bool { return strings.EqualFold(v, "true") || strings.EqualFold(v, "false") }

func cfgAtLeast(minVal int64) func(string) bool {
	return func(v string) bool {
		n, err := strconv.ParseInt(v, intBase, intBits)

		return err == nil && n >= minVal
	}
}

func cfgIntRange(minVal, maxVal int64) func(string) bool {
	return func(v string) bool {
		n, err := strconv.ParseInt(v, intBase, intBits)

		return err == nil && n >= minVal && n <= maxVal
	}
}

// cfgInt32AtLeast is for the properties Kafka types as a 32-bit int.
func cfgInt32AtLeast(minVal int64) func(string) bool {
	return cfgIntRange(minVal, math.MaxInt32)
}

// cfgThrottledReplicas accepts "*" or a list of partitionId:brokerId entries.
func cfgThrottledReplicas(v string) bool {
	if v == "*" {
		return true
	}

	for _, entry := range strings.Split(v, ",") {
		if !throttledReplicaPattern.MatchString(strings.TrimSpace(entry)) {
			return false
		}
	}

	return true
}

func cfgRatio(v string) bool {
	f, err := strconv.ParseFloat(v, intBits)

	return err == nil && !math.IsNaN(f) && !math.IsInf(f, 0) && f >= 0 && f <= 1
}

func cfgOneOf(allowed ...string) func(string) bool {
	return func(v string) bool { return slices.Contains(allowed, v) }
}

func cfgCleanupPolicy(v string) bool {
	if v == "" {
		return false
	}

	for _, p := range strings.Split(v, ",") {
		p = strings.TrimSpace(p)
		if p != "delete" && p != "compact" {
			return false
		}
	}

	return true
}

// applyClusterDefaults fills the fields the real API defaults when a create (or
// a masked update) leaves them unset: kafkaVersion 3.7.x. rebalanceConfig is
// not synthesized: the API treats an unset mode as NO_REBALANCE without
// echoing a rebalanceConfig back, and the google provider's rebalance_config is
// Optional (not Computed), so a returned default would be a permanent diff.
func applyClusterDefaults(c *mkdriver.Cluster) {
	if c.KafkaVersion == "" {
		c.KafkaVersion = defaultKafkaVersion
	}
}

// validateClusterID enforces the clusterId format.
func validateClusterID(id string) error {
	if id == "" {
		return cerrors.New(cerrors.InvalidArgument, "cluster_id is required")
	}

	if !clusterIDPattern.MatchString(id) {
		return cerrors.Newf(cerrors.InvalidArgument,
			"cluster_id %q must be 1-63 characters and match [a-z]([-a-z0-9]*[a-z0-9])?", id)
	}

	return nil
}

// validateTopicID enforces the topicId format.
func validateTopicID(id string) error {
	if id == "" {
		return cerrors.New(cerrors.InvalidArgument, "topic_id is required")
	}

	if len(id) > maxTopicIDLen || !topicIDPattern.MatchString(id) || id == "." || id == ".." {
		return cerrors.Newf(cerrors.InvalidArgument, "topic_id %q is not a valid Kafka topic name", id)
	}

	return nil
}

// validateCluster checks the cluster configuration: capacity, network access
// (subnets in the cluster's region), the rebalance mode enum, TLS trust config,
// per-broker disk, Kafka version and labels. The immutable kmsKey is checked on
// create only (validateKmsKey).
func validateCluster(c *mkdriver.Cluster) error {
	if err := validateCapacity(c.VcpuCount, c.MemoryBytes); err != nil {
		return err
	}

	if err := validateSubnets(c.Subnets, c.Location); err != nil {
		return err
	}

	if err := validateTLS(c.TLS); err != nil {
		return err
	}

	if err := validateKafkaVersion(c.KafkaVersion); err != nil {
		return err
	}

	if err := validateLabels(c.Labels); err != nil {
		return err
	}

	if c.BrokerDiskSizeGib != 0 && c.BrokerDiskSizeGib < minBrokerDiskGib {
		return cerrors.Newf(cerrors.InvalidArgument,
			"broker_capacity_config.disk_size_gib must be at least %d, got %d", minBrokerDiskGib, c.BrokerDiskSizeGib)
	}

	switch c.RebalanceMode {
	case "", rebalanceUnspecified, rebalanceNone, rebalanceOnScaleUp:
		return nil
	default:
		return cerrors.Newf(cerrors.InvalidArgument, "rebalance_config.mode %q is not a valid mode", c.RebalanceMode)
	}
}

// validateKafkaVersion requires a version the service runs. Google's docs list
// only 3.7.x (3.7.1): https://cloud.google.com/managed-service-for-apache-kafka/docs/release-notes
func validateKafkaVersion(version string) error {
	if version != defaultKafkaVersion {
		return cerrors.Newf(cerrors.InvalidArgument,
			"kafka_version %q is not supported; supported values: %s", version, defaultKafkaVersion)
	}

	return nil
}

// validateKmsKey requires an optional kmsKey to be a Cloud KMS key name in the
// cluster's region (the project may differ).
func validateKmsKey(key, location string) error {
	if key == "" {
		return nil
	}

	m := kmsKeyPattern.FindStringSubmatch(key)
	if m == nil {
		return cerrors.Newf(cerrors.InvalidArgument, "gcp_config.kms_key %q must be "+
			"projects/{project}/locations/{location}/keyRings/{key_ring}/cryptoKeys/{crypto_key}", key)
	}

	if m[1] != location {
		return cerrors.Newf(cerrors.InvalidArgument,
			"gcp_config.kms_key %q is in location %q; it must be in the cluster's region %q", key, m[1], location)
	}

	return nil
}

// validateLabels enforces Google Cloud's label count, key and value rules.
func validateLabels(labels map[string]string) error {
	if len(labels) > maxLabels {
		return cerrors.Newf(cerrors.InvalidArgument, "labels must contain at most %d entries, got %d", maxLabels, len(labels))
	}

	for k, v := range labels {
		if !labelKeyPattern.MatchString(k) {
			return cerrors.Newf(cerrors.InvalidArgument, "label key %q must be 1-63 characters, start with a lowercase letter "+
				"and contain only lowercase letters, digits, underscores and dashes", k)
		}

		if !labelValuePattern.MatchString(v) {
			return cerrors.Newf(cerrors.InvalidArgument, "value %q of label %q must be at most 63 characters "+
				"and contain only lowercase letters, digits, underscores and dashes", v, k)
		}
	}

	return nil
}

// validateTLS requires at most maxCAPools trust-config CA pools, each a CA
// Service pool name.
func validateTLS(tls *mkdriver.TLSConfig) error {
	if tls == nil {
		return nil
	}

	if len(tls.CAPools) > maxCAPools {
		return cerrors.Newf(cerrors.InvalidArgument,
			"tls_config.trust_config.cas_configs must contain at most %d entries, got %d", maxCAPools, len(tls.CAPools))
	}

	for _, p := range tls.CAPools {
		if !caPoolPattern.MatchString(p) {
			return cerrors.Newf(cerrors.InvalidArgument,
				"cas_configs.ca_pool %q must be projects/{project}/locations/{location}/caPools/{ca_pool}", p)
		}
	}

	return nil
}

// validateCapacity enforces vcpuCount >= 3 and 1 GiB..8 GiB of memory per vCPU
// (inclusive). Both unset means the required capacityConfig is missing.
func validateCapacity(vcpu, memory int64) error {
	if vcpu == 0 && memory == 0 {
		return cerrors.New(cerrors.InvalidArgument, "capacity_config is required")
	}

	if vcpu < minVcpuCount {
		return cerrors.Newf(cerrors.InvalidArgument,
			"capacity_config.vcpu_count must be at least %d, got %d", minVcpuCount, vcpu)
	}

	if vcpu > math.MaxInt64/maxBytesPerVcpu {
		return cerrors.Newf(cerrors.InvalidArgument, "capacity_config.vcpu_count %d is too large", vcpu)
	}

	if memory < vcpu*minBytesPerVcpu || memory > vcpu*maxBytesPerVcpu {
		return cerrors.Newf(cerrors.InvalidArgument,
			"capacity_config.memory_bytes must be between 1 GiB and 8 GiB per vCPU (%d..%d for %d vCPUs), got %d",
			vcpu*minBytesPerVcpu, vcpu*maxBytesPerVcpu, vcpu, memory)
	}

	return nil
}

// validateSubnets requires 1..10 network configs, each naming a subnet as
// projects/{project}/regions/{region}/subnetworks/{subnet} in the cluster's
// region (the project may differ), as the real API requires.
func validateSubnets(subnets []string, location string) error {
	if len(subnets) < minNetworkConfigs || len(subnets) > maxNetworkConfigs {
		return cerrors.Newf(cerrors.InvalidArgument,
			"gcp_config.access_config.network_configs must contain %d to %d entries, got %d",
			minNetworkConfigs, maxNetworkConfigs, len(subnets))
	}

	for _, s := range subnets {
		if !validSubnet(s) {
			return cerrors.Newf(cerrors.InvalidArgument,
				"network_configs.subnet %q must be projects/{project}/regions/{region}/subnetworks/{subnet}", s)
		}

		if region := strings.Split(s, "/")[subnetRegionsIdx+1]; region != location {
			return cerrors.Newf(cerrors.InvalidArgument,
				"network_configs.subnet %q is in region %q; it must be in the cluster's region %q", s, region, location)
		}
	}

	return nil
}

// validSubnet reports whether s is a well-formed subnetwork resource name.
func validSubnet(s string) bool {
	parts := strings.Split(s, "/")
	if len(parts) != subnetPathSegments {
		return false
	}

	for _, p := range parts {
		if p == "" {
			return false
		}
	}

	return parts[subnetProjectsIdx] == "projects" && parts[subnetRegionsIdx] == "regions" &&
		parts[subnetSubnetworksIdx] == "subnetworks"
}

// brokersFor returns how many brokers the service provisions for vcpu vCPUs.
func brokersFor(vcpu int64) int64 {
	n := vcpu / maxVcpuPerBroker
	if vcpu%maxVcpuPerBroker != 0 {
		n++
	}

	return max(minBrokers, n)
}

// brokerCount returns c's brokers: those its vCPUs need, or the ones it already
// has when that is more, since a downscale deletes no broker.
func brokerCount(c *mkdriver.Cluster) int64 {
	return max(c.BrokerCount, brokersFor(c.VcpuCount))
}

// validateDownscale keeps at least 1 vCPU for each existing broker, since an
// update removes none:
// https://cloud.google.com/managed-service-for-apache-kafka/docs/plan-cluster-size
// The 1 GiB per broker it also asks for follows from validateCapacity.
func validateDownscale(vcpu, brokers int64) error {
	if vcpu < brokers {
		return cerrors.Newf(cerrors.InvalidArgument,
			"capacity_config.vcpu_count must be at least 1 per existing broker (%d), got %d", brokers, vcpu)
	}

	return nil
}

// validateUpscaleBrokerDrop refuses an upscale that cuts average vCPU or
// memory per broker by more than 10% (below 90% of the previous average) unless
// update_options.allow_broker_downscale_on_cluster_upscale is set:
// https://cloud.google.com/managed-service-for-apache-kafka/docs/update-cluster
func validateUpscaleBrokerDrop(prev, next *mkdriver.Cluster, oldBrokers, newBrokers int64) error {
	if next.AllowBrokerDownscaleOnClusterUpscale {
		return nil
	}

	if next.VcpuCount <= prev.VcpuCount && next.MemoryBytes <= prev.MemoryBytes {
		return nil
	}

	if dropsOver10Pct(prev.VcpuCount, oldBrokers, next.VcpuCount, newBrokers) {
		return cerrors.Newf(cerrors.InvalidArgument,
			"upscaling from %d vCPUs (%d brokers) to %d vCPUs (%d brokers) reduces average vCPU per broker "+
				"by more than 10%%; set update_options.allow_broker_downscale_on_cluster_upscale to allow",
			prev.VcpuCount, oldBrokers, next.VcpuCount, newBrokers)
	}

	if dropsOver10Pct(prev.MemoryBytes, oldBrokers, next.MemoryBytes, newBrokers) {
		return cerrors.Newf(cerrors.InvalidArgument,
			"upscaling from %d memory_bytes (%d brokers) to %d memory_bytes (%d brokers) reduces average memory "+
				"per broker by more than 10%%; set update_options.allow_broker_downscale_on_cluster_upscale to allow",
			prev.MemoryBytes, oldBrokers, next.MemoryBytes, newBrokers)
	}

	return nil
}

// dropsOver10Pct reports whether newVal/newBrokers < 0.9 * (oldVal/oldBrokers),
// computed exactly as 10*newVal*oldBrokers < 9*oldVal*newBrokers.
func dropsOver10Pct(oldVal, oldBrokers, newVal, newBrokers int64) bool {
	const (
		newFactor = 10
		oldFactor = 9
	)

	lhs := new(big.Int).Mul(big.NewInt(newFactor), big.NewInt(newVal))
	lhs.Mul(lhs, big.NewInt(oldBrokers))

	rhs := new(big.Int).Mul(big.NewInt(oldFactor), big.NewInt(oldVal))
	rhs.Mul(rhs, big.NewInt(newBrokers))

	return lhs.Cmp(rhs) < 0
}

// validateReplication requires a broker for every replica of a partition.
func validateReplication(factor int32, brokers int64) error {
	if int64(factor) > brokers {
		return cerrors.Newf(cerrors.InvalidArgument,
			"replication_factor %d exceeds the number of brokers in the cluster (%d)", factor, brokers)
	}

	return nil
}

// validateTopic requires positive partition and replication counts, and configs
// that name Kafka topic properties.
func validateTopic(t *mkdriver.Topic) error {
	if t.PartitionCount <= 0 {
		return cerrors.Newf(cerrors.InvalidArgument, "partition_count must be greater than 0, got %d", t.PartitionCount)
	}

	if t.ReplicationFactor <= 0 {
		return cerrors.Newf(cerrors.InvalidArgument, "replication_factor must be greater than 0, got %d", t.ReplicationFactor)
	}

	for name, value := range t.Configs {
		check, ok := topicConfigRules[name]
		if !ok {
			return cerrors.Newf(cerrors.InvalidArgument, "configs: unknown topic config name %q", name)
		}

		// Kafka trims every value before it parses it (ConfigDef.parseType).
		if !check(strings.TrimSpace(value)) {
			return cerrors.Newf(cerrors.InvalidArgument, "configs: invalid value %q for topic config %q", value, name)
		}
	}

	return nil
}

// clusterMaskAppliers maps each mutable cluster field-mask path (camelCase) to
// the copy it performs from the request onto the stored cluster.
//
//nolint:gochecknoglobals // immutable lookup table
var clusterMaskAppliers = map[string]func(dst, src *mkdriver.Cluster){
	pathCapacity: func(dst, src *mkdriver.Cluster) {
		dst.VcpuCount, dst.MemoryBytes = src.VcpuCount, src.MemoryBytes
	},
	"capacityConfig.vcpuCount":              func(dst, src *mkdriver.Cluster) { dst.VcpuCount = src.VcpuCount },
	"capacityConfig.memoryBytes":            func(dst, src *mkdriver.Cluster) { dst.MemoryBytes = src.MemoryBytes },
	"gcpConfig.accessConfig":                copySubnets,
	"gcpConfig.accessConfig.networkConfigs": copySubnets,
	pathRebalance:                           func(dst, src *mkdriver.Cluster) { dst.RebalanceMode = src.RebalanceMode },
	"rebalanceConfig.mode":                  func(dst, src *mkdriver.Cluster) { dst.RebalanceMode = src.RebalanceMode },
	pathLabels:                              func(dst, src *mkdriver.Cluster) { dst.Labels = maps.Clone(src.Labels) },
	pathVersion:                             func(dst, src *mkdriver.Cluster) { dst.KafkaVersion = src.KafkaVersion },
	pathTLS:                                 func(dst, src *mkdriver.Cluster) { dst.TLS = src.TLS.Clone() },
	"tlsConfig.sslPrincipalMappingRules":    copyPrincipalRules,
	"tlsConfig.trustConfig":                 copyCAPools,
	"tlsConfig.trustConfig.casConfigs":      copyCAPools,
	pathUpdateOps:                           copyUpdateOptions,
	"updateOptions.allowBrokerDownscaleOnClusterUpscale": copyUpdateOptions,
	pathBroker:                         func(dst, src *mkdriver.Cluster) { dst.BrokerDiskSizeGib = src.BrokerDiskSizeGib },
	"brokerCapacityConfig.diskSizeGib": func(dst, src *mkdriver.Cluster) { dst.BrokerDiskSizeGib = src.BrokerDiskSizeGib },
}

func copyUpdateOptions(dst, src *mkdriver.Cluster) {
	dst.AllowBrokerDownscaleOnClusterUpscale = src.AllowBrokerDownscaleOnClusterUpscale
}

// copyPrincipalRules sets tlsConfig.sslPrincipalMappingRules, creating the TLS
// block if the cluster had none.
func copyPrincipalRules(dst, src *mkdriver.Cluster) {
	rules := ""
	if src.TLS != nil {
		rules = src.TLS.SSLPrincipalMappingRules
	}

	dst.TLS = ensureTLS(dst.TLS)
	dst.TLS.SSLPrincipalMappingRules = rules
}

// copyCAPools sets tlsConfig.trustConfig.casConfigs, creating the TLS block if
// the cluster had none.
func copyCAPools(dst, src *mkdriver.Cluster) {
	var pools []string
	if src.TLS != nil {
		pools = append([]string(nil), src.TLS.CAPools...)
	}

	dst.TLS = ensureTLS(dst.TLS)
	dst.TLS.CAPools = pools
}

func ensureTLS(t *mkdriver.TLSConfig) *mkdriver.TLSConfig {
	if t == nil {
		return &mkdriver.TLSConfig{}
	}

	return t
}

// clusterFixedPaths are cluster field-mask paths that exist on the resource but
// cannot be updated (immutable or output-only).
//
//nolint:gochecknoglobals // immutable lookup set
var clusterFixedPaths = map[string]bool{
	pathName: true, "state": true, "createTime": true, "updateTime": true,
	"satisfiesPzi": true, "satisfiesPzs": true, "gcpConfig.kmsKey": true,
	"brokerDetails": true,
}

func copySubnets(dst, src *mkdriver.Cluster) { dst.Subnets = append([]string(nil), src.Subnets...) }

// applyClusterMask copies the masked fields of src onto dst. The mask is
// required; "*" updates every mutable field. "gcpConfig" updates the access
// config and rejects a kmsKey change (kmsKey is immutable).
func applyClusterMask(dst, src *mkdriver.Cluster, mask []string) error {
	if len(mask) == 0 {
		return cerrors.New(cerrors.InvalidArgument, "update_mask is required")
	}

	for _, raw := range mask {
		if key, ok := mapKeyPath(raw, pathLabels); ok {
			dst.Labels = copyMapEntry(dst.Labels, src.Labels, key)
			continue
		}

		path := camelPath(raw)

		switch {
		case path == maskAll || path == "gcpConfig":
			if src.KmsKey != "" && src.KmsKey != dst.KmsKey {
				return cerrors.New(cerrors.InvalidArgument, "gcp_config.kms_key is immutable")
			}

			applyAllCluster(dst, src, path)
		case clusterMaskAppliers[path] != nil:
			clusterMaskAppliers[path](dst, src)
		case clusterFixedPaths[path]:
			return cerrors.Newf(cerrors.InvalidArgument, "field %q in update_mask is immutable or output only", raw)
		default:
			return cerrors.Newf(cerrors.InvalidArgument, "unknown field %q in update_mask", raw)
		}
	}

	return nil
}

// applyAllCluster applies the "*" mask (every mutable field) or the "gcpConfig"
// mask (the access config only).
func applyAllCluster(dst, src *mkdriver.Cluster, path string) {
	copySubnets(dst, src)

	if path != maskAll {
		return
	}

	for _, p := range []string{pathCapacity, pathRebalance, pathLabels, pathVersion, pathTLS, pathUpdateOps, pathBroker} {
		clusterMaskAppliers[p](dst, src)
	}
}

// applyTopicMask copies the masked fields of src onto dst. The mask is
// required; "*" updates every mutable field (partitionCount, configs), and
// rejects a replicationFactor change.
func applyTopicMask(dst, src *mkdriver.Topic, mask []string) error {
	if len(mask) == 0 {
		return cerrors.New(cerrors.InvalidArgument, "update_mask is required")
	}

	for _, raw := range mask {
		if key, ok := mapKeyPath(raw, pathConfigs); ok {
			dst.Configs = copyMapEntry(dst.Configs, src.Configs, key)
			continue
		}

		switch camelPath(raw) {
		case maskAll:
			if src.ReplicationFactor != 0 && src.ReplicationFactor != dst.ReplicationFactor {
				return cerrors.New(cerrors.InvalidArgument, "replication_factor is immutable")
			}

			dst.PartitionCount = src.PartitionCount
			dst.Configs = maps.Clone(src.Configs)
		case "partitionCount":
			dst.PartitionCount = src.PartitionCount
		case pathConfigs:
			dst.Configs = maps.Clone(src.Configs)
		case "replicationFactor", pathName:
			return cerrors.Newf(cerrors.InvalidArgument, "field %q in update_mask is immutable", raw)
		default:
			return cerrors.Newf(cerrors.InvalidArgument, "unknown field %q in update_mask", raw)
		}
	}

	return nil
}

// mapKeyPath reads a field-mask path that names one entry of the map field, and
// returns the entry's key as written. It accepts field["key"] (the form gcloud
// sends), field.`key` and field.key, where the key may itself hold dots
// ("configs.retention.ms").
func mapKeyPath(raw, field string) (key string, ok bool) {
	rest, ok := strings.CutPrefix(strings.TrimSpace(raw), field)
	if !ok {
		return "", false
	}

	for _, quote := range [][2]string{{`["`, `"]`}, {".`", "`"}, {".", ""}} {
		inner, opened := strings.CutPrefix(rest, quote[0])
		if !opened {
			continue
		}

		key, closed := strings.CutSuffix(inner, quote[1])

		return key, closed && key != ""
	}

	return "", false
}

// copyMapEntry sets dst[key] to src's value, or removes the entry when src has
// none, and returns the resulting map (nil when it ends up empty).
func copyMapEntry(dst, src map[string]string, key string) map[string]string {
	out := make(map[string]string, len(dst))
	maps.Copy(out, dst)

	if v, ok := src[key]; ok {
		out[key] = v
	} else {
		delete(out, key)
	}

	if len(out) == 0 {
		return nil
	}

	return out
}

// camelPath converts a snake_case field-mask path (the proto form) to the
// camelCase JSON form, so both spellings are accepted.
func camelPath(p string) string {
	p = strings.TrimSpace(p)
	if !strings.Contains(p, "_") {
		return p
	}

	var b strings.Builder

	upper := false

	for _, r := range p {
		if r == '_' {
			upper = true
			continue
		}

		if upper {
			r = unicode.ToUpper(r)
			upper = false
		}

		b.WriteRune(r)
	}

	return b.String()
}
