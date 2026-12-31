package cloudsql

import (
	"context"
	"crypto/sha1" //nolint:gosec // SHA-1 fingerprints are the Cloud SQL cert identifier format, not a security control.
	"encoding/hex"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/idgen"
	dbengine "github.com/stackshy/cloudemu/v2/services/relationaldb/dbengine"
	rdsdriver "github.com/stackshy/cloudemu/v2/services/relationaldb/driver"
)

// Cloud SQL exposes databases, users and SSL certs as instance child resources,
// and supports clone, failover and replica lifecycle actions on instances.
// These are optional relationaldb driver capabilities discovered by the REST
// handler via type assertion.
var (
	_ rdsdriver.Databases         = (*Mock)(nil)
	_ rdsdriver.DatabaseUpdater   = (*Mock)(nil)
	_ rdsdriver.Users             = (*Mock)(nil)
	_ rdsdriver.HostUsers         = (*Mock)(nil)
	_ rdsdriver.SslCerts          = (*Mock)(nil)
	_ rdsdriver.Failover          = (*Mock)(nil)
	_ rdsdriver.VersionedFailover = (*Mock)(nil)
	_ rdsdriver.Clonable          = (*Mock)(nil)
	_ rdsdriver.ReplicaPromotion  = (*Mock)(nil)
)

const (
	defaultCharset   = "UTF8"
	defaultCollation = "en_US.UTF8"
	defaultUserHost  = "%"

	// clientCertValidityYears is how long a client certificate is valid.
	clientCertValidityYears = 10

	// serverCaValidityYears is how long a per-instance server CA is valid.
	serverCaValidityYears = 10

	// serverCaCertPEM is the placeholder PEM returned as the instance's
	// serverCaCert. It is a well-formed shape for SDK round-trips, not a real CA.
	serverCaCertPEM = "-----BEGIN CERTIFICATE-----\nMOCK\n-----END CERTIFICATE-----"
)

// serverCaCertFor builds the synthetic server CA certificate Cloud SQL reports
// on every instance and on sslCerts.insert. The fingerprint is derived from the
// instance id so it is stable across reads.
func serverCaCertFor(inst *rdsdriver.Instance) *rdsdriver.ServerCaCert {
	sum := sha1.Sum([]byte("serverCaCert/" + inst.ID)) //nolint:gosec // fingerprint id, not a security control.
	fp := hex.EncodeToString(sum[:])

	return &rdsdriver.ServerCaCert{
		Instance:        inst.ID,
		CommonName:      "Google Cloud SQL Server CA",
		Sha1Fingerprint: fp,
		SerialNumber:    fp[:16],
		Cert:            serverCaCertPEM,
		CreatedAt:       inst.CreatedAt,
		ExpiresAt:       inst.CreatedAt.AddDate(serverCaValidityYears, 0, 0),
	}
}

// childKey builds the store key of a child of the instance stored at instanceKey.
func childKey(instanceKey, name string) string { return instanceKey + "/" + name }

// validChildName rejects a child-resource name containing '/', which would
// collide with the "{project}/{instance}/{name}" storage key and create a row that is
// unreachable via the single-segment GET/DELETE paths (real Cloud SQL rejects
// such names too).
func validChildName(kind, name string) error {
	if strings.Contains(name, "/") {
		return cerrors.Newf(cerrors.InvalidArgument, "%s name %q must not contain '/'", kind, name)
	}

	return nil
}

func (m *Mock) requireInstance(ctx context.Context, instance string) error {
	if _, ok := m.instances.Get(m.key(ctx, instance)); !ok {
		return cerrors.Newf(cerrors.NotFound, "instance %q not found", instance)
	}

	return nil
}

// ---- Databases ----

