package opensearch

import (
	"context"
	"encoding/json"
	"fmt"
	"hash/fnv"
	"sort"
	"strings"

	"github.com/stackshy/cloudemu/v2/internal/idgen"
	"github.com/stackshy/cloudemu/v2/services/opensearch/driver"
	"github.com/stackshy/cloudemu/v2/services/opensearch/searchengine"
)

// copyClusterConfig returns a value copy of a ClusterConfig (all scalar fields,
// no reference members) so callers cannot alias stored state.
func copyClusterConfig(c driver.ClusterConfig) driver.ClusterConfig {
	return c
}

// snapshotStatus returns a deep copy of a stored DomainStatus so a reader
// cannot alias the Tags/AdvancedOptions/RawOptions maps under the lock.
//
//nolint:gocritic // hugeParam: takes a value by design to snapshot a copy of stored state.
func snapshotStatus(s driver.DomainStatus) driver.DomainStatus {
	out := s
	out.ClusterConfig = copyClusterConfig(s.ClusterConfig)
	out.AdvancedOptions = copyTags(s.AdvancedOptions)
	out.Endpoints = copyTags(s.Endpoints)
	out.RawOptions = copyRaw(s.RawOptions)

	return out
}

// snapshotConfig returns a deep copy of a stored DomainConfig.
//
//nolint:gocritic // hugeParam: takes a value by design to snapshot a copy of stored state.
func snapshotConfig(c driver.DomainConfig) driver.DomainConfig {
	out := c
	out.ClusterConfig = copyClusterConfig(c.ClusterConfig)
	out.AdvancedOptions = copyTags(c.AdvancedOptions)
	out.RawOptions = copyRaw(c.RawOptions)

	return out
}

// Cluster configuration of a domain whose request leaves it out. AWS does not
// document these values; they are the defaults of the Terraform AWS provider.
const (
	defaultInstanceType  = "m3.medium.search"
	defaultInstanceCount = 1
)

// withClusterDefaults fills the data node type and count a request omitted.
func withClusterDefaults(c driver.ClusterConfig) driver.ClusterConfig {
	if c.InstanceType == "" {
		c.InstanceType = defaultInstanceType
	}

	if c.InstanceCount == 0 {
		c.InstanceCount = defaultInstanceCount
	}

	return c
}

// CreateDomain provisions a domain. It is Active with an endpoint at once,
// unless AsyncSettle opens a Creating window.
//
//nolint:gocritic // hugeParam: signature is fixed by the driver.OpenSearch interface (by-value input).
func (m *Mock) CreateDomain(_ context.Context, in driver.CreateDomainInput) (*driver.DomainStatus, error) {
	if err := validateDomainName(in.DomainName); err != nil {
		return nil, err
	}

	if len(in.Tags) > maxTags {
		return nil, limitExceeded("A domain may have at most %d tags", maxTags)
	}

	engine := in.EngineVersion
	if engine == "" {
		engine = defaultEngine
	}

	now := m.now()
	cfg := withClusterDefaults(in.ClusterConfig)
	raw := fillDefaultOptionBlocks(copyRaw(in.RawOptions))

	// A VPC-access domain (created with VPCOptions carrying subnets) has no
	// public Endpoint; instead it exposes Endpoints["vpc"], and AWS enriches the
	// returned VPCOptions with a derived VPCId and AvailabilityZones.
	endpoint := m.endpointFor(in.DomainName)

	var endpoints map[string]string

	if vpcEndpoints, enriched, ok := m.deriveVPC(raw, in.DomainName); ok {
		endpoint = ""
		endpoints = vpcEndpoints
		raw["VPCOptions"] = enriched
	}

	status := driver.DomainStatus{
		DomainID:               m.opts.AccountID + "/" + in.DomainName,
		DomainName:             in.DomainName,
		ARN:                    m.domainARN(in.DomainName),
		Created:                true,
		Deleted:                false,
		Processing:             false,
		EngineVersion:          engine,
		Endpoint:               endpoint,
		Endpoints:              endpoints,
		DomainProcessingStatus: driver.ProcessingActive,
		ClusterConfig:          cfg,
		AccessPolicies:         in.AccessPolicies,
		AdvancedOptions:        copyTags(in.AdvancedOptions),
		IPAddressType:          in.IPAddressType,
		EngineMode:             in.EngineMode,
		RawOptions:             copyRaw(raw),
		CreatedAt:              now,
	}

	dd := &domainData{
		status: status,
		config: driver.DomainConfig{
			EngineVersion:   engine,
			ClusterConfig:   cfg,
			AccessPolicies:  in.AccessPolicies,
			AdvancedOptions: copyTags(in.AdvancedOptions),
			IPAddressType:   in.IPAddressType,
			RawOptions:      copyRaw(raw),
			CreatedAt:       now,
			UpdatedAt:       now,
		},
		tags:     copyTags(in.Tags),
		dataSrcs: map[string]driver.DataSource{},
		readyAt:  m.settleUntil(domainCreateSettle),
		cluster:  searchengine.New(m.opts.Clock),
	}

	// Claim the name atomically; a losing racer sees the duplicate exception.
	if !m.claimDomain(in.DomainName, dd) {
		return nil, alreadyExists("Domain already exists: %s", in.DomainName)
	}

	dd.mu.RLock()
	defer dd.mu.RUnlock()

	out := observedStatus(dd, now)

	return &out, nil
}

