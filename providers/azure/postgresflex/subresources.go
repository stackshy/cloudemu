package postgresflex

import (
	"bytes"
	"context"
	"net"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	rdsdriver "github.com/stackshy/cloudemu/v2/services/relationaldb/driver"
)

// validIPv4 reports whether s parses as an IPv4 address.
func validIPv4(s string) bool {
	ip := net.ParseIP(s)
	return ip != nil && ip.To4() != nil
}

// ipv4LessOrEqual reports whether start <= end by unsigned 32-bit value. Both
// must already be valid IPv4 (checked by validIPv4).
func ipv4LessOrEqual(start, end string) bool {
	return bytes.Compare(net.ParseIP(start).To4(), net.ParseIP(end).To4()) <= 0
}

// Postgres Flexible Server exposes databases, firewall rules and server
// configurations as child resources. These are optional relationaldb driver
// capabilities discovered by the ARM handler via type assertion. Unlike MySQL
// Flex, Postgres Flex has no failover action.
var (
	_ rdsdriver.Databases      = (*Mock)(nil)
	_ rdsdriver.FirewallRules  = (*Mock)(nil)
	_ rdsdriver.Configurations = (*Mock)(nil)
)

const (
	defaultCharset   = "UTF8"
	defaultCollation = "en_US.utf8"
)

func childKey(server, name string) string { return server + "/" + name }

func (m *Mock) childARN(server, subType, name string) string {
	return flexibleServerResourceID(m.opts.Region, server) + "/" + subType + "/" + name
}

// requireServer returns NotFound when server does not exist. Callers hold the
// lock appropriate to their operation.
func (m *Mock) requireServer(server string) error {
	if _, ok := m.instances.Get(server); !ok {
		return cerrors.Newf(cerrors.NotFound, "Postgres Flex server %q not found", server)
	}

	return nil
}

// ---- Databases ----