// CreateDatabase adds a logical database to an instance.
//
//cloudemu:operation sqladmin
//nolint:gocritic // cfg matches the driver signature and cannot be a pointer.
func (m *Mock) CreateDatabase(ctx context.Context, cfg rdsdriver.DatabaseConfig) (*rdsdriver.Database, error) {
	if cfg.Name == "" {
		return nil, cerrors.New(cerrors.InvalidArgument, "database name is required")
	}

	if err := validChildName("database", cfg.Name); err != nil {
		return nil, err
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	if err := m.requireInstance(ctx, cfg.Server); err != nil {
		return nil, err
	}

	key := childKey(m.key(ctx, cfg.Server), cfg.Name)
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
		ARN:       idgen.GCPID(m.project(ctx), "instances/"+cfg.Server+"/databases", cfg.Name),
	}

	m.databases.Set(key, db)

	out := db

	return &out, nil
}

// GetDatabase returns a single logical database.
func (m *Mock) GetDatabase(ctx context.Context, instance, name string) (*rdsdriver.Database, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	db, ok := m.databases.Get(childKey(m.key(ctx, instance), name))
	if !ok {
		return nil, cerrors.Newf(cerrors.NotFound, "database %q not found", name)
	}

	out := db

	return &out, nil
}

// ListDatabases returns all logical databases in an instance.
func (m *Mock) ListDatabases(ctx context.Context, instance string) ([]rdsdriver.Database, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	if err := m.requireInstance(ctx, instance); err != nil {
		return nil, err
	}

	return valuesWithPrefix(m.databases, childKey(m.key(ctx, instance), "")), nil
}

// UpdateDatabase updates a logical database's charset/collation, returning
// NotFound when the database does not exist. Empty fields leave the current
// value unchanged, matching Cloud SQL's merge on databases.patch/update.
//
//cloudemu:operation sqladmin
//nolint:gocritic // cfg matches the driver signature and cannot be a pointer.
func (m *Mock) UpdateDatabase(ctx context.Context, cfg rdsdriver.DatabaseConfig) (*rdsdriver.Database, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	key := childKey(m.key(ctx, cfg.Server), cfg.Name)

	db, ok := m.databases.Get(key)
	if !ok {
		return nil, cerrors.Newf(cerrors.NotFound, "database %q not found", cfg.Name)
	}

	if cfg.Charset != "" {
		db.Charset = cfg.Charset
	}

	if cfg.Collation != "" {
		db.Collation = cfg.Collation
	}

	m.databases.Set(key, db)

	out := db

	return &out, nil
}

// DeleteDatabase removes a logical database.
//
//cloudemu:operation sqladmin
func (m *Mock) DeleteDatabase(ctx context.Context, instance, name string) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	if !m.databases.Delete(childKey(m.key(ctx, instance), name)) {
		return cerrors.Newf(cerrors.NotFound, "database %q not found", name)
	}

	return nil
}

// ---- Users ----

// userKey builds the store key of a user of inst, stored at instanceKey. MySQL
// identifies an account by name and host, so its key holds both and an empty
// host means any host. Other engines have one account per name.
func userKey(instanceKey string, inst *rdsdriver.Instance, name, host string) string {
	key := childKey(instanceKey, name)
	if !dbengine.IsMySQLFamily(inst.Engine) {
		return key
	}

	return childKey(key, hostOrAny(host))
}

func hostOrAny(host string) string {
	if host == "" {
		return defaultUserHost
	}

	return host
}

// findUserLocked returns a user and its store key, or NotFound when the
// instance or the user does not exist. The caller holds the lock.
func (m *Mock) findUserLocked(ctx context.Context, instance, name, host string) (string, rdsdriver.User, error) {
	instanceKey := m.key(ctx, instance)

	inst, ok := m.instances.Get(instanceKey)
	if !ok {
		return "", rdsdriver.User{}, cerrors.Newf(cerrors.NotFound, "instance %q not found", instance)
	}

	key := userKey(instanceKey, &inst, name, host)

	user, ok := m.users.Get(key)
	if !ok {
		return "", rdsdriver.User{}, cerrors.Newf(cerrors.NotFound, "user %q not found", userLabel(&inst, name, host))
	}

	return key, user, nil
}

