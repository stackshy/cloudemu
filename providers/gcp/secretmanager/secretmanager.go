// Package secretmanager provides an in-memory mock implementation of GCP Secret Manager.
package secretmanager

import (
	"context"
	"hash/crc32"
	"maps"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/gcperr"
	"github.com/stackshy/cloudemu/v2/internal/idgen"
	"github.com/stackshy/cloudemu/v2/internal/memstore"
	"github.com/stackshy/cloudemu/v2/services/scope"
	"github.com/stackshy/cloudemu/v2/services/secrets/driver"
)

// Compile-time check that Mock implements driver.Secrets.
var _ driver.Secrets = (*Mock)(nil)

type secretData struct {
	info       driver.SecretInfo
	versions   []driver.SecretVersion
	verCounter int                  // monotonic version-number allocator (GCP numbers versions 1,2,3…)
	iam        *driver.GCPIAMPolicy // stored IAM policy; nil until first set
}

// newEtag returns a fresh opaque optimistic-concurrency tag.
func newEtag() string {
	return idgen.GenerateID("etag-")
}

// resolveAlias maps a version alias to its target version id, leaving numeric
// ids and "" (current) untouched.
func resolveAlias(sd *secretData, versionID string) string {
	if versionID == "" {
		return versionID
	}

	if target, ok := sd.info.VersionAliases[versionID]; ok {
		return target
	}

	return versionID
}

// Mock is an in-memory mock implementation of GCP Secret Manager.
type Mock struct {
	secrets *memstore.Store[*secretData]
	opts    *config.Options

	writes *memstore.Counter // of the whole state, for Generation
}

// New creates a new Secret Manager mock with the given configuration options.
func New(opts *config.Options) *Mock {
	writes := memstore.NewCounter()
	counted := memstore.WithCounter(writes)

	return &Mock{
		writes:  writes,
		secrets: memstore.New[*secretData](counted),
		opts:    opts,
	}
}

// project is the request project, or the configured default when none is
// stamped.
func (m *Mock) project(ctx context.Context) string {
	return scope.ProjectOr(ctx, m.opts.ProjectID)
}

// splitScope splits a store scope into its project and, for the regional
// secrets kept under "{project}@{location}", its location. A project id never
// contains "@".
func splitScope(storeScope string) (project, location string) {
	project, location, _ = strings.Cut(storeScope, "@")

	return project, location
}

// scopeName is the resource name of the parent that a store scope stands for.
func scopeName(storeScope string) string {
	project, location := splitScope(storeScope)
	if location == "" {
		return "projects/" + project
	}

	return "projects/" + project + "/locations/" + location
}

// key is the store key of secret name in the request project.
func (m *Mock) key(ctx context.Context, name string) string {
	return scope.Key(m.project(ctx), name)
}

// lookup returns a live secret, first applying time-driven transitions: an
// expired secret is deleted and a due delayed destruction is carried out.
func (m *Mock) lookup(ctx context.Context, name string) (*secretData, bool) {
	key := m.key(ctx, name)

	sd, ok := m.secrets.Get(key)
	if !ok {
		return nil, false
	}

	if !transitionDue(sd, m.opts.Clock.Now().UTC()) {
		return sd, true
	}

	return m.settle(key)
}

// settle applies the time-driven transitions due on the secret at key and
// returns the result, or false when it expired and was deleted. It checks again
// under the store lock, so a secret recreated or extended meanwhile survives.
func (m *Mock) settle(key string) (live *secretData, ok bool) {
	now := m.opts.Clock.Now().UTC()

	m.secrets.UpdateOrDelete(key, func(cur *secretData) (*secretData, bool) {
		ok = cur.applyTransitions(now)
		live = cur

		return cur, ok
	})

	return live, ok
}

// edit applies fn to a live secret in one atomic step. The secret keeps its old
// value when fn fails.
func (m *Mock) edit(ctx context.Context, name string, fn func(sd *secretData) error) error {
	if _, err := m.find(ctx, name); err != nil {
		return err
	}

	found, err := m.secrets.Mutate(m.key(ctx, name), func(p **secretData) error { return fn(*p) })
	if !found {
		return m.notFound(ctx, name)
	}

	return err
}

// find is lookup returning the canonical NOT_FOUND error.
func (m *Mock) find(ctx context.Context, name string) (*secretData, error) {
	sd, ok := m.lookup(ctx, name)
	if !ok {
		return nil, m.notFound(ctx, name)
	}

	return sd, nil
}

func (m *Mock) notFound(ctx context.Context, name string) error {
	return errors.Newf(errors.NotFound, "Secret [%s/secrets/%s] not found.", scopeName(m.project(ctx)), name)
}