// CreateDatabase adds a logical database to a server.
//
//cloudemu:operation arm
//nolint:gocritic // cfg matches the Databases capability interface signature.
func (m *Mock) CreateDatabase(_ context.Context, cfg rdsdriver.DatabaseConfig) (*rdsdriver.Database, error) {
	if cfg.Name == "" {
		return nil, cerrors.New(cerrors.InvalidArgument, "database name is required")
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	if err := m.requireServer(cfg.Server); err != nil {
		return nil, err
	}

	key := childKey(cfg.Server, cfg.Name)
	if _, ok := m.databases.Get(key); ok {
		return nil, cerrors.Newf(cerrors.AlreadyExists, "database %q already exists", cfg.Name)
	}

	charset := cfg.Charset
	if charset == "" {
		charset = defaultCharset
	}

	collation := cfg.Collation
	if collation == "" {
		collation = defaultCollation
	}

	db := rdsdriver.Database{
		Server:    cfg.Server,
		Name:      cfg.Name,
		Charset:   charset,
		Collation: collation,
		ARN:       m.childARN(cfg.Server, "databases", cfg.Name),
	}

	m.databases.Set(key, db)

	out := db

	return &out, nil
}

// GetDatabase returns a single logical database.
func (m *Mock) GetDatabase(_ context.Context, server, name string) (*rdsdriver.Database, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	db, ok := m.databases.Get(childKey(server, name))
	if !ok {
		return nil, cerrors.Newf(cerrors.NotFound, "database %q not found", name)
	}

	out := db

	return &out, nil
}

// ListDatabases returns all logical databases in a server.
func (m *Mock) ListDatabases(_ context.Context, server string) ([]rdsdriver.Database, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	if err := m.requireServer(server); err != nil {
		return nil, err
	}

	out := []rdsdriver.Database{}

	vals := m.databases.SortedValues()
	for i := range vals {
		if vals[i].Server == server {
			out = append(out, vals[i])
		}
	}

	return out, nil
}

// DeleteDatabase removes a logical database.
//
//cloudemu:operation arm
func (m *Mock) DeleteDatabase(ctx context.Context, server, name string) (err error) {
	at := m.serverScope(server)
	defer m.Extensions().Deleted(ctx, &err, at.Subscription, at.ResourceGroup, "Microsoft.DBforPostgreSQL/flexibleServers/databases",
		server, name)

	m.mu.Lock()
	defer m.mu.Unlock()

	if !m.databases.Delete(childKey(server, name)) {
		return cerrors.Newf(cerrors.NotFound, "database %q not found", name)
	}

	return nil
}

// ---- Firewall rules ----

// CreateFirewallRule creates or replaces a server firewall rule.
//
//cloudemu:operation arm
func (m *Mock) CreateFirewallRule(
	_ context.Context, cfg rdsdriver.FirewallRuleConfig,
) (*rdsdriver.FirewallRule, error) {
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

	m.firewallRules.Set(childKey(cfg.Server, cfg.Name), rule)

	out := rule

	return &out, nil
}

// GetFirewallRule returns a single firewall rule.
func (m *Mock) GetFirewallRule(_ context.Context, server, name string) (*rdsdriver.FirewallRule, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	rule, ok := m.firewallRules.Get(childKey(server, name))
	if !ok {
		return nil, cerrors.Newf(cerrors.NotFound, "firewall rule %q not found", name)
	}

	out := rule

	return &out, nil
}

// ListFirewallRules returns all firewall rules on a server.
func (m *Mock) ListFirewallRules(_ context.Context, server string) ([]rdsdriver.FirewallRule, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	if err := m.requireServer(server); err != nil {
		return nil, err
	}

	out := []rdsdriver.FirewallRule{}

	for _, rule := range m.firewallRules.SortedValues() {
		if rule.Server == server {
			out = append(out, rule)
		}
	}

	return out, nil
}

// DeleteFirewallRule removes a firewall rule.
//
//cloudemu:operation arm
func (m *Mock) DeleteFirewallRule(ctx context.Context, server, name string) (err error) {
	at := m.serverScope(server)
	defer m.Extensions().Deleted(ctx, &err, at.Subscription, at.ResourceGroup, "Microsoft.DBforPostgreSQL/flexibleServers/firewallRules",
		server, name)

	m.mu.Lock()
	defer m.mu.Unlock()

	if !m.firewallRules.Delete(childKey(server, name)) {
		return cerrors.Newf(cerrors.NotFound, "firewall rule %q not found", name)
	}

	return nil
}

// ---- Configurations (server parameters) ----

// SetConfiguration sets a server parameter. A static parameter whose value
// changes is pending until the server restarts.
//
//cloudemu:operation arm
func (m *Mock) SetConfiguration(
	_ context.Context, cfg rdsdriver.ConfigurationConfig,
) (*rdsdriver.Configuration, error) {
	if cfg.Name == "" {
		return nil, cerrors.New(cerrors.InvalidArgument, "configuration name is required")
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	inst, major, param, err := m.parameterLocked(cfg.Server, cfg.Name)
	if err != nil {
		return nil, err
	}

	if err := param.check(cfg.Value); err != nil {
		return nil, err
	}

	cur := m.currentLocked(inst, major, param)

	next := rdsdriver.Configuration{
		Server: cfg.Server, Name: param.Name, Value: cfg.Value,
		IsConfigPendingRestart: cur.IsConfigPendingRestart || (!cur.IsDynamicConfig && cfg.Value != cur.Value),
	}

	out := m.configuration(inst, major, param, &next)
	m.configurations.Set(parameterKey(cfg.Server, cfg.Name), out)

	return &out, nil
}

// parameterKey ignores case, as parameter names do.
func parameterKey(server, name string) string { return childKey(server, strings.ToLower(name)) }

// parameterLocked finds a parameter in the catalog of the server's version. The
// caller holds the lock.
func (m *Mock) parameterLocked(server, name string) (
	inst *rdsdriver.Instance, major int, param *serverParameter, err error,
) {
	found, ok := m.instances.Get(server)
	if !ok {
		return nil, 0, nil, cerrors.Newf(cerrors.NotFound, "Postgres Flex server %q not found", server)
	}

	major, params := parametersFor(&found)

	param, ok = params[strings.ToLower(name)]
	if !ok {
		return nil, 0, nil, cerrors.Newf(cerrors.NotFound, "configuration %q not found", name)
	}

	return &found, major, param, nil
}

// currentLocked returns the parameter with the stored user value, if any. The
// caller holds the lock.
func (m *Mock) currentLocked(inst *rdsdriver.Instance, major int, param *serverParameter) rdsdriver.Configuration {
	if stored, ok := m.configurations.Get(parameterKey(inst.ID, param.Name)); ok {
		return m.configuration(inst, major, param, &stored)
	}

	return m.configuration(inst, major, param, nil)
}

// GetConfiguration returns a server parameter: the user value if one was set,
// otherwise the default. A name outside the catalog is NotFound.
func (m *Mock) GetConfiguration(_ context.Context, server, name string) (*rdsdriver.Configuration, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	inst, major, param, err := m.parameterLocked(server, name)
	if err != nil {
		return nil, err
	}

	out := m.currentLocked(inst, major, param)

	return &out, nil
}

// ListConfigurations returns the whole parameter catalog of the server's
// version, with user values applied.
func (m *Mock) ListConfigurations(_ context.Context, server string) ([]rdsdriver.Configuration, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	inst, ok := m.instances.Get(server)
	if !ok {
		return nil, cerrors.Newf(cerrors.NotFound, "Postgres Flex server %q not found", server)
	}

	major, params := parametersFor(&inst)
	out := make([]rdsdriver.Configuration, 0, len(params))

	for _, name := range sortedNames(params) {
		out = append(out, m.currentLocked(&inst, major, params[name]))
	}

	return out, nil
}

// applyPendingLocked marks every pending parameter as active: the server
// restarted. The caller holds the write lock.
func (m *Mock) applyPendingLocked(server string) {
	for _, key := range m.configurations.Keys() {
		conf, ok := m.configurations.Get(key)
		if ok && conf.Server == server && conf.IsConfigPendingRestart {
			conf.IsConfigPendingRestart = false
			m.configurations.Set(key, conf)
		}
	}
}