// userLabel names a user in an error message the way its engine does.
func userLabel(inst *rdsdriver.Instance, name, host string) string {
	if !dbengine.IsMySQLFamily(inst.Engine) {
		return name
	}

	return name + "@" + hostOrAny(host)
}

// CreateUser adds a database user to an instance.
//
//cloudemu:operation sqladmin
//nolint:gocritic // cfg matches the driver interface signature.
func (m *Mock) CreateUser(ctx context.Context, cfg rdsdriver.UserConfig) (*rdsdriver.User, error) {
	if cfg.Name == "" {
		return nil, cerrors.New(cerrors.InvalidArgument, "user name is required")
	}

	if err := validChildName("user", cfg.Name); err != nil {
		return nil, err
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	instanceKey := m.key(ctx, cfg.Instance)

	inst, ok := m.instances.Get(instanceKey)
	if !ok {
		return nil, cerrors.Newf(cerrors.NotFound, "instance %q not found", cfg.Instance)
	}

	key := userKey(instanceKey, &inst, cfg.Name, cfg.Host)
	if _, ok := m.users.Get(key); ok {
		return nil, cerrors.Newf(cerrors.AlreadyExists, "user %q already exists", userLabel(&inst, cfg.Name, cfg.Host))
	}

	user := rdsdriver.User{Instance: cfg.Instance, Name: cfg.Name, Host: hostOrAny(cfg.Host), Password: cfg.Password}
	m.users.Set(key, user)

	out := user

	return &out, nil
}

// GetUser returns a single database user; on MySQL, the one for any host.
func (m *Mock) GetUser(ctx context.Context, instance, name string) (*rdsdriver.User, error) {
	return m.GetUserAtHost(ctx, instance, name, "")
}

// GetUserAtHost returns the database user of that name and, on MySQL, host.
func (m *Mock) GetUserAtHost(ctx context.Context, instance, name, host string) (*rdsdriver.User, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	_, user, err := m.findUserLocked(ctx, instance, name, host)
	if err != nil {
		return nil, err
	}

	return &user, nil
}

// ListUsers returns all users in an instance.
func (m *Mock) ListUsers(ctx context.Context, instance string) ([]rdsdriver.User, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	if err := m.requireInstance(ctx, instance); err != nil {
		return nil, err
	}

	return valuesWithPrefix(m.users, childKey(m.key(ctx, instance), "")), nil
}

// UpdateUser updates an existing user's password and returns NotFound when the
// user does not exist. cfg.Host selects the account on MySQL; Cloud SQL never
// changes the host of an existing user. A non-empty password is applied so the
// change is actually reflected in state (users.update on a real Cloud SQL
// rotates the login credential rather than returning a silent no-op).
//
//cloudemu:operation sqladmin
//nolint:gocritic // cfg matches the driver interface signature.
func (m *Mock) UpdateUser(ctx context.Context, cfg rdsdriver.UserConfig) (*rdsdriver.User, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	key, user, err := m.findUserLocked(ctx, cfg.Instance, cfg.Name, cfg.Host)
	if err != nil {
		return nil, err
	}

	if cfg.Password != "" {
		user.Password = cfg.Password
	}

	m.users.Set(key, user)

	out := user

	return &out, nil
}

// DeleteUser removes a database user; on MySQL, the one for any host.
//
//cloudemu:operation sqladmin
func (m *Mock) DeleteUser(ctx context.Context, instance, name string) error {
	return m.DeleteUserAtHost(ctx, instance, name, "")
}

// DeleteUserAtHost removes the database user of that name and, on MySQL, host.
//
//cloudemu:operation sqladmin
func (m *Mock) DeleteUserAtHost(ctx context.Context, instance, name, host string) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	key, _, err := m.findUserLocked(ctx, instance, name, host)
	if err != nil {
		return err
	}

	m.users.Delete(key)

	return nil
}

// ---- SSL certs ----

