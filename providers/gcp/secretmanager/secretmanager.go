// Package secretmanager provides an in-memory mock implementation of GCP Secret Manager.
package secretmanager

import (
	"context"
	"fmt"
	"hash/crc32"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/idgen"
	"github.com/stackshy/cloudemu/v2/internal/memstore"
	"github.com/stackshy/cloudemu/v2/internal/projectctx"
	"github.com/stackshy/cloudemu/v2/services/secrets/driver"
)

// Compile-time check that Mock implements driver.Secrets.
var _ driver.Secrets = (*Mock)(nil)

type secretData struct {
	info       driver.SecretInfo
	versions   []driver.SecretVersion
	verCounter int                  // monotonic version-number allocator (GCP numbers versions 1,2,3…)
	iam        *driver.GCPIAMPolicy // stored IAM policy; nil until first set
	mu         sync.RWMutex
}

// newEtag returns a fresh opaque optimistic-concurrency tag.
func newEtag() string {
	return idgen.GenerateID("etag-")
}

func copyMap(m map[string]string) map[string]string {
	if m == nil {
		return nil
	}

	out := make(map[string]string, len(m))
	for k, v := range m {
		out[k] = v
	}

	return out
}

func copySlice(s []string) []string {
	if s == nil {
		return nil
	}

	out := make([]string, len(s))
	copy(out, s)

	return out
}

func cloneReplication(rep *driver.GCPReplication) *driver.GCPReplication {
	if rep == nil {
		return nil
	}

	out := &driver.GCPReplication{Automatic: rep.Automatic, AutomaticKMSKeyName: rep.AutomaticKMSKeyName}
	if len(rep.UserManaged) > 0 {
		out.UserManaged = make([]driver.GCPReplica, len(rep.UserManaged))
		copy(out.UserManaged, rep.UserManaged)
	}

	return out
}

func cloneRotation(rot *driver.GCPRotation) *driver.GCPRotation {
	if rot == nil {
		return nil
	}

	clone := *rot

	return &clone
}

// resolveAlias maps a version alias to its target version id, leaving numeric
// ids and "" (current) untouched. Caller holds sd.mu.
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
}

// New creates a new Secret Manager mock with the given configuration options.
func New(opts *config.Options) *Mock {
	return &Mock{
		secrets: memstore.New[*secretData](),
		opts:    opts,
	}
}

// project is the request project, or the configured default when none is
// stamped.
func (m *Mock) project(ctx context.Context) string {
	return projectctx.ProjectOr(ctx, m.opts.ProjectID)
}

// splitScope splits a store scope into its project and, for the regional
// secrets kept under "{project}@{location}", its location. A project id never
// contains "@".
func splitScope(scope string) (project, location string) {
	project, location, _ = strings.Cut(scope, "@")

	return project, location
}

// scopeName is the resource name of the parent that a store scope stands for.
func scopeName(scope string) string {
	project, location := splitScope(scope)
	if location == "" {
		return "projects/" + project
	}

	return "projects/" + project + "/locations/" + location
}

// key is the store key of secret name in the request project.
func (m *Mock) key(ctx context.Context, name string) string {
	return projectctx.Key(m.project(ctx), name)
}

// lookup returns a live secret, first applying time-driven transitions: an
// expired secret is deleted and a due delayed destruction is carried out.
func (m *Mock) lookup(ctx context.Context, name string) (*secretData, bool) {
	key := m.key(ctx, name)

	sd, ok := m.secrets.Get(key)
	if !ok {
		return nil, false
	}

	if !m.settle(sd) {
		return m.purge(key)
	}

	return sd, true
}

// purge deletes the secret at key if it is still expired when checked under the
// store lock, so one recreated or extended meanwhile survives and is returned.
func (m *Mock) purge(key string) (live *secretData, ok bool) {
	m.secrets.UpdateOrDelete(key, func(cur *secretData) (*secretData, bool) {
		if ok = m.settle(cur); ok {
			live = cur
		}

		return cur, ok
	})

	return live, ok
}

// find is lookup returning the canonical NOT_FOUND error.
func (m *Mock) find(ctx context.Context, name string) (*secretData, error) {
	sd, ok := m.lookup(ctx, name)
	if !ok {
		return nil, errors.Newf(errors.NotFound, "Secret [%s/secrets/%s] not found.",
			scopeName(m.project(ctx)), name)
	}

	return sd, nil
}

