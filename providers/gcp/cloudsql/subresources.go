package cloudsql

import (
	"context"
	"crypto/sha1" //nolint:gosec // SHA-1 fingerprints are the Cloud SQL cert identifier format, not a security control.
	"encoding/hex"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/idgen"
	rdsdriver "github.com/stackshy/cloudemu/v2/services/relationaldb/driver"
)

// Cloud SQL exposes databases, users and SSL certs as instance child resources,
// and supports clone, failover and replica lifecycle actions on instances.
// These are optional relationaldb driver capabilities discovered by the REST
// handler via type assertion.
var (
	_ rdsdriver.Databases        = (*Mock)(nil)
	_ rdsdriver.DatabaseUpdater  = (*Mock)(nil)
	_ rdsdriver.Users            = (*Mock)(nil)
	_ rdsdriver.SslCerts         = (*Mock)(nil)
	_ rdsdriver.Failover         = (*Mock)(nil)
	_ rdsdriver.Clonable         = (*Mock)(nil)
	_ rdsdriver.ReplicaPromotion = (*Mock)(nil)
)

const (
	defaultCharset   = "UTF8"
	defaultCollation = "en_US.UTF8"
	defaultUserHost  = "%"
)

func childKey(instance, name string) string { return instance + "/" + name }

// validChildName rejects a child-resource name containing '/', which would
// collide with the "{instance}/{name}" storage key and create a row that is
// unreachable via the single-segment GET/DELETE paths (real Cloud SQL rejects
// such names too).
func validChildName(kind, name string) error {
	if strings.Contains(name, "/") {
		return cerrors.Newf(cerrors.InvalidArgument, "%s name %q must not contain '/'", kind, name)
	}

	return nil
}

func (m *Mock) requireInstance(instance string) error {
	if _, ok := m.instances.Get(instance); !ok {
		return cerrors.Newf(cerrors.NotFound, "instance %q not found", instance)
	}

	return nil
}

// ---- Databases ----