// CreateSslCert issues a client SSL certificate for an instance. The
// fingerprint is derived from the common name, which is unique per instance.
//
//cloudemu:operation sqladmin
func (m *Mock) CreateSslCert(ctx context.Context, cfg rdsdriver.SslCertConfig) (*rdsdriver.SslCert, error) {
	if cfg.CommonName == "" {
		return nil, cerrors.New(cerrors.InvalidArgument, "commonName is required")
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	instanceKey := m.key(ctx, cfg.Instance)

	inst, ok := m.instances.Get(instanceKey)
	if !ok {
		return nil, cerrors.Newf(cerrors.NotFound, "instance %q not found", cfg.Instance)
	}

	sum := sha1.Sum([]byte(cfg.Instance + "/" + cfg.CommonName)) //nolint:gosec // fingerprint, not a security control.
	fingerprint := hex.EncodeToString(sum[:])

	key := childKey(instanceKey, fingerprint)
	if _, ok := m.sslCerts.Get(key); ok {
		return nil, cerrors.Newf(cerrors.AlreadyExists,
			"SSL certificate with commonName %q already exists for instance %q", cfg.CommonName, cfg.Instance)
	}

	now := m.opts.Clock.Now().UTC()

	cert := rdsdriver.SslCert{
		Instance:        cfg.Instance,
		CommonName:      cfg.CommonName,
		Sha1Fingerprint: fingerprint,
		Cert:            "-----BEGIN CERTIFICATE-----\nMOCK\n-----END CERTIFICATE-----",
		SerialNumber:    fingerprint[:16],
		CreatedAt:       now,
		ExpiresAt:       now.AddDate(clientCertValidityYears, 0, 0),
	}

	m.sslCerts.Set(key, cert)

	out := cert
	out.ServerCaCert = serverCaCertFor(&inst)

	return &out, nil
}

// GetSslCert returns a single SSL cert by fingerprint.
func (m *Mock) GetSslCert(ctx context.Context, instance, sha1FP string) (*rdsdriver.SslCert, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	cert, ok := m.sslCerts.Get(childKey(m.key(ctx, instance), sha1FP))
	if !ok {
		return nil, cerrors.Newf(cerrors.NotFound, "sslCert %q not found", sha1FP)
	}

	out := cert

	return &out, nil
}

// ListSslCerts returns all SSL certs for an instance.
func (m *Mock) ListSslCerts(ctx context.Context, instance string) ([]rdsdriver.SslCert, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	if err := m.requireInstance(ctx, instance); err != nil {
		return nil, err
	}

	return valuesWithPrefix(m.sslCerts, childKey(m.key(ctx, instance), "")), nil
}

// DeleteSslCert removes an SSL cert by fingerprint.
//
//cloudemu:operation sqladmin
func (m *Mock) DeleteSslCert(ctx context.Context, instance, sha1FP string) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	if !m.sslCerts.Delete(childKey(m.key(ctx, instance), sha1FP)) {
		return cerrors.Newf(cerrors.NotFound, "sslCert %q not found", sha1FP)
	}

	return nil
}

// ---- Instance actions ----

// FailoverInstance promotes the standby of a regional (HA) instance. Failover
// is a primary-instance operation; real Cloud SQL rejects it on a read replica
// and on a zonal instance, which has no standby.
//
//cloudemu:operation sqladmin
func (m *Mock) FailoverInstance(ctx context.Context, id string) error {
	if _, err := m.failoverCandidate(ctx, id); err != nil {
		return err
	}

	m.emitInstanceMetrics(ctx, id, cpuMetricRunning, connRunning)

	return nil
}

// FailoverInstanceAtVersion is FailoverInstance for a caller that names the
// settingsVersion it last read; any other version than the current one is
// refused.
//
//cloudemu:operation sqladmin
func (m *Mock) FailoverInstanceAtVersion(ctx context.Context, id string, settingsVersion int64) error {
	inst, err := m.failoverCandidate(ctx, id)
	if err != nil {
		return err
	}

	if settingsVersion != max(inst.GCPSettingsVersion, initialSettingsVersion) {
		return settingsVersionErr()
	}

	m.emitInstanceMetrics(ctx, id, cpuMetricRunning, connRunning)

	return nil
}