// defaultOptionBlocks are the option blocks real AWS OpenSearch always includes
// in a DescribeDomain response, even when the caller omitted them at create.
// They are materialized at create so a minimal domain round-trips like real AWS,
// the terraform provider's read path dereferences CognitoOptions and
// EBSOptions without a nil check and panics if they are absent.
func defaultOptionBlocks() map[string]json.RawMessage {
	return map[string]json.RawMessage{
		"EBSOptions":                  json.RawMessage(`{"EBSEnabled":false}`),
		"CognitoOptions":              json.RawMessage(`{"Enabled":false}`),
		"EncryptionAtRestOptions":     json.RawMessage(`{"Enabled":false}`),
		"NodeToNodeEncryptionOptions": json.RawMessage(`{"Enabled":false}`),
	}
}

// fillDefaultOptionBlocks adds each always-present AWS option block to raw when
// the caller did not supply it, so DescribeDomain reflects the same blocks real
// AWS always returns. A caller-supplied block is never overwritten.
func fillDefaultOptionBlocks(raw map[string]json.RawMessage) map[string]json.RawMessage {
	if raw == nil {
		raw = map[string]json.RawMessage{}
	}

	for k, v := range defaultOptionBlocks() {
		if _, ok := raw[k]; !ok {
			raw[k] = append(json.RawMessage(nil), v...)
		}
	}

	return raw
}

// vpcInput is the subset of a request's VPCOptions the emulator reads to derive
// AWS-computed VPC placement.
type vpcInput struct {
	SubnetIDs []string `json:"SubnetIds"`
}

// deriveVPC inspects the caller-supplied VPCOptions block. When it carries
// subnets, the domain is VPC-access: deriveVPC returns the Endpoints map
// (a single "vpc" host), the VPCOptions block enriched with a derived VPCId and
// AvailabilityZones (as real AWS returns in VPCDerivedInfo), and ok=true. It
// returns ok=false for a public domain (no VPCOptions, or none with subnets).
func (m *Mock) deriveVPC(
	raw map[string]json.RawMessage, domainName string,
) (endpoints map[string]string, enriched json.RawMessage, ok bool) {
	rawVPC, present := raw["VPCOptions"]
	if !present {
		return nil, nil, false
	}

	var block map[string]json.RawMessage
	if err := json.Unmarshal(rawVPC, &block); err != nil {
		return nil, nil, false
	}

	var in vpcInput
	if err := json.Unmarshal(rawVPC, &in); err != nil || len(in.SubnetIDs) == 0 {
		return nil, nil, false
	}

	block["VPCId"] = marshalJSON(deterministicVPCID(in.SubnetIDs))
	block["AvailabilityZones"] = marshalJSON(azsForSubnets(m.opts.Region, in.SubnetIDs))

	enriched, err := json.Marshal(block)
	if err != nil {
		return nil, nil, false
	}

	return map[string]string{"vpc": m.vpcEndpointHost(domainName)}, enriched, true
}

// vpcEndpointHost builds the private VPC endpoint host for a VPC-access domain.
func (m *Mock) vpcEndpointHost(name string) string {
	return "vpc-" + name + "-" + idgen.GenerateID("") + "." + m.opts.Region + ".es.amazonaws.com"
}