// CreateSecret creates a new secret with an initial value.
//
//nolint:gocritic // hugeParam: interface method signature cannot be changed.
func (m *Mock) CreateSecret(ctx context.Context, cfg driver.SecretConfig, value []byte) (*driver.SecretInfo, error) {
	if cfg.RequireReplication && cfg.Replication == nil {
		return nil, gcperr.Invalid("replication is required")
	}

	if err := checkReplicationKind(cfg.Replication); err != nil {
		return nil, err
	}

	if cfg.Name == "" {
		return nil, errors.New(errors.InvalidArgument, "secret name is required")
	}

	if !validSecretID(cfg.Name) {
		return nil, errors.Newf(errors.InvalidArgument,
			"invalid secret id %q: use 1-255 letters, digits, hyphens and underscores", cfg.Name)
	}

	if _, exists := m.lookup(ctx, cfg.Name); exists {
		return nil, errors.Newf(errors.AlreadyExists, "secret %q already exists", cfg.Name)
	}

	info, err := m.newInfo(ctx, &cfg)
	if err != nil {
		return nil, err
	}

	sd := &secretData{info: info.Clone()}

	// GCP's secrets.create makes an empty container: the first version is added
	// separately via addVersion. Only seed a version when a value is actually
	// supplied (the AWS-style create-with-value path); otherwise the secret has
	// zero versions and access(latest) fails until one is added, matching GCP.
	if len(value) > 0 {
		if err := checkPayload(value); err != nil {
			return nil, err
		}

		sd.appendVersion(value, info.CreatedAt)
	}

	if !m.secrets.SetIfAbsent(m.key(ctx, cfg.Name), sd) {
		return nil, errors.Newf(errors.AlreadyExists, "secret %q already exists", cfg.Name)
	}

	return info, nil
}

// newInfo builds and validates the metadata of a secret being created.
func (m *Mock) newInfo(ctx context.Context, cfg *driver.SecretConfig) (*driver.SecretInfo, error) {
	now := m.opts.Clock.Now().UTC()

	expireTime, err := resolveExpiry(now, cfg.TTL, cfg.ExpireTime)
	if err != nil {
		return nil, err
	}

	stamp := now.Format(time.RFC3339Nano)
	info := driver.SecretInfo{
		ID:                idgen.GenerateID("secret-"),
		Name:              cfg.Name,
		ResourceID:        idgen.GCPID(m.project(ctx), "secrets", cfg.Name),
		Description:       cfg.Description,
		CreatedAt:         stamp,
		UpdatedAt:         stamp,
		Tags:              maps.Clone(cfg.Tags),
		KMSKeyID:          cfg.KMSKeyID,
		Etag:              newEtag(),
		Replication:       cfg.Replication.Clone(),
		Annotations:       maps.Clone(cfg.Annotations),
		ExpireTime:        expireTime,
		Rotation:          cfg.Rotation.Clone(),
		Topics:            slices.Clone(cfg.Topics),
		VersionAliases:    maps.Clone(cfg.VersionAliases),
		VersionDestroyTTL: cfg.VersionDestroyTTL,
	}

	if err := validateMetadata(&info, true); err != nil {
		return nil, err
	}

	if err := checkSecretKey(m.project(ctx), info.KMSKeyID); err != nil {
		return nil, err
	}

	if err := validateRotation(now, info.Rotation, info.Topics); err != nil {
		return nil, err
	}

	return &info, nil
}

// appendVersion adds an enabled version that becomes "latest". The caller owns
// sd.
func (sd *secretData) appendVersion(value []byte, now string) {
	for i := range sd.versions {
		sd.versions[i].Current = false
	}

	data := make([]byte, len(value))
	copy(data, value)

	sd.verCounter++
	version := driver.SecretVersion{
		VersionID: strconv.Itoa(sd.verCounter),
		Value:     data,
		CreatedAt: now,
		Current:   true,
		State:     driver.VersionEnabled,
		Etag:      newEtag(),
	}

	sd.versions = append(sd.versions, version)
}

// DeleteSecret permanently removes a secret and all its versions. GCP Secret
// Manager's secrets.delete is a hard delete with no recovery window, so the same
// secretId is creatable again immediately.
func (m *Mock) DeleteSecret(ctx context.Context, name string) error {
	return m.DeleteSecretWithEtag(ctx, name, "")
}

// DeleteSecretWithEtag is DeleteSecret with an optional etag precondition.
func (m *Mock) DeleteSecretWithEtag(ctx context.Context, name, etag string) error {
	if _, err := m.find(ctx, name); err != nil {
		return err
	}

	var mismatch error

	// Checked and deleted under the store lock, like settle.
	m.secrets.UpdateOrDelete(m.key(ctx, name), func(cur *secretData) (*secretData, bool) {
		if etagMismatch(etag, cur.info.Etag) {
			mismatch = errors.NewReasonf(errors.FailedPrecondition, driver.GCPReasonEtagMismatch, "etag mismatch for secret %q", name)
		}

		return cur, mismatch != nil
	})

	return mismatch
}