// CreateSecret creates a new secret with an initial value.
//
//nolint:gocritic // hugeParam: interface method signature cannot be changed.
func (m *Mock) CreateSecret(ctx context.Context, cfg driver.SecretConfig, value []byte) (*driver.SecretInfo, error) {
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

	sd := &secretData{info: *info}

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

	result := *info

	return &result, nil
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
		Tags:              copyMap(cfg.Tags),
		KMSKeyID:          cfg.KMSKeyID,
		Etag:              newEtag(),
		Replication:       cloneReplication(cfg.Replication),
		Annotations:       copyMap(cfg.Annotations),
		ExpireTime:        expireTime,
		Rotation:          cloneRotation(cfg.Rotation),
		Topics:            copySlice(cfg.Topics),
		VersionAliases:    copyMap(cfg.VersionAliases),
		VersionDestroyTTL: cfg.VersionDestroyTTL,
	}

	if err := validateMetadata(&info); err != nil {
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

// appendVersion adds an enabled version that becomes "latest". Caller holds
// sd.mu or owns sd exclusively.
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

	// Checked and deleted under the store lock, like purge.
	m.secrets.UpdateOrDelete(m.key(ctx, name), func(cur *secretData) (*secretData, bool) {
		cur.mu.RLock()
		defer cur.mu.RUnlock()

		if etagMismatch(etag, cur.info.Etag) {
			mismatch = &driver.GCPSecretPreconditionError{Message: fmt.Sprintf("etag mismatch for secret %q", name)}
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

	sd.mu.RLock()
	defer sd.mu.RUnlock()

	result := sd.info

	return &result, nil
}

// ListSecrets lists the secrets of the request project, or of every project
// under projectctx.AllProjects.
func (m *Mock) ListSecrets(ctx context.Context) ([]driver.SecretInfo, error) {
	all := m.secrets.All()
	project := m.project(ctx)
	every := projectctx.IsAllProjects(ctx)

	secrets := make([]driver.SecretInfo, 0, len(all))

	for key, sd := range all {
		if p, _, _ := projectctx.Split(key); !every && p != project {
			continue
		}

		if !m.settle(sd) {
			live, ok := m.purge(key)
			if !ok {
				continue
			}

			sd = live
		}

		sd.mu.RLock()
		secrets = append(secrets, sd.info)
		sd.mu.RUnlock()
	}

	return secrets, nil
}

// PutSecretValue stores a new version of a secret value.
func (m *Mock) PutSecretValue(ctx context.Context, name string, value []byte) (*driver.SecretVersion, error) {
	return m.AddSecretVersion(ctx, name, value, nil)
}

// AddSecretVersion stores a new version, verifying the optional CRC32C.
func (m *Mock) AddSecretVersion(ctx context.Context, name string, value []byte, crc *int64) (*driver.SecretVersion, error) {
	sd, err := m.find(ctx, name)
	if err != nil {
		return nil, err
	}

	if err := checkPayload(value); err != nil {
		return nil, err
	}

	if crc != nil && *crc != int64(crc32.Checksum(value, crc32.MakeTable(crc32.Castagnoli))) {
		return nil, errors.New(errors.InvalidArgument, "payload data corrupted: dataCrc32c mismatch")
	}

	sd.mu.Lock()
	defer sd.mu.Unlock()

	now := m.opts.Clock.Now().UTC().Format(time.RFC3339Nano)
	sd.appendVersion(value, now)

	added := &sd.versions[len(sd.versions)-1]
	added.ClientSpecifiedChecksum = crc != nil
	sd.info.UpdatedAt = now

	result := *added

	return &result, nil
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

	sd.mu.RLock()
	defer sd.mu.RUnlock()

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

	sd.mu.RLock()
	defer sd.mu.RUnlock()

	versions := make([]driver.SecretVersion, len(sd.versions))
	for i := range sd.versions {
		// Project metadata only: the payload is omitted from list results.
		versions[i] = sd.versions[i]
		versions[i].Value = nil
	}

	return versions, nil
}