// deterministicVPCID synthesizes a stable vpc-xxxx id from the domain's subnets,
// since the emulator has no EC2 backend to resolve the real owning VPC.
func deterministicVPCID(subnets []string) string {
	sorted := append([]string(nil), subnets...)
	sort.Strings(sorted)

	h := fnv.New32a()
	for _, s := range sorted {
		_, _ = h.Write([]byte(s))
	}

	return fmt.Sprintf("vpc-%08x", h.Sum32())
}

// azsForSubnets derives the distinct availability zones the subnets span,
// cycling deterministically through the region's a/b/c zones.
func azsForSubnets(region string, subnets []string) []string {
	zones := []string{"a", "b", "c"}
	seen := map[string]bool{}

	out := make([]string, 0, len(subnets))

	for i := range subnets {
		az := region + zones[i%len(zones)]
		if !seen[az] {
			seen[az] = true

			out = append(out, az)
		}
	}

	return out
}

// marshalJSON marshals v to a json.RawMessage, falling back to null on error.
func marshalJSON(v any) json.RawMessage {
	b, err := json.Marshal(v)
	if err != nil {
		return json.RawMessage("null")
	}

	return b
}

// DescribeDomain returns a deep copy of the stored domain status.
func (m *Mock) DescribeDomain(_ context.Context, name string) (*driver.DomainStatus, error) {
	dd, err := m.getDomain(name)
	if err != nil {
		return nil, err
	}

	dd.mu.RLock()
	defer dd.mu.RUnlock()

	out := observedStatus(dd, m.now())

	return &out, nil
}

// DescribeDomains returns deep copies of the named domains, skipping any that
// do not exist (matching real DescribeDomains, which returns only found ones).
func (m *Mock) DescribeDomains(_ context.Context, names []string) ([]driver.DomainStatus, error) {
	out := make([]driver.DomainStatus, 0, len(names))

	for _, name := range names {
		dd, ok := m.lookup(name)
		if !ok {
			continue
		}

		dd.mu.RLock()
		out = append(out, observedStatus(dd, m.now()))
		dd.mu.RUnlock()
	}

	return out, nil
}

// DescribeDomainConfig returns a deep copy of the stored domain config.
func (m *Mock) DescribeDomainConfig(_ context.Context, name string) (*driver.DomainConfig, error) {
	dd, err := m.getDomain(name)
	if err != nil {
		return nil, err
	}

	dd.mu.RLock()
	defer dd.mu.RUnlock()

	out := snapshotConfig(dd.config)

	return &out, nil
}

// UpdateDomainConfig patches the modeled config fields and reflects them in the
// domain status. A dry run validates without persisting. The returned bool
// reports whether the change was persisted (false for dry runs).
func (m *Mock) UpdateDomainConfig(_ context.Context, in driver.UpdateDomainConfigInput) (*driver.DomainConfig, bool, error) {
	dd, err := m.getDomain(in.DomainName)
	if err != nil {
		return nil, false, err
	}

	dd.mu.Lock()
	defer dd.mu.Unlock()

	if err := changeableLocked(dd); err != nil {
		return nil, false, err
	}

	next := snapshotConfig(dd.config)
	applyConfigPatch(&next, in)
	next.UpdatedAt = m.now()

	if in.DryRun {
		return &next, false, nil
	}

	dd.config = snapshotConfig(next)
	reflectConfigOnStatus(&dd.status, &dd.config)

	out := snapshotConfig(dd.config)

	return &out, true, nil
}

// applyConfigPatch applies only the non-nil/present fields of an update to
// cfg, preserving everything the request omitted. ClusterConfig is merged
// field by field; AdvancedOptions is merged key by key; RawOptions blocks
// (EBSOptions, VPCOptions, CognitoOptions, LogPublishingOptions,
// EncryptionAtRestOptions, NodeToNodeEncryptionOptions, SnapshotOptions,
// DomainEndpointOptions, AdvancedSecurityOptions, AutoTuneOptions, ...) are
// deep-merged so setting one nested field never drops sibling fields real AWS
// would have kept.
func applyConfigPatch(cfg *driver.DomainConfig, in driver.UpdateDomainConfigInput) {
	applyClusterConfigPatch(&cfg.ClusterConfig, in.ClusterConfig)

	if in.AccessPolicies != nil {
		cfg.AccessPolicies = *in.AccessPolicies
	}

	if in.IPAddressType != nil {
		cfg.IPAddressType = *in.IPAddressType
	}

	for k, v := range in.AdvancedOptions {
		if cfg.AdvancedOptions == nil {
			cfg.AdvancedOptions = map[string]string{}
		}

		cfg.AdvancedOptions[k] = v
	}

	for k, v := range in.RawOptions {
		if cfg.RawOptions == nil {
			cfg.RawOptions = map[string]json.RawMessage{}
		}

		cfg.RawOptions[k] = mergeRawJSON(cfg.RawOptions[k], v)
	}
}