// failoverCandidate returns the instance if it can fail over.
func (m *Mock) failoverCandidate(ctx context.Context, id string) (*rdsdriver.Instance, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	inst, ok := m.instances.Get(m.key(ctx, id))
	if !ok {
		return nil, cerrors.Newf(cerrors.NotFound, "instance %q not found", id)
	}

	if inst.ReadReplicaSource != "" {
		return nil, cerrors.Newf(cerrors.FailedPrecondition,
			"Cloud SQL instance %q is a read replica; failover applies to the primary", id)
	}

	if !inst.MultiAZ {
		return nil, cerrors.Newf(cerrors.FailedPrecondition,
			"Cloud SQL instance %q is not highly available; failover requires settings.availabilityType REGIONAL", id)
	}

	return &inst, nil
}

// PromoteReplica detaches a read replica from its primary, making it a
// standalone instance. Real Cloud SQL rejects it on a non-replica.
//
//cloudemu:operation sqladmin
func (m *Mock) PromoteReplica(ctx context.Context, id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	key := m.key(ctx, id)

	inst, ok := m.instances.Get(key)
	if !ok {
		return cerrors.Newf(cerrors.NotFound, "instance %q not found", id)
	}

	if inst.ReadReplicaSource == "" {
		return cerrors.Newf(cerrors.FailedPrecondition,
			"Cloud SQL instance %q is not a read replica", id)
	}

	masterKey := m.key(ctx, inst.ReadReplicaSource)
	if master, ok := m.instances.Get(masterKey); ok {
		master.ReadReplicaTargets = removeStr(master.ReadReplicaTargets, id)
		m.instances.Set(masterKey, master)
	}

	inst.ReadReplicaSource = ""
	m.instances.Set(key, inst)

	return nil
}

// StartReplica resumes replication on a read replica. The replica runs either
// way, so only the operation shows it.
//
//cloudemu:operation sqladmin
func (m *Mock) StartReplica(ctx context.Context, id string) error { return m.requireReplica(ctx, id) }

// StopReplica pauses replication on a read replica, which keeps running.
//
//cloudemu:operation sqladmin
func (m *Mock) StopReplica(ctx context.Context, id string) error { return m.requireReplica(ctx, id) }

// requireReplica returns why id is not a read replica.
func (m *Mock) requireReplica(ctx context.Context, id string) error {
	m.mu.RLock()
	defer m.mu.RUnlock()

	inst, ok := m.instances.Get(m.key(ctx, id))
	if !ok {
		return cerrors.Newf(cerrors.NotFound, "instance %q not found", id)
	}

	if inst.ReadReplicaSource == "" {
		return cerrors.New(cerrors.InvalidArgument, "instance is not a read replica: "+id)
	}

	return nil
}

// removeStr returns a new slice with s removed (replace-on-write; never mutates
// the stored slice in place).
func removeStr(items []string, s string) []string {
	out := make([]string, 0, len(items))

	for _, v := range items {
		if v != s {
			out = append(out, v)
		}
	}

	return out
}

// CloneInstance copies sourceID to a new instance named destID.
//
//cloudemu:operation sqladmin
func (m *Mock) CloneInstance(ctx context.Context, sourceID, destID string) (*rdsdriver.Instance, error) {
	if destID == "" {
		return nil, cerrors.New(cerrors.InvalidArgument, "destinationInstanceName is required")
	}

	if err := validateInstanceName(m.project(ctx), destID); err != nil {
		return nil, err
	}

	release := m.engineOps.HoldKeys(ctx, m.key(ctx, destID))
	defer release()

	clone, cfg, err := m.planClone(ctx, sourceID, destID)
	if err != nil {
		return nil, err
	}

	out, err := m.createFrom(ctx, &clone, &cfg, func() { m.cloneDatabases(ctx, sourceID, destID) })
	if err != nil {
		return nil, err
	}

	release()
	m.emitInstanceMetrics(ctx, out.ID, cpuMetricRunning, connRunning)

	return out, nil
}

