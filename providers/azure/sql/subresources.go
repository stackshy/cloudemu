package sql

import (
	"bytes"
	"context"
	"net"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/idgen"
	"github.com/stackshy/cloudemu/v2/internal/lifecycle"
	"github.com/stackshy/cloudemu/v2/internal/memstore"
	mondriver "github.com/stackshy/cloudemu/v2/services/monitoring/driver"
	rdsdriver "github.com/stackshy/cloudemu/v2/services/relationaldb/driver"
)

// validIPv4 reports whether s parses as an IPv4 address. Azure SQL firewall
// rules require IPv4 start/end addresses.
func validIPv4(s string) bool {
	ip := net.ParseIP(s)
	return ip != nil && ip.To4() != nil
}

// ipv4LessOrEqual reports whether start <= end by unsigned 32-bit value. Both
// must already be valid IPv4 (checked by validIPv4).
func ipv4LessOrEqual(start, end string) bool {
	return bytes.Compare(net.ParseIP(start).To4(), net.ParseIP(end).To4()) <= 0
}

// Azure SQL exposes firewall rules, virtual-network rules, elastic pools,
// failover groups and an Azure AD administrator as server child resources.
// These are optional relationaldb driver capabilities discovered by the ARM
// handler via type assertion.
var (
	_ rdsdriver.FirewallRules  = (*Mock)(nil)
	_ rdsdriver.VNetRules      = (*Mock)(nil)
	_ rdsdriver.ElasticPools   = (*Mock)(nil)
	_ rdsdriver.FailoverGroups = (*Mock)(nil)
	_ rdsdriver.AADAdmins      = (*Mock)(nil)
)

const (
	aadAdminName  = "ActiveDirectory"
	rolePrimary   = "Primary"
	roleSecondary = "Secondary"
)

func subKey(server, name string) string { return server + "/" + name }

// requireElasticPool returns NotFound when a non-empty elastic-pool reference
// doesn't resolve to an existing pool on the server. Empty id is a no-op (a
// standalone database). Callers hold the write lock.
func (m *Mock) requireElasticPool(server, poolID string) error {
	if poolID == "" {
		return nil
	}

	name := rdsdriver.ElasticPoolName(poolID)
	if _, ok := m.elasticPools.Get(subKey(server, name)); !ok {
		return cerrors.Newf(cerrors.NotFound, "elastic pool %q not found on server %q", name, server)
	}

	return nil
}

func (m *Mock) childARN(server, subType, name string) string {
	return idgen.AzureID(m.opts.Region, m.opts.Region, armProvider, "servers/"+server+"/"+subType, name)
}

func (m *Mock) requireServer(server string) error {
	if _, ok := m.clusters.Get(server); !ok {
		return cerrors.Newf(cerrors.NotFound, "Azure SQL server %q not found", server)
	}

	return nil
}

func cloneStrings(s []string) []string {
	if len(s) == 0 {
		return nil
	}

	return append([]string(nil), s...)
}

// ---- Firewall rules ----