// applyClusterConfigPatch applies only the non-nil fields of patch to cfg,
// leaving every omitted field at its prior stored value.
func applyClusterConfigPatch(cfg *driver.ClusterConfig, patch *driver.ClusterConfigPatch) {
	if patch == nil {
		return
	}

	applyInstancePatch(cfg, patch)
	applyWarmPatch(cfg, patch)
}

// applyInstancePatch merges the instance/dedicated-master fields of patch.
func applyInstancePatch(cfg *driver.ClusterConfig, patch *driver.ClusterConfigPatch) {
	if patch.InstanceType != nil {
		cfg.InstanceType = *patch.InstanceType
	}

	if patch.InstanceCount != nil {
		cfg.InstanceCount = *patch.InstanceCount
	}

	if patch.DedicatedMasterEnabled != nil {
		cfg.DedicatedMasterEnabled = *patch.DedicatedMasterEnabled
	}

	if patch.DedicatedMasterType != nil {
		cfg.DedicatedMasterType = *patch.DedicatedMasterType
	}

	if patch.DedicatedMasterCount != nil {
		cfg.DedicatedMasterCount = *patch.DedicatedMasterCount
	}
}

// applyWarmPatch merges the zone-awareness/warm-node fields of patch.
func applyWarmPatch(cfg *driver.ClusterConfig, patch *driver.ClusterConfigPatch) {
	if patch.ZoneAwarenessEnabled != nil {
		cfg.ZoneAwarenessEnabled = *patch.ZoneAwarenessEnabled
	}

	if patch.WarmEnabled != nil {
		cfg.WarmEnabled = *patch.WarmEnabled
	}

	if patch.WarmType != nil {
		cfg.WarmType = *patch.WarmType
	}

	if patch.WarmCount != nil {
		cfg.WarmCount = *patch.WarmCount
	}
}

// mergeRawJSON merges incoming onto existing, recursively, when both decode
// as JSON objects: keys present in incoming overwrite existing's, keys
// omitted from incoming keep existing's value. When either side is not a
// JSON object (a scalar, array, or absent block) incoming replaces existing
// wholesale, matching AWS's behavior for list-typed fields (e.g. a fully
// replaced SubnetIds/MaintenanceSchedules array).
func mergeRawJSON(existing, incoming json.RawMessage) json.RawMessage {
	var incomingObj map[string]json.RawMessage
	if err := json.Unmarshal(incoming, &incomingObj); err != nil || incomingObj == nil {
		return append(json.RawMessage(nil), incoming...)
	}

	var existingObj map[string]json.RawMessage
	if err := json.Unmarshal(existing, &existingObj); err != nil || existingObj == nil {
		existingObj = map[string]json.RawMessage{}
	}

	merged := make(map[string]json.RawMessage, len(existingObj))
	for k, v := range existingObj {
		merged[k] = v
	}

	for k, v := range incomingObj {
		merged[k] = mergeRawJSON(existingObj[k], v)
	}

	out, err := json.Marshal(merged)
	if err != nil {
		return append(json.RawMessage(nil), incoming...)
	}

	return out
}

// reflectConfigOnStatus copies the modeled config fields onto the domain status.
func reflectConfigOnStatus(s *driver.DomainStatus, cfg *driver.DomainConfig) {
	s.ClusterConfig = copyClusterConfig(cfg.ClusterConfig)
	s.AccessPolicies = cfg.AccessPolicies
	s.IPAddressType = cfg.IPAddressType
	s.AdvancedOptions = copyTags(cfg.AdvancedOptions)
	s.RawOptions = copyRaw(cfg.RawOptions)
}