// planClone builds the instance a clone creates and the engine request that
// backs it.
func (m *Mock) planClone(
	ctx context.Context, sourceID, destID string,
) (rdsdriver.Instance, rdsdriver.InstanceConfig, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	sourceKey, destKey := m.key(ctx, sourceID), m.key(ctx, destID)

	src, ok := m.instances.Get(sourceKey)
	if !ok {
		return rdsdriver.Instance{}, rdsdriver.InstanceConfig{}, cerrors.Newf(cerrors.NotFound, "instance %q not found", sourceID)
	}

	if _, ok := m.instances.Get(destKey); ok {
		return rdsdriver.Instance{}, rdsdriver.InstanceConfig{},
			cerrors.Newf(cerrors.AlreadyExists, "Cloud SQL instance %q already exists", destID)
	}

	clone := src
	clone.ID = destID
	clone.ARN = idgen.GCPID(m.project(ctx), "instances", destID)
	// The clone gets its OWN connection name; Endpoint keeps carrying the
	// reachable IP (inherited from the source's shared engine, then overridden
	// below when engine-backed). Writing the connection name into Endpoint (as
	// this did before ConnectionName existed) corrupts both SDK fields.
	clone.ConnectionName = instanceConnectionName(m.project(ctx), src.AvailabilityZone, destID)
	clone.Endpoint = src.Endpoint
	clone.State = rdsdriver.StateAvailable
	clone.CreatedAt = m.opts.Clock.Now().UTC()
	// A clone is a standalone primary, not part of the source's replica chain.
	clone.ReadReplicaSource = ""
	clone.ReadReplicaTargets = nil
	// The clone is a new instance, so its settings history starts over.
	clone.GCPSettingsVersion = initialSettingsVersion

	clone.VPCSecurityGroups = append([]string(nil), src.VPCSecurityGroups...)
	clone.Tags = copyTags(src.Tags)
	// Advertise the clone's own database, not the source's, so a client connecting
	// by the clone's DBName never lands on the source's physical database.
	clone.DBName = destID
	m.assignDatabaseLocked(ctx, &clone)

	// Back the clone with its OWN real database when an engine is configured,
	// reusing the source's credentials: otherwise the clone reports a reachable
	// IP but has no database to connect to.
	//
	// The clone's physical database is named after the clone (destID), NOT the
	// source's DBName: the shared engine resolves the request DBName to a single
	// physical database, so reusing src.DBName would make the clone alias the
	// source: writes would corrupt the source and dropping the clone would DROP
	// the source's database. In the emulator a clone is therefore schema-isolated:
	// an independent, empty-schema database, not a byte-for-byte data copy of the
	// source (a real embedded-postgres data copy is out of scope).
	return clone, rdsdriver.InstanceConfig{
		ID:                 m.engineID(ctx, &clone),
		Engine:             src.Engine,
		MasterUsername:     src.MasterUsername,
		MasterUserPassword: m.rootPasswords[sourceKey],
		DBName:             clone.DBName,
	}, nil
}

// cloneDatabases copies the source instance's logical databases onto dest.
// The caller holds the write lock.
func (m *Mock) cloneDatabases(ctx context.Context, sourceID, destID string) {
	dbs := valuesWithPrefix(m.databases, childKey(m.key(ctx, sourceID), ""))
	for i := range dbs {
		nd := dbs[i]
		nd.Server = destID
		nd.ARN = idgen.GCPID(m.project(ctx), "instances/"+destID+"/databases", nd.Name)
		m.databases.Set(childKey(m.key(ctx, destID), nd.Name), nd)
	}
}