// CreateDatabase adds a logical database to an instance.
//
//cloudemu:operation sqladmin
//nolint:gocritic // cfg matches the driver signature and cannot be a pointer.
func (m *Mock) CreateDatabase(_ context.Context, cfg rdsdriver.DatabaseConfig) (*rdsdriver.Database, error) {
	if cfg.Name == "" {
		return nil, cerrors.New(cerrors.InvalidArgument, "database name is required")
	}

	if err := validChildName("database", cfg.Name); err != nil {
		return nil, err
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	if err := m.requireInstance(cfg.Server); err != nil {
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
		ARN:       idgen.GCPID(m.opts.ProjectID, "instances/"+cfg.Server+"/databases", cfg.Name),
	}

	m.databases.Set(key, db)

	out := db

	return &out, nil
}

// GetDatabase returns a single logical database.
func (m *Mock) GetDatabase(_ context.Context, instance, name string) (*rdsdriver.Database, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	db, ok := m.databases.Get(childKey(instance, name))
	if !ok {
		return nil, cerrors.Newf(cerrors.NotFound, "database %q not found", name)
	}

	out := db

	return &out, nil
}

// ListDatabases returns all logical databases in an instance.
func (m *Mock) ListDatabases(_ context.Context, instance string) ([]rdsdriver.Database, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	if err := m.requireInstance(instance); err != nil {
		return nil, err
	}

	out := []rdsdriver.Database{}

	for _, db := range m.databases.SortedValues() {
		if db.Server == instance {
			out = append(out, db)
		}
	}

	return out, nil
}

// UpdateDatabase updates a logical database's charset/collation, returning
// NotFound when the database does not exist. Empty fields leave the current
// value unchanged, matching Cloud SQL's merge on databases.patch/update.
//
//cloudemu:operation sqladmin
//nolint:gocritic // cfg matches the driver signature and cannot be a pointer.
func (m *Mock) UpdateDatabase(_ context.Context, cfg rdsdriver.DatabaseConfig) (*rdsdriver.Database, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	key := childKey(cfg.Server, cfg.Name)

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
func (m *Mock) DeleteDatabase(_ context.Context, instance, name string) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	if !m.databases.Delete(childKey(instance, name)) {
		return cerrors.Newf(cerrors.NotFound, "database %q not found", name)
	}

	return nil
}

// ---- Users ----

// CreateUser adds a database user to an instance.
//
//cloudemu:operation sqladmin
//nolint:gocritic // cfg matches the driver interface signature.
func (m *Mock) CreateUser(_ context.Context, cfg rdsdriver.UserConfig) (*rdsdriver.User, error) {
	if cfg.Name == "" {
		return nil, cerrors.New(cerrors.InvalidArgument, "user name is required")
	}

	if err := validChildName("user", cfg.Name); err != nil {
		return nil, err
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	if err := m.requireInstance(cfg.Instance); err != nil {
		return nil, err
	}

	key := childKey(cfg.Instance, cfg.Name)
	if _, ok := m.users.Get(key); ok {
		return nil, cerrors.Newf(cerrors.AlreadyExists, "user %q already exists", cfg.Name)
	}

	host := cfg.Host
	if host == "" {
		host = defaultUserHost
	}

	user := rdsdriver.User{Instance: cfg.Instance, Name: cfg.Name, Host: host, Password: cfg.Password}
	m.users.Set(key, user)

	out := user

	return &out, nil
}

// GetUser returns a single database user.
func (m *Mock) GetUser(_ context.Context, instance, name string) (*rdsdriver.User, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	user, ok := m.users.Get(childKey(instance, name))
	if !ok {
		return nil, cerrors.Newf(cerrors.NotFound, "user %q not found", name)
	}

	out := user

	return &out, nil
}

// ListUsers returns all users in an instance.
func (m *Mock) ListUsers(_ context.Context, instance string) ([]rdsdriver.User, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	if err := m.requireInstance(instance); err != nil {
		return nil, err
	}

	out := []rdsdriver.User{}

	for _, user := range m.users.SortedValues() {
		if user.Instance == instance {
			out = append(out, user)
		}
	}

	return out, nil
}

// UpdateUser updates an existing user's host and/or password and returns
// NotFound when the user does not exist. A non-empty password is applied so the
// change is actually reflected in state (users.update on a real Cloud SQL
// rotates the login credential rather than returning a silent no-op).
//
//cloudemu:operation sqladmin
//nolint:gocritic // cfg matches the driver interface signature.
func (m *Mock) UpdateUser(_ context.Context, cfg rdsdriver.UserConfig) (*rdsdriver.User, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	if err := m.requireInstance(cfg.Instance); err != nil {
		return nil, err
	}

	key := childKey(cfg.Instance, cfg.Name)

	user, ok := m.users.Get(key)
	if !ok {
		return nil, cerrors.Newf(cerrors.NotFound, "user %q not found", cfg.Name)
	}

	if cfg.Host != "" {
		user.Host = cfg.Host
	}

	if cfg.Password != "" {
		user.Password = cfg.Password
	}

	m.users.Set(key, user)

	out := user

	return &out, nil
}

// DeleteUser removes a database user.
//
//cloudemu:operation sqladmin
func (m *Mock) DeleteUser(_ context.Context, instance, name string) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	if !m.users.Delete(childKey(instance, name)) {
		return cerrors.Newf(cerrors.NotFound, "user %q not found", name)
	}

	return nil
}

// ---- SSL certs ----

// CreateSslCert issues a client SSL certificate for an instance. The
// fingerprint is derived from the common name so it is stable across calls.
//
//cloudemu:operation sqladmin
func (m *Mock) CreateSslCert(_ context.Context, cfg rdsdriver.SslCertConfig) (*rdsdriver.SslCert, error) {
	if cfg.CommonName == "" {
		return nil, cerrors.New(cerrors.InvalidArgument, "commonName is required")
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	if err := m.requireInstance(cfg.Instance); err != nil {
		return nil, err
	}

	sum := sha1.Sum([]byte(cfg.Instance + "/" + cfg.CommonName)) //nolint:gosec // fingerprint, not a security control.
	fingerprint := hex.EncodeToString(sum[:])

	cert := rdsdriver.SslCert{
		Instance:        cfg.Instance,
		CommonName:      cfg.CommonName,
		Sha1Fingerprint: fingerprint,
		Cert:            "-----BEGIN CERTIFICATE-----\nMOCK\n-----END CERTIFICATE-----",
		SerialNumber:    fingerprint[:16],
	}

	m.sslCerts.Set(childKey(cfg.Instance, fingerprint), cert)

	out := cert

	return &out, nil
}

// GetSslCert returns a single SSL cert by fingerprint.
func (m *Mock) GetSslCert(_ context.Context, instance, sha1FP string) (*rdsdriver.SslCert, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	cert, ok := m.sslCerts.Get(childKey(instance, sha1FP))
	if !ok {
		return nil, cerrors.Newf(cerrors.NotFound, "sslCert %q not found", sha1FP)
	}

	out := cert

	return &out, nil
}

// ListSslCerts returns all SSL certs for an instance.
func (m *Mock) ListSslCerts(_ context.Context, instance string) ([]rdsdriver.SslCert, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	if err := m.requireInstance(instance); err != nil {
		return nil, err
	}

	out := []rdsdriver.SslCert{}

	for _, cert := range m.sslCerts.SortedValues() {
		if cert.Instance == instance {
			out = append(out, cert)
		}
	}

	return out, nil
}

// DeleteSslCert removes an SSL cert by fingerprint.
//
//cloudemu:operation sqladmin
func (m *Mock) DeleteSslCert(_ context.Context, instance, sha1FP string) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	if !m.sslCerts.Delete(childKey(instance, sha1FP)) {
		return cerrors.Newf(cerrors.NotFound, "sslCert %q not found", sha1FP)
	}

	return nil
}

// ---- Instance actions ----

// FailoverInstance promotes the standby of a regional (HA) instance. Failover
// is a primary-instance operation; real Cloud SQL rejects it on a read replica.
//
//cloudemu:operation sqladmin
func (m *Mock) FailoverInstance(ctx context.Context, id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	inst, ok := m.instances.Get(id)
	if !ok {
		return cerrors.Newf(cerrors.NotFound, "instance %q not found", id)
	}

	if inst.ReadReplicaSource != "" {
		return cerrors.Newf(cerrors.FailedPrecondition,
			"Cloud SQL instance %q is a read replica; failover applies to the primary", id)
	}

	m.emitInstanceMetrics(ctx, id, cpuMetricRunning, connRunning)

	return nil
}

// PromoteReplica detaches a read replica from its primary, making it a
// standalone instance. Real Cloud SQL rejects it on a non-replica.
//
//cloudemu:operation sqladmin
func (m *Mock) PromoteReplica(_ context.Context, id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	inst, ok := m.instances.Get(id)
	if !ok {
		return cerrors.Newf(cerrors.NotFound, "instance %q not found", id)
	}

	if inst.ReadReplicaSource == "" {
		return cerrors.Newf(cerrors.FailedPrecondition,
			"Cloud SQL instance %q is not a read replica", id)
	}

	master, ok := m.instances.Get(inst.ReadReplicaSource)
	if ok {
		master.ReadReplicaTargets = removeStr(master.ReadReplicaTargets, id)
		m.instances.Set(inst.ReadReplicaSource, master)
	}

	inst.ReadReplicaSource = ""
	m.instances.Set(id, inst)

	return nil
}

// StartReplica resumes replication on a read replica. The replica runs either
// way, so only the operation shows it.
//
//cloudemu:operation sqladmin
func (m *Mock) StartReplica(_ context.Context, id string) error { return m.requireReplica(id) }

// StopReplica pauses replication on a read replica, which keeps running.
//
//cloudemu:operation sqladmin
func (m *Mock) StopReplica(_ context.Context, id string) error { return m.requireReplica(id) }

// requireReplica returns why id is not a read replica.
func (m *Mock) requireReplica(id string) error {
	m.mu.RLock()
	defer m.mu.RUnlock()

	inst, ok := m.instances.Get(id)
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

	if err := validateInstanceName(m.opts.ProjectID, destID); err != nil {
		return nil, err
	}

	release := m.engineOps.HoldKeys(ctx, destID)
	defer release()

	clone, cfg, err := m.planClone(sourceID, destID)
	if err != nil {
		return nil, err
	}

	out, err := m.createFrom(ctx, &clone, &cfg, func() { m.cloneDatabases(sourceID, destID) })
	if err != nil {
		return nil, err
	}

	release()
	m.emitInstanceMetrics(ctx, out.ID, cpuMetricRunning, connRunning)

	return out, nil
}

// planClone builds the instance a clone creates and the engine request that
// backs it.
func (m *Mock) planClone(sourceID, destID string) (rdsdriver.Instance, rdsdriver.InstanceConfig, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	src, ok := m.instances.Get(sourceID)
	if !ok {
		return rdsdriver.Instance{}, rdsdriver.InstanceConfig{}, cerrors.Newf(cerrors.NotFound, "instance %q not found", sourceID)
	}

	if _, ok := m.instances.Get(destID); ok {
		return rdsdriver.Instance{}, rdsdriver.InstanceConfig{},
			cerrors.Newf(cerrors.AlreadyExists, "Cloud SQL instance %q already exists", destID)
	}

	clone := src
	clone.ID = destID
	clone.ARN = idgen.GCPID(m.opts.ProjectID, "instances", destID)
	// The clone gets its OWN connection name; Endpoint keeps carrying the
	// reachable IP (inherited from the source's shared engine, then overridden
	// below when engine-backed). Writing the connection name into Endpoint (as
	// this did before ConnectionName existed) corrupts both SDK fields.
	clone.ConnectionName = instanceConnectionName(m.opts.ProjectID, src.AvailabilityZone, destID)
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
		ID:                 destID,
		Engine:             src.Engine,
		MasterUsername:     src.MasterUsername,
		MasterUserPassword: m.rootPasswords[sourceID],
		DBName:             destID,
	}, nil
}

// cloneDatabases copies the source instance's logical databases onto dest.
// The caller holds the write lock.
func (m *Mock) cloneDatabases(sourceID, destID string) {
	dbs := m.databases.SortedValues()
	for i := range dbs {
		if dbs[i].Server != sourceID {
			continue
		}

		nd := dbs[i]
		nd.Server = destID
		nd.ARN = idgen.GCPID(m.opts.ProjectID, "instances/"+destID+"/databases", nd.Name)
		m.databases.Set(childKey(destID, nd.Name), nd)
	}
}