// GetSecret retrieves secret metadata by name.
func (m *Mock) GetSecret(ctx context.Context, name string) (*driver.SecretInfo, error) {
	sd, err := m.find(ctx, name)
	if err != nil {
		return nil, err
	}

	result := sd.info.Clone()

	return &result, nil
}

// ListSecrets lists the secrets of the request project, or of every project
// under scope.AllProjects.
func (m *Mock) ListSecrets(ctx context.Context) ([]driver.SecretInfo, error) {
	all := m.secrets.All()
	project := m.project(ctx)
	every := scope.IsAllProjects(ctx)
	now := m.opts.Clock.Now().UTC()

	secrets := make([]driver.SecretInfo, 0, len(all))

	for key, sd := range all {
		if p, _, _ := scope.Split(key); !every && p != project {
			continue
		}

		if transitionDue(sd, now) {
			live, ok := m.settle(key)
			if !ok {
				continue
			}

			sd = live
		}

		secrets = append(secrets, sd.info.Clone())
	}

	return secrets, nil
}

// PutSecretValue stores a new version of a secret value.
func (m *Mock) PutSecretValue(ctx context.Context, name string, value []byte) (*driver.SecretVersion, error) {
	return m.AddSecretVersion(ctx, name, value, nil)
}

// AddSecretVersion stores a new version, verifying the optional CRC32C.
func (m *Mock) AddSecretVersion(ctx context.Context, name string, value []byte, crc *int64) (*driver.SecretVersion, error) {
	if _, err := m.find(ctx, name); err != nil {
		return nil, err
	}

	if err := checkPayload(value); err != nil {
		return nil, err
	}

	if crc != nil && *crc != int64(crc32.Checksum(value, crc32.MakeTable(crc32.Castagnoli))) {
		return nil, errors.New(errors.InvalidArgument, "payload data corrupted: dataCrc32c mismatch")
	}

	var added driver.SecretVersion

	if err := m.edit(ctx, name, func(sd *secretData) error {
		now := m.opts.Clock.Now().UTC().Format(time.RFC3339Nano)
		sd.appendVersion(value, now)

		latest := &sd.versions[len(sd.versions)-1]
		latest.ClientSpecifiedChecksum = crc != nil
		sd.info.UpdatedAt = now

		added = *latest
		added.Value = slices.Clone(value)

		return nil
	}); err != nil {
		return nil, err
	}

	return &added, nil
}

// GetSecretValue accesses a version's payload. An empty versionID means
// "latest". Only ENABLED versions can be accessed.
func (m *Mock) GetSecretValue(ctx context.Context, name, versionID string) (*driver.SecretVersion, error) {
	v, err := m.readVersion(ctx, name, versionID)
	if err != nil {
		return nil, err
	}

	if v.State != "" && v.State != driver.VersionEnabled {
		return nil, errors.Newf(errors.FailedPrecondition, "Secret Version %q is in %s state.", v.VersionID, v.State)
	}

	v.Value = append([]byte(nil), v.Value...)

	return v, nil
}

// GetSecretVersion returns a version's metadata, without its payload.
func (m *Mock) GetSecretVersion(ctx context.Context, name, versionID string) (*driver.SecretVersion, error) {
	v, err := m.readVersion(ctx, name, versionID)
	if err != nil {
		return nil, err
	}

	v.Value = nil

	return v, nil
}

// readVersion copies the version named by id, alias or "latest" (empty).
func (m *Mock) readVersion(ctx context.Context, name, versionID string) (*driver.SecretVersion, error) {
	sd, err := m.find(ctx, name)
	if err != nil {
		return nil, err
	}

	v, ok := findVersion(sd, resolveAlias(sd, versionID))
	if !ok {
		if versionID == "" {
			versionID = latestAlias
		}

		return nil, errors.Newf(errors.NotFound, "Secret Version [%s] of secret %q not found.", versionID, name)
	}

	result := *v

	return &result, nil
}

// ListSecretVersions lists all versions of a secret.
func (m *Mock) ListSecretVersions(ctx context.Context, name string) ([]driver.SecretVersion, error) {
	sd, err := m.find(ctx, name)
	if err != nil {
		return nil, err
	}

	versions := make([]driver.SecretVersion, len(sd.versions))
	for i := range sd.versions {
		// Project metadata only: the payload is omitted from list results.
		versions[i] = sd.versions[i]
		versions[i].Value = nil
	}

	return versions, nil
}