// DeleteDomain deletes a domain with its indexes and everything that refers to
// it, and returns its Deleting status. Under AsyncSettle the domain stays
// visible in that state until its delete window ends; deleting it again then
// changes nothing.
func (m *Mock) DeleteDomain(_ context.Context, name string) (*driver.DomainStatus, error) {
	dd, err := m.getDomain(name)
	if err != nil {
		return nil, err
	}

	now := m.now()

	dd.mu.Lock()

	if !dd.status.Deleted {
		dd.status.Deleted = true
		dd.status.Processing = true
		dd.status.DomainProcessingStatus = driver.ProcessingDeleting
		dd.deleteAt = m.settleUntil(domainDeleteSettle)
	}

	final := observedStatus(dd, now)
	dd.mu.Unlock()

	m.reapIfGone(name, dd, now)

	return &final, nil
}

// releaseDomainAssociations drops every package association for a deleted domain.
func (m *Mock) releaseDomainAssociations(domainName string) {
	for _, key := range m.pkgAssoc.Keys() {
		if a, ok := m.pkgAssoc.Get(key); ok && a.DomainName == domainName {
			m.pkgAssoc.Delete(key)
		}
	}
}

// cascadeDeleteDomainRefs removes the resources orphaned by a deleted domain so
// they stop listing: its VPC endpoints (by domain ARN) and any cross-cluster
// inbound/outbound connections in which the domain is either the local or the
// remote endpoint (a connection references a domain on both sides).
func (m *Mock) cascadeDeleteDomainRefs(domainName string) {
	arn := m.domainARN(domainName)

	for _, id := range m.vpcEnds.Keys() {
		if ep, ok := m.vpcEnds.Get(id); ok && ep.DomainARN == arn {
			m.vpcEnds.Delete(id)
		}
	}

	for _, id := range m.outbound.Keys() {
		if c, ok := m.outbound.Get(id); ok && referencesDomain(c.LocalDomainName, c.RemoteDomainName, domainName) {
			m.outbound.Delete(id)
		}
	}

	for _, id := range m.inbound.Keys() {
		if c, ok := m.inbound.Get(id); ok && referencesDomain(c.LocalDomainName, c.RemoteDomainName, domainName) {
			m.inbound.Delete(id)
		}
	}
}

// referencesDomain reports whether a connection's local or remote endpoint is
// the named domain.
func referencesDomain(local, remote, domainName string) bool {
	return local == domainName || remote == domainName
}

// ListDomainNames lists all domain names, optionally filtered by engine type
// (OpenSearch vs Elasticsearch), sorted for deterministic output.
func (m *Mock) ListDomainNames(_ context.Context, engineType string) ([]driver.DomainInfo, error) {
	names := m.domains.Keys()
	sort.Strings(names)

	out := make([]driver.DomainInfo, 0, len(names))

	for _, name := range names {
		dd, ok := m.lookup(name)
		if !ok {
			continue
		}

		dd.mu.RLock()
		et := engineTypeOf(dd.status.EngineVersion)
		dd.mu.RUnlock()

		if engineType != "" && engineType != et {
			continue
		}

		out = append(out, driver.DomainInfo{DomainName: name, EngineType: et})
	}

	return out, nil
}

// Engine type names.
const (
	engineElasticsearch = "Elasticsearch"
	engineOpenSearch    = "OpenSearch"
)

// engineTypeOf derives the engine type from a version string.
func engineTypeOf(engineVersion string) string {
	if strings.HasPrefix(engineVersion, engineElasticsearch) {
		return engineElasticsearch
	}

	return engineOpenSearch
}

// DescribeDomainChangeProgress returns a synthesized completed change record.
func (m *Mock) DescribeDomainChangeProgress(_ context.Context, name, changeID string) (map[string]json.RawMessage, error) {
	if _, err := m.getDomain(name); err != nil {
		return nil, err
	}

	id := changeID
	if id == "" {
		id = idgen.GenerateID("change-")
	}

	return map[string]json.RawMessage{
		"ChangeId":             rawString(id),
		"StartTime":            rawFloat(float64(m.now().Unix())),
		"Status":               rawString("COMPLETED"),
		"TotalNumberOfStages":  rawInt(1),
		"ChangeProgressStages": json.RawMessage("[]"),
		"CompletedProperties":  json.RawMessage("[]"),
		"PendingProperties":    json.RawMessage("[]"),
	}, nil
}