// CreateFirewallRule creates or replaces a server firewall rule.
func (m *Mock) CreateFirewallRule(
	ctx context.Context, cfg rdsdriver.FirewallRuleConfig,
) (*rdsdriver.FirewallRule, error) {
	if err := m.otherSubscription(ctx, cfg.Server); err != nil {
		return nil, err
	}

	if cfg.Name == "" {
		return nil, cerrors.New(cerrors.InvalidArgument, "firewall rule name is required")
	}

	if !validIPv4(cfg.StartIPAddress) || !validIPv4(cfg.EndIPAddress) {
		return nil, cerrors.New(cerrors.InvalidArgument, "startIpAddress and endIpAddress must be valid IPv4 addresses")
	}

	if !ipv4LessOrEqual(cfg.StartIPAddress, cfg.EndIPAddress) {
		return nil, cerrors.New(cerrors.InvalidArgument, "startIpAddress must be less than or equal to endIpAddress")
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	if err := m.requireServer(cfg.Server); err != nil {
		return nil, err
	}

	rule := rdsdriver.FirewallRule{
		Server:         cfg.Server,
		Name:           cfg.Name,
		StartIPAddress: cfg.StartIPAddress,
		EndIPAddress:   cfg.EndIPAddress,
		ARN:            m.childARN(cfg.Server, "firewallRules", cfg.Name),
	}

	m.firewallRules.Set(subKey(cfg.Server, cfg.Name), rule)

	out := rule

	return &out, nil
}

// GetFirewallRule returns a single firewall rule.
func (m *Mock) GetFirewallRule(ctx context.Context, server, name string) (*rdsdriver.FirewallRule, error) {
	if err := m.otherSubscription(ctx, server); err != nil {
		return nil, err
	}

	m.mu.RLock()
	defer m.mu.RUnlock()

	rule, ok := m.firewallRules.Get(subKey(server, name))
	if !ok {
		return nil, cerrors.Newf(cerrors.NotFound, "firewall rule %q not found", name)
	}

	out := rule

	return &out, nil
}

// ListFirewallRules returns all firewall rules on a server.
func (m *Mock) ListFirewallRules(ctx context.Context, server string) ([]rdsdriver.FirewallRule, error) {
	return childrenOf(ctx, m, m.firewallRules, server, func(v *rdsdriver.FirewallRule) string { return v.Server })
}

// DeleteFirewallRule removes a firewall rule.
//
//nolint:dupl // parallel delete over a different child type and store
func (m *Mock) DeleteFirewallRule(ctx context.Context, server, name string) (err error) {
	if gate := m.otherSubscription(ctx, server); gate != nil {
		return gate
	}

	at := m.serverScope(server)
	defer m.Extensions().Deleted(ctx, &err, at.Subscription, at.ResourceGroup, "Microsoft.Sql/servers/firewallRules", server, name)

	m.mu.Lock()
	defer m.mu.Unlock()

	if !m.firewallRules.Delete(subKey(server, name)) {
		return cerrors.Newf(cerrors.NotFound, "firewall rule %q not found", name)
	}

	return nil
}

// ---- Virtual network rules ----

// CreateVNetRule creates or replaces a virtual-network rule.
func (m *Mock) CreateVNetRule(ctx context.Context, cfg rdsdriver.VNetRuleConfig) (*rdsdriver.VNetRule, error) {
	if err := m.otherSubscription(ctx, cfg.Server); err != nil {
		return nil, err
	}

	if cfg.Name == "" {
		return nil, cerrors.New(cerrors.InvalidArgument, "vnet rule name is required")
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	if err := m.requireServer(cfg.Server); err != nil {
		return nil, err
	}

	rule := rdsdriver.VNetRule{
		Server:                cfg.Server,
		Name:                  cfg.Name,
		SubnetID:              cfg.SubnetID,
		IgnoreMissingEndpoint: cfg.IgnoreMissingEndpoint,
		State:                 "Ready",
		ARN:                   m.childARN(cfg.Server, "virtualNetworkRules", cfg.Name),
	}

	m.vnetRules.Set(subKey(cfg.Server, cfg.Name), rule)

	out := rule

	return &out, nil
}

// GetVNetRule returns a single virtual-network rule.
func (m *Mock) GetVNetRule(ctx context.Context, server, name string) (*rdsdriver.VNetRule, error) {
	if err := m.otherSubscription(ctx, server); err != nil {
		return nil, err
	}

	m.mu.RLock()
	defer m.mu.RUnlock()

	rule, ok := m.vnetRules.Get(subKey(server, name))
	if !ok {
		return nil, cerrors.Newf(cerrors.NotFound, "vnet rule %q not found", name)
	}

	out := rule

	return &out, nil
}

// ListVNetRules returns all virtual-network rules on a server.
func (m *Mock) ListVNetRules(ctx context.Context, server string) ([]rdsdriver.VNetRule, error) {
	return childrenOf(ctx, m, m.vnetRules, server, func(v *rdsdriver.VNetRule) string { return v.Server })
}

// DeleteVNetRule removes a virtual-network rule.
//
//nolint:dupl // parallel delete over a different child type and store
func (m *Mock) DeleteVNetRule(ctx context.Context, server, name string) (err error) {
	if gate := m.otherSubscription(ctx, server); gate != nil {
		return gate
	}

	at := m.serverScope(server)
	defer m.Extensions().Deleted(ctx, &err, at.Subscription, at.ResourceGroup, "Microsoft.Sql/servers/virtualNetworkRules", server, name)

	m.mu.Lock()
	defer m.mu.Unlock()

	if !m.vnetRules.Delete(subKey(server, name)) {
		return cerrors.Newf(cerrors.NotFound, "vnet rule %q not found", name)
	}

	return nil
}

// ---- Elastic pools ----

// Azure SQL elastic pool sizing synthesized when a create omits it, so a read
// round-trips like real Azure SQL and `az sql elastic-pool create`/`show` do not
// crash on a missing maxSizeBytes or perDatabaseSettings. The REST reference
// shows 5242880000 in the General Purpose sample; the documentation states no
// separate default for it. Per-database capacity follows the pool SKU, and the
// minimum is 0, which Azure documents as both valid and the default.
const (
	samplePoolMaxSizeBytes = int64(5242880000)
	defaultPoolMaxCapacity = 1.0
	basicPoolMaxCapacity   = 5.0
)

// withElasticPoolDefaults fills the pool sizing a create left unset with the
// values real Azure answers with, so a pool made without maxSizeBytes still
// reports a size and a per-database capacity range. Mutating cfg in place keeps
// CreateElasticPool's branch count low.
func withElasticPoolDefaults(cfg *rdsdriver.ElasticPoolConfig) {
	if cfg.MaxSizeBytes == 0 {
		cfg.MaxSizeBytes = samplePoolMaxSizeBytes
	}

	// minCapacity is left alone: 0 is the documented default and a value the
	// caller may have asked for.
	if cfg.MaxCapacity != 0 {
		return
	}

	cfg.MaxCapacity = defaultPoolMaxCapacity

	if cfg.SKUCapacity > 0 {
		cfg.MaxCapacity = float64(cfg.SKUCapacity)

		if isBasicPool(cfg) && cfg.MaxCapacity > basicPoolMaxCapacity {
			cfg.MaxCapacity = basicPoolMaxCapacity
		}
	}

	if cfg.MaxCapacity < cfg.MinCapacity {
		// A per-database maximum below the pool's own minimum is not a state
		// Azure accepts: keep the range consistent instead.
		cfg.MaxCapacity = cfg.MinCapacity
	}
}

// isBasicPool reports whether the pool's SKU is the Basic tier, whose
// per-database maximum stops at 5.
func isBasicPool(cfg *rdsdriver.ElasticPoolConfig) bool {
	return cfg.SKUTier == "Basic" || cfg.SKUName == "Basic"
}

// CreateElasticPool creates or replaces an elastic pool.
//
//nolint:gocritic // cfg matches the ElasticPools capability interface signature.
func (m *Mock) CreateElasticPool(ctx context.Context, cfg rdsdriver.ElasticPoolConfig) (*rdsdriver.ElasticPool, error) {
	if err := m.otherSubscription(ctx, cfg.Server); err != nil {
		return nil, err
	}

	if cfg.Name == "" {
		return nil, cerrors.New(cerrors.InvalidArgument, "elastic pool name is required")
	}

	withElasticPoolDefaults(&cfg)

	m.mu.Lock()
	defer m.mu.Unlock()

	if err := m.requireServer(cfg.Server); err != nil {
		return nil, err
	}

	location := cfg.Location
	if location == "" {
		location = m.opts.Region
	}

	pool := rdsdriver.ElasticPool{
		Server:       cfg.Server,
		Name:         cfg.Name,
		Location:     location,
		SKUName:      cfg.SKUName,
		SKUTier:      cfg.SKUTier,
		SKUCapacity:  cfg.SKUCapacity,
		MaxSizeBytes: cfg.MaxSizeBytes,
		MinCapacity:  cfg.MinCapacity,
		MaxCapacity:  cfg.MaxCapacity,
		State:        "Ready",
		ARN:          m.childARN(cfg.Server, "elasticPools", cfg.Name),
	}

	m.elasticPools.Set(subKey(cfg.Server, cfg.Name), pool)

	m.emitElasticPoolMetrics(ctx, cfg.Server, cfg.Name)

	out := pool

	return &out, nil
}

// emitElasticPoolMetrics pushes a representative datapoint set on the
// Microsoft.Sql/servers/elasticpools namespace, matching the pool-scoped
// metrics real Azure Monitor surfaces.
func (m *Mock) emitElasticPoolMetrics(ctx context.Context, server, name string) {
	if m.monitoring == nil {
		return
	}

	const ns = "Microsoft.Sql/servers/elasticpools"

	now := m.opts.Clock.Now()
	dims := map[string]string{"resourceId": m.childARN(server, "elasticPools", name)}

	data := []mondriver.MetricDatum{
		{Namespace: ns, MetricName: "cpu_percent", Value: 25, Unit: "Percent", Dimensions: dims, Timestamp: now},
		{Namespace: ns, MetricName: "storage_percent", Value: 25, Unit: "Percent", Dimensions: dims, Timestamp: now},
		{Namespace: ns, MetricName: "workers_percent", Value: 10, Unit: "Percent", Dimensions: dims, Timestamp: now},
	}

	lifecycle.Defer(ctx, func(ctx context.Context) { _ = m.monitoring.PutMetricData(ctx, data) })
}

// GetElasticPool returns a single elastic pool.
func (m *Mock) GetElasticPool(ctx context.Context, server, name string) (*rdsdriver.ElasticPool, error) {
	if err := m.otherSubscription(ctx, server); err != nil {
		return nil, err
	}

	m.mu.RLock()
	defer m.mu.RUnlock()

	pool, ok := m.elasticPools.Get(subKey(server, name))
	if !ok {
		return nil, cerrors.Newf(cerrors.NotFound, "elastic pool %q not found", name)
	}

	out := pool

	return &out, nil
}

// ListElasticPools returns all elastic pools on a server.
func (m *Mock) ListElasticPools(ctx context.Context, server string) ([]rdsdriver.ElasticPool, error) {
	return childrenOf(ctx, m, m.elasticPools, server, func(v *rdsdriver.ElasticPool) string { return v.Server })
}

// DeleteElasticPool removes an elastic pool. Like real Azure it refuses to
// delete a non-empty pool (real Azure answers 400 ElasticPoolNotEmpty:
// learn.microsoft.com/rest/api/sql/elastic-pools/delete: "Request to delete
// an elastic pool that is not empty"; this codebase maps FailedPrecondition to
// 409 for every driver, so the mock follows that convention here too).
// Membership is checked against both the Databases capability (the store the
// ARM wire server actually populates for Microsoft.Sql/servers/databases) and
// the legacy Instance store (the RDS-shaped portable API), so a pool created
// and populated purely over the wire is protected the same as one populated
// via the portable API.
func (m *Mock) DeleteElasticPool(ctx context.Context, server, name string) (err error) {
	if gate := m.otherSubscription(ctx, server); gate != nil {
		return gate
	}

	at := m.serverScope(server)
	defer m.Extensions().Deleted(ctx, &err, at.Subscription, at.ResourceGroup, "Microsoft.Sql/servers/elasticPools", server, name)

	m.mu.Lock()
	defer m.mu.Unlock()

	if _, ok := m.elasticPools.Get(subKey(server, name)); !ok {
		return cerrors.Newf(cerrors.NotFound, "elastic pool %q not found", name)
	}

	if m.elasticPoolHasMembers(server, name) {
		return cerrors.Newf(cerrors.FailedPrecondition,
			"elastic pool %q cannot be deleted while it contains databases", name)
	}

	m.elasticPools.Delete(subKey(server, name))

	return nil
}

// elasticPoolHasMembers reports whether any database or instance on server
// still references the named elastic pool. Callers hold m.mu.
func (m *Mock) elasticPoolHasMembers(server, name string) bool {
	suffix := "/elasticPools/" + name

	inPool := func(poolID string) bool {
		return poolID == name || strings.HasSuffix(poolID, suffix)
	}

	dbs := m.databases.SortedValues()
	for i := range dbs {
		if dbs[i].Server == server && inPool(dbs[i].ElasticPoolID) {
			return true
		}
	}

	insts := m.instances.SortedValues()
	for i := range insts {
		if insts[i].ClusterID == server && inPool(insts[i].ElasticPoolID) {
			return true
		}
	}

	return false
}

// UpdateElasticPool applies the non-zero fields of cfg to an existing pool
// (PATCH merge semantics), leaving unspecified fields untouched.
//
//nolint:gocritic // cfg matches the ElasticPools capability interface signature.
func (m *Mock) UpdateElasticPool(ctx context.Context, cfg rdsdriver.ElasticPoolConfig) (*rdsdriver.ElasticPool, error) {
	if err := m.otherSubscription(ctx, cfg.Server); err != nil {
		return nil, err
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	key := subKey(cfg.Server, cfg.Name)

	pool, ok := m.elasticPools.Get(key)
	if !ok {
		return nil, cerrors.Newf(cerrors.NotFound, "elastic pool %q not found", cfg.Name)
	}

	if cfg.Location != "" {
		pool.Location = cfg.Location
	}

	if cfg.SKUName != "" {
		pool.SKUName = cfg.SKUName
	}

	if cfg.SKUTier != "" {
		pool.SKUTier = cfg.SKUTier
	}

	if cfg.SKUCapacity != 0 {
		pool.SKUCapacity = cfg.SKUCapacity
	}

	if cfg.MaxSizeBytes != 0 {
		pool.MaxSizeBytes = cfg.MaxSizeBytes
	}

	if cfg.MinCapacity != 0 {
		pool.MinCapacity = cfg.MinCapacity
	}

	if cfg.MaxCapacity != 0 {
		pool.MaxCapacity = cfg.MaxCapacity
	}

	m.elasticPools.Set(key, pool)

	out := pool

	return &out, nil
}

// ---- Failover groups ----

// CreateFailoverGroup creates or replaces a failover group with the local
// server as primary.
//
//nolint:gocritic // cfg matches the FailoverGroups capability interface signature.
func (m *Mock) CreateFailoverGroup(
	ctx context.Context, cfg rdsdriver.FailoverGroupConfig,
) (*rdsdriver.FailoverGroup, error) {
	if err := m.otherSubscription(ctx, cfg.Server); err != nil {
		return nil, err
	}

	if cfg.Name == "" {
		return nil, cerrors.New(cerrors.InvalidArgument, "failover group name is required")
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	if err := m.requireServer(cfg.Server); err != nil {
		return nil, err
	}

	fg := rdsdriver.FailoverGroup{
		Server:             cfg.Server,
		Name:               cfg.Name,
		FailoverPolicy:     cfg.FailoverPolicy,
		GracePeriodMinutes: cfg.GracePeriodMinutes,
		PartnerServers:     cloneStrings(cfg.PartnerServers),
		Databases:          cloneStrings(cfg.Databases),
		ReplicationRole:    rolePrimary,
		ARN:                m.childARN(cfg.Server, "failoverGroups", cfg.Name),
	}

	m.failoverGroups.Set(subKey(cfg.Server, cfg.Name), fg)

	return copyFailoverGroup(fg), nil
}

// GetFailoverGroup returns a single failover group.
func (m *Mock) GetFailoverGroup(ctx context.Context, server, name string) (*rdsdriver.FailoverGroup, error) {
	if err := m.otherSubscription(ctx, server); err != nil {
		return nil, err
	}

	m.mu.RLock()
	defer m.mu.RUnlock()

	fg, ok := m.failoverGroups.Get(subKey(server, name))
	if !ok {
		return nil, cerrors.Newf(cerrors.NotFound, "failover group %q not found", name)
	}

	return copyFailoverGroup(fg), nil
}

// ListFailoverGroups returns all failover groups on a server.
func (m *Mock) ListFailoverGroups(ctx context.Context, server string) ([]rdsdriver.FailoverGroup, error) {
	if err := m.otherSubscription(ctx, server); err != nil {
		return nil, err
	}

	m.mu.RLock()
	defer m.mu.RUnlock()

	if err := m.requireServer(server); err != nil {
		return nil, err
	}

	out := []rdsdriver.FailoverGroup{}

	fgs := m.failoverGroups.SortedValues()
	for i := range fgs {
		if fgs[i].Server == server {
			out = append(out, *copyFailoverGroup(fgs[i]))
		}
	}

	return out, nil
}

// DeleteFailoverGroup removes a failover group.
func (m *Mock) DeleteFailoverGroup(ctx context.Context, server, name string) (err error) {
	if gate := m.otherSubscription(ctx, server); gate != nil {
		return gate
	}

	at := m.serverScope(server)
	defer m.Extensions().Deleted(ctx, &err, at.Subscription, at.ResourceGroup, "Microsoft.Sql/servers/failoverGroups", server, name)

	m.mu.Lock()
	defer m.mu.Unlock()

	if !m.failoverGroups.Delete(subKey(server, name)) {
		return cerrors.Newf(cerrors.NotFound, "failover group %q not found", name)
	}

	return nil
}

// FailoverFailoverGroup flips the local replication role between Primary and
// Secondary, modeling a planned failover.
func (m *Mock) FailoverFailoverGroup(ctx context.Context, server, name string) (*rdsdriver.FailoverGroup, error) {
	if err := m.otherSubscription(ctx, server); err != nil {
		return nil, err
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	key := subKey(server, name)

	fg, ok := m.failoverGroups.Get(key)
	if !ok {
		return nil, cerrors.Newf(cerrors.NotFound, "failover group %q not found", name)
	}

	// A failover only makes sense when there is a partner server to promote to;
	// otherwise a standalone group would ping-pong between Primary and Secondary
	// and leave a Secondary with no Primary.
	if len(fg.PartnerServers) == 0 {
		return nil, cerrors.Newf(cerrors.FailedPrecondition,
			"failover group %q has no partner server to fail over to", name)
	}

	if fg.ReplicationRole == rolePrimary {
		fg.ReplicationRole = roleSecondary
	} else {
		fg.ReplicationRole = rolePrimary
	}

	fg.PartnerServers = cloneStrings(fg.PartnerServers)
	fg.Databases = cloneStrings(fg.Databases)
	m.failoverGroups.Set(key, fg)

	return copyFailoverGroup(fg), nil
}

//nolint:gocritic // fg is copied by value to produce an isolated result.
func copyFailoverGroup(fg rdsdriver.FailoverGroup) *rdsdriver.FailoverGroup {
	fg.PartnerServers = cloneStrings(fg.PartnerServers)
	fg.Databases = cloneStrings(fg.Databases)

	return &fg
}

// UpdateFailoverGroup applies the non-zero fields of cfg to an existing group
// (PATCH merge semantics). Partner/database lists are replaced only when the
// PATCH supplies them.
//
//nolint:gocritic // cfg matches the FailoverGroups capability interface signature.
func (m *Mock) UpdateFailoverGroup(
	ctx context.Context, cfg rdsdriver.FailoverGroupConfig,
) (*rdsdriver.FailoverGroup, error) {
	if err := m.otherSubscription(ctx, cfg.Server); err != nil {
		return nil, err
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	key := subKey(cfg.Server, cfg.Name)

	fg, ok := m.failoverGroups.Get(key)
	if !ok {
		return nil, cerrors.Newf(cerrors.NotFound, "failover group %q not found", cfg.Name)
	}

	if cfg.FailoverPolicy != "" {
		fg.FailoverPolicy = cfg.FailoverPolicy
	}

	if cfg.GracePeriodMinutes != 0 {
		fg.GracePeriodMinutes = cfg.GracePeriodMinutes
	}

	if len(cfg.PartnerServers) > 0 {
		fg.PartnerServers = cloneStrings(cfg.PartnerServers)
	} else {
		fg.PartnerServers = cloneStrings(fg.PartnerServers)
	}

	if len(cfg.Databases) > 0 {
		fg.Databases = cloneStrings(cfg.Databases)
	} else {
		fg.Databases = cloneStrings(fg.Databases)
	}

	m.failoverGroups.Set(key, fg)

	return copyFailoverGroup(fg), nil
}

// ---- Azure AD administrator ----

// SetAADAdmin sets the server's Azure AD administrator (there is at most one).
func (m *Mock) SetAADAdmin(ctx context.Context, cfg rdsdriver.AADAdminConfig) (*rdsdriver.AADAdmin, error) {
	if err := m.otherSubscription(ctx, cfg.Server); err != nil {
		return nil, err
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	if err := m.requireServer(cfg.Server); err != nil {
		return nil, err
	}

	admin := rdsdriver.AADAdmin{
		Server:   cfg.Server,
		Name:     aadAdminName,
		Login:    cfg.Login,
		SID:      cfg.SID,
		TenantID: cfg.TenantID,
		ARN:      m.childARN(cfg.Server, "administrators", aadAdminName),
	}

	m.aadAdmins.Set(cfg.Server, admin)

	out := admin

	return &out, nil
}

// GetAADAdmin returns the server's Azure AD administrator.
func (m *Mock) GetAADAdmin(ctx context.Context, server, _ string) (*rdsdriver.AADAdmin, error) {
	if err := m.otherSubscription(ctx, server); err != nil {
		return nil, err
	}

	m.mu.RLock()
	defer m.mu.RUnlock()

	admin, ok := m.aadAdmins.Get(server)
	if !ok {
		return nil, cerrors.Newf(cerrors.NotFound, "Azure AD administrator not set on server %q", server)
	}

	out := admin

	return &out, nil
}

// ListAADAdmins returns the server's Azure AD administrator as a list (0 or 1).
func (m *Mock) ListAADAdmins(ctx context.Context, server string) ([]rdsdriver.AADAdmin, error) {
	if err := m.otherSubscription(ctx, server); err != nil {
		return nil, err
	}

	m.mu.RLock()
	defer m.mu.RUnlock()

	if err := m.requireServer(server); err != nil {
		return nil, err
	}

	admin, ok := m.aadAdmins.Get(server)
	if !ok {
		return []rdsdriver.AADAdmin{}, nil
	}

	return []rdsdriver.AADAdmin{admin}, nil
}

// DeleteAADAdmin removes the server's Azure AD administrator.
func (m *Mock) DeleteAADAdmin(ctx context.Context, server, _ string) (err error) {
	if gate := m.otherSubscription(ctx, server); gate != nil {
		return gate
	}

	at := m.serverScope(server)
	defer m.Extensions().Deleted(ctx, &err, at.Subscription, at.ResourceGroup, "Microsoft.Sql/servers/administrators",
		server, "ActiveDirectory")

	m.mu.Lock()
	defer m.mu.Unlock()

	if !m.aadAdmins.Delete(server) {
		return cerrors.Newf(cerrors.NotFound, "Azure AD administrator not set on server %q", server)
	}

	return nil
}

// GetVulnerabilityAssessment returns the setting of a server. It is Disabled:
// turning it on is not modeled.
func (m *Mock) GetVulnerabilityAssessment(ctx context.Context, server string) (*rdsdriver.VulnerabilityAssessment, error) {
	if err := m.otherSubscription(ctx, server); err != nil {
		return nil, err
	}

	if !m.clusters.Has(server) {
		return nil, cerrors.New(cerrors.NotFound, "server "+server+" not found")
	}

	return &rdsdriver.VulnerabilityAssessment{Server: server, State: "Disabled"}, nil
}

// childrenOf returns the records of store on server, or NotFound when the
// subscription of the call has no such server.
func childrenOf[T any](
	ctx context.Context, m *Mock, store *memstore.Store[T], server string, serverOf func(*T) string,
) ([]T, error) {
	if err := m.otherSubscription(ctx, server); err != nil {
		return nil, err
	}

	m.mu.RLock()
	defer m.mu.RUnlock()

	if err := m.requireServer(server); err != nil {
		return nil, err
	}

	out := []T{}

	all := store.SortedValues()
	for i := range all {
		if serverOf(&all[i]) == server {
			out = append(out, all[i])
		}
	}

	return out, nil
}