// DescribeDomainHealth reports the health of the domain's cluster. A domain
// that is still being created has none yet.
func (m *Mock) DescribeDomainHealth(_ context.Context, name string) (map[string]json.RawMessage, error) {
	dd, err := m.getDomain(name)
	if err != nil {
		return nil, err
	}

	dd.mu.RLock()
	cfg := dd.status.ClusterConfig
	processing := dd.status.Processing
	creating := domainStateAt(dd, m.now()) == driver.ProcessingCreating
	profile := m.profileLocked(dd)
	dd.cluster.SetProfile(profile)
	dd.mu.RUnlock()

	const multiAZ = 2

	zones := 1
	if cfg.ZoneAwarenessEnabled {
		zones = multiAZ
	}

	out := map[string]json.RawMessage{
		"DataNodeCount":                rawCount(profile.DataNodes),
		"DedicatedMaster":              marshalJSON(cfg.DedicatedMasterEnabled),
		"MasterEligibleNodeCount":      rawCount(masterEligible(profile)),
		"WarmNodeCount":                rawCount(warmNodes(&cfg)),
		"AvailabilityZoneCount":        rawCount(zones),
		"ActiveAvailabilityZoneCount":  rawCount(zones),
		"StandByAvailabilityZoneCount": rawString("0"),
	}

	if creating {
		out["DomainState"] = rawString("Processing")
		out["ClusterHealth"] = rawString("NotAvailable")
		out["MasterNode"] = rawString("UnAvailable")
		out["TotalShards"] = rawString("NotAvailable")
		out["TotalUnAssignedShards"] = rawString("NotAvailable")

		return out, nil
	}

	// Not under dd.mu: this waits for a running write.
	h, err := dd.cluster.Health("")
	if err != nil {
		return nil, err
	}

	out["DomainState"] = rawString("Active")
	if processing {
		out["DomainState"] = rawString("Processing")
	}

	out["ClusterHealth"] = rawString(clusterHealthName(h.Status))
	out["MasterNode"] = rawString("Available")
	out["TotalShards"] = rawCount(h.ActiveShards + h.UnassignedShards)
	out["TotalUnAssignedShards"] = rawCount(h.UnassignedShards)

	return out, nil
}

// clusterHealthName is the DomainHealth form of a cluster status.
func clusterHealthName(status string) string {
	if status == healthYellow {
		return "Yellow"
	}

	return "Green"
}

// DescribeDomainNodes returns a synthesized single-node topology.
func (m *Mock) DescribeDomainNodes(_ context.Context, name string) ([]map[string]json.RawMessage, error) {
	dd, err := m.getDomain(name)
	if err != nil {
		return nil, err
	}

	dd.mu.RLock()
	instanceType := dd.status.ClusterConfig.InstanceType
	dd.mu.RUnlock()

	if instanceType == "" {
		instanceType = defaultInstanceType
	}

	return []map[string]json.RawMessage{{
		"NodeId":           rawString(idgen.GenerateID("node-")),
		"NodeType":         rawString("Data"),
		"AvailabilityZone": rawString(m.opts.Region + "a"),
		"InstanceType":     rawString(instanceType),
		"NodeStatus":       rawString("Active"),
		"StorageType":      rawString("EBS"),
	}}, nil
}

// DescribeDomainAutoTunes returns an empty synthesized auto-tune list.
func (m *Mock) DescribeDomainAutoTunes(
	_ context.Context, name string, _ driver.Page,
) (autoTunes []map[string]json.RawMessage, next string, err error) {
	if _, err := m.getDomain(name); err != nil {
		return nil, "", err
	}

	return []map[string]json.RawMessage{}, "", nil
}

// DescribeDryRunProgress returns a synthesized succeeded dry-run.
func (m *Mock) DescribeDryRunProgress(_ context.Context, name string) (map[string]json.RawMessage, error) {
	if _, err := m.getDomain(name); err != nil {
		return nil, err
	}

	ts := m.now().Format("2006-01-02T15:04:05Z")

	status, err := json.Marshal(map[string]any{
		"DryRunId":     idgen.GenerateID("dryrun-"),
		"DryRunStatus": "succeeded",
		"CreationDate": ts,
		"UpdateDate":   ts,
	})
	if err != nil {
		return nil, err
	}

	return map[string]json.RawMessage{
		"DryRunProgressStatus": json.RawMessage(status),
	}, nil
}

// CancelDomainConfigChange returns an empty synthesized canceled-changes list.
func (m *Mock) CancelDomainConfigChange(_ context.Context, name string, _ bool) ([]map[string]json.RawMessage, error) {
	if _, err := m.getDomain(name); err != nil {
		return nil, err
	}

	return []map[string]json.RawMessage{}, nil
}
