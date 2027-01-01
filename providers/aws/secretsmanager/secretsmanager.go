// Package secretsmanager provides an in-memory mock implementation of AWS Secrets Manager.
package secretsmanager

import (
	"bytes"
	"context"
	stderrors "errors"
	"fmt"
	"regexp"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/idgen"
	"github.com/stackshy/cloudemu/v2/internal/memstore"
	"github.com/stackshy/cloudemu/v2/providers/aws/kmscrypto"
	kmsdriver "github.com/stackshy/cloudemu/v2/services/kms/driver"
	"github.com/stackshy/cloudemu/v2/services/secrets/driver"
)

// The driver interfaces Mock implements.
var (
	_ driver.Secrets          = (*Mock)(nil)
	_ driver.SecretUpdater    = (*Mock)(nil)
	_ driver.SecretVersions   = (*Mock)(nil)
	_ driver.SecretPolicies   = (*Mock)(nil)
	_ driver.SecretReplicator = (*Mock)(nil)
	_ driver.SecretPageLister = (*Mock)(nil)
)

type secretData struct {
	info     driver.SecretInfo
	versions []driver.SecretVersion
	// stages maps a staging label (AWSCURRENT/AWSPREVIOUS/AWSPENDING/custom) to
	// the version id that currently carries it. AWS attaches each label to at
	// most one version, so this is the authoritative per-secret staging index;
	// SecretVersion.Current is kept in sync as a derived convenience for the
	// portable read path.
	stages    map[string]string
	deletedAt time.Time
	// recoveryWindow is the number of days between the delete request and the
	// scheduled deletion date, captured from DeleteSecret's RecoveryWindowInDays.
	recoveryWindow int
	// resourcePolicy is the JSON resource-based policy attached to the secret
	// (PutResourcePolicy); empty when none is set.
	resourcePolicy string
	// rotationEnabled mirrors DescribeSecret's RotationEnabled: set true by
	// RotateSecret, cleared by CancelRotateSecret. The configured
	// rotationLambdaARN/rotationRules are left in place across a cancel, matching
	// real Secrets Manager, so a later RotateSecret can re-enable rotation
	// without re-supplying them.
	rotationEnabled bool
	// rotationLambdaARN is the Lambda function ARN configured via RotateSecret.
	// The emulator does not invoke it (no rotation Lambda runtime); it is stored
	// and echoed for DescribeSecret/ListSecrets parity.
	rotationLambdaARN string
	rotationRules     driver.SecretRotationRules
	// rotationConfiguredAt is the time rotation was last (re)configured, the
	// NextRotationDate baseline before any rotation has actually run.
	rotationConfiguredAt time.Time
	// lastRotatedDate is the time RotateSecret last actually advanced the
	// version (zero when the secret has never been rotated, including when
	// rotation was only configured with RotateImmediately=false).
	lastRotatedDate time.Time
}

// editSecret runs fn on a clone of sd's stored secret under the store's lock;
// the clone replaces the stored secret when fn succeeds. A stored secret is
// never edited in place.
func (m *Mock) editSecret(sd *secretData, fn func(*secretData) error) error {
	name := sd.info.Name

	found, err := m.secrets.Mutate(name, func(p **secretData) error { return fn(*p) })
	if !found {
		return errors.Newf(errors.NotFound, "secret %q not found", name)
	}

	return err
}

// DeleteSecret recovery-window bounds, matching the real service.
const (
	minRecoveryWindowDays     = 7
	maxRecoveryWindowDays     = 30
	defaultRecoveryWindowDays = 30
)

// msgMarkedForDeletion is real Secrets Manager's InvalidRequestException message
// for an operation on a secret that is scheduled for deletion. AWS documents it
// as the error GetSecretValue writes to CloudTrail for such a secret
// (https://docs.aws.amazon.com/secretsmanager/latest/userguide/monitoring_cloudwatch_deleted-secrets.html
// filters on "*secret because it was marked for deletion*").
const msgMarkedForDeletion = "You can't perform this operation on the secret because it was marked for deletion."

// msgCreateScheduledForDeletion is real Secrets Manager's InvalidRequestException
// message for CreateSecret reusing the name of a secret scheduled for deletion
// (quoted in https://repost.aws/knowledge-center/delete-secrets-manager-secret).
const msgCreateScheduledForDeletion = "You can't create this secret because a secret with this name is already " +
	"scheduled for deletion."

// defaultKMSKey is the AWS-managed key Secrets Manager uses to encrypt a secret
// whose CreateSecret request omitted KmsKeyId.
const defaultKMSKey = "alias/aws/secretsmanager"

// KMSCrypto is the KMS seam Secrets Manager uses. DescribeKey validates that an
// explicit KmsKeyId names a real key (rejecting a dangling reference, as real
// Secrets Manager does); Encrypt/Decrypt route the secret value through real KMS
// so its at-rest form is genuine ciphertext and a disabled/deleted key makes the
// read fail. The kmscrypto.Envelope adapter satisfies it.
type KMSCrypto interface {
	DescribeKey(ctx context.Context, keyID string) (*kmsdriver.KeyMetadata, error)
	Encrypt(ctx context.Context, keyID string, plaintext []byte) ([]byte, error)
	Decrypt(ctx context.Context, ciphertext []byte) ([]byte, error)
}

// Mock is an in-memory mock implementation of the AWS Secrets Manager service.
type Mock struct {
	secrets *memstore.Store[*secretData]
	// kmsCrypto, when wired via SetKMSCrypto, validates a caller-supplied KmsKeyId
	// against KMS and encrypts stored secret values through it. Nil leaves the
	// reference unchecked and stores values in the clear (library fallback).
	kmsCrypto KMSCrypto
	opts      *config.Options

	writes *memstore.Counter // of the whole state, for Generation
}

// New creates a new Secrets Manager mock with the given configuration options.
func New(opts *config.Options) *Mock {
	writes := memstore.NewCounter()
	counted := memstore.WithCounter(writes)

	return &Mock{
		writes:  writes,
		secrets: memstore.New[*secretData](counted),
		opts:    opts,
	}
}

// SetKMSCrypto wires the KMS backend so a KmsKeyId passed to CreateSecret is
// validated to exist and stored secret values are encrypted through real KMS.
func (m *Mock) SetKMSCrypto(c KMSCrypto) {
	m.kmsCrypto = c
}

// encrypt seals a secret value under kmsKeyID (empty selects the default
// aws/secretsmanager managed key). With no KMS wired it returns the value
// unchanged, the library plaintext fallback.
func (m *Mock) encrypt(ctx context.Context, kmsKeyID string, plaintext []byte) ([]byte, error) {
	if m.kmsCrypto == nil {
		stored := make([]byte, len(plaintext))
		copy(stored, plaintext)

		return stored, nil
	}

	keyRef := kmsKeyID
	if keyRef == "" {
		keyRef = defaultKMSKey
	}

	// Only a key-state failure is EncryptionFailure; other KMS errors (e.g. an
	// unknown key) keep their own mapping, as real Secrets Manager validates
	// the key reference separately from sealing the value.
	stored, err := m.kmsCrypto.Encrypt(ctx, keyRef, plaintext)
	if err != nil && isKeyStateErr(err) {
		return nil, fmt.Errorf("%w: %w", driver.ErrEncryptionFailure, err)
	}

	return stored, err
}

// decrypt reverses encrypt. With no KMS wired the stored bytes are already
// plaintext. Any KMS failure here (disabled, pending deletion or deleted key)
// is DecryptionFailure: the stored value exists but can no longer be opened.
func (m *Mock) decrypt(ctx context.Context, stored []byte) ([]byte, error) {
	if m.kmsCrypto == nil {
		return stored, nil
	}

	plaintext, err := m.kmsCrypto.Decrypt(ctx, stored)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", driver.ErrDecryptionFailure, err)
	}

	return plaintext, nil
}

// isKeyStateErr reports whether a KMS error means the key exists but is in a
// state (disabled, pending deletion) that forbids cryptographic use.
func isKeyStateErr(err error) bool {
	return stderrors.Is(err, kmsdriver.ErrKeyDisabled) || stderrors.Is(err, kmsdriver.ErrKeyInvalidState)
}

// decryptVersion decrypts a copied version's Value in place, so every read path
// returns plaintext. A KMS failure (disabled/deleted key) surfaces here.
func (m *Mock) decryptVersion(ctx context.Context, v *driver.SecretVersion) (*driver.SecretVersion, error) {
	plaintext, err := m.decrypt(ctx, v.Value)
	if err != nil {
		return nil, err
	}

	v.Value = plaintext

	return v, nil
}

// maxSecretNameLen is the longest secret name.
const maxSecretNameLen = 512

// secretNamePattern is the set of names a caller can choose. An AWS service
// creates its own secrets with names that contain "!".
var secretNamePattern = regexp.MustCompile(`^[A-Za-z0-9/_+=.@-]+$`)

// CreateSecret creates a new secret with an initial value.
//
//nolint:gocritic // hugeParam: cfg matches the driver.Secrets interface signature.
func (m *Mock) CreateSecret(ctx context.Context, cfg driver.SecretConfig, value []byte) (*driver.SecretInfo, error) {
	if cfg.OwningService == "" && (len(cfg.Name) > maxSecretNameLen || !secretNamePattern.MatchString(cfg.Name)) {
		return nil, errors.NewReasonf(errors.InvalidArgument,
			"ValidationException", "Invalid name. Use 1-%d characters: letters, digits, and /_+=.@-.", maxSecretNameLen)
	}

	if cfg.Name == "" {
		return nil, errors.New(errors.InvalidArgument, "secret name is required")
	}

	// A customer-supplied KmsKeyId must reference a key that exists; real Secrets
	// Manager rejects an unknown key with InvalidParameterException rather than
	// storing a dangling reference. AWS-managed aliases such as
	// alias/aws/secretsmanager always exist, so they skip the check.
	if err := m.validateKMSKey(ctx, cfg.KMSKeyID); err != nil {
		return nil, err
	}

	if existing, ok := m.secrets.Get(cfg.Name); ok {
		return m.createSecretConflict(ctx, existing, cfg, value)
	}

	// AddReplicaRegions is validated before anything is stored, so a bad replica
	// list leaves no half-created secret behind.
	replicas, err := m.initialReplicas(cfg.AddReplicaRegions)
	if err != nil {
		return nil, err
	}

	now := m.opts.Clock.Now().UTC().Format(time.RFC3339)
	// The ARN resource segment ends with a fresh random 6-char suffix
	// (:secret:<name>-<suffix>), matching real Secrets Manager: a secret deleted
	// and recreated under the same name gets a different ARN, so a reference to
	// the old ARN never resolves to the new secret. resolveSecretID on the wire
	// side strips it, so lookups by the friendly name still resolve.
	suffix := idgen.SecretARNSuffix()
	arn := idgen.AWSARN("secretsmanager", m.opts.Region, m.opts.AccountID, "secret:"+cfg.Name+"-"+suffix)

	tags := make(map[string]string, len(cfg.Tags))
	for k, v := range cfg.Tags {
		tags[k] = v
	}

	info := driver.SecretInfo{
		ID:          idgen.GenerateID("secret-"),
		Name:        cfg.Name,
		ResourceID:  arn,
		Description: cfg.Description,
		CreatedAt:   now,
		UpdatedAt:   now,
		Tags:        tags,
		KMSKeyID:    cfg.KMSKeyID,
		// The secret's home Region; replicas (if any) are listed separately.
		PrimaryRegion:     m.opts.Region,
		ReplicationStatus: replicas,
	}

	sd := &secretData{info: info, stages: map[string]string{}}

	// SecretString/SecretBinary are optional on CreateSecret. Real Secrets Manager
	// creates an initial version (carrying AWSCURRENT) only when a value is
	// supplied; a metadata-only secret has no versions until PutSecretValue adds
	// one. This matters for the common Terraform pattern, where
	// aws_secretsmanager_secret creates the secret with no value and a separate
	// aws_secretsmanager_secret_version adds the first version. Creating a phantom
	// empty version here would demote that first real version's predecessor to a
	// spurious AWSPREVIOUS.
	if value != nil {
		if err := m.seedInitialVersion(ctx, sd, cfg, value, now); err != nil {
			return nil, err
		}
	}

	m.secrets.Set(cfg.Name, sd)

	result := info

	return &result, nil
}

// validateKMSKey checks that a customer-supplied KmsKeyId names a key that
// exists. Empty ids, AWS-managed aliases and a mock without KMS wired pass.
func (m *Mock) validateKMSKey(ctx context.Context, keyID string) error {
	if _, managed := kmscrypto.ReservedAlias(keyID); keyID == "" || managed || m.kmsCrypto == nil {
		return nil
	}

	if _, err := m.kmsCrypto.DescribeKey(ctx, keyID); err != nil {
		return errors.Newf(errors.InvalidArgument, "KMS key %q does not exist or is not accessible", keyID)
	}

	return nil
}

// seedInitialVersion appends the CreateSecret initial version to a freshly built
// secret and gives it the AWSCURRENT label. The version id is the caller's
// ClientRequestToken when set (AWS reuses it as the version id), else a fresh
// UUID.
//
//nolint:gocritic // hugeParam: cfg matches the CreateSecret call site.
func (m *Mock) seedInitialVersion(
	ctx context.Context, sd *secretData, cfg driver.SecretConfig, value []byte, now string,
) error {
	stored, err := m.encrypt(ctx, cfg.KMSKeyID, value)
	if err != nil {
		return err
	}

	versionID := cfg.ClientRequestToken
	if versionID == "" {
		versionID = idgen.UUID()
	}

	sd.versions = []driver.SecretVersion{{
		VersionID: versionID,
		Value:     stored,
		CreatedAt: now,
		Current:   true,
	}}
	sd.stages[stageCurrent] = versionID

	return nil
}

// createSecretConflict handles CreateSecret when a secret already exists under
// cfg.Name: a retry sharing the same ClientRequestToken and content as the
// existing secret's initial version is an idempotent no-op (see
// idempotentCreateSecret); otherwise it reports the name collision, as
// FailedPrecondition when the existing secret is scheduled for deletion and
// AlreadyExists otherwise.
func (m *Mock) createSecretConflict(
	ctx context.Context, existing *secretData, cfg driver.SecretConfig, value []byte, //nolint:gocritic // hugeParam
) (*driver.SecretInfo, error) {
	scheduledForDeletion := !existing.deletedAt.IsZero()

	// A retry of this same CreateSecret call, the same ClientRequestToken
	// naming the secret's already-created initial version, is a no-op that
	// returns the existing secret rather than erroring, matching real Secrets
	// Manager's SDK-retry-safety contract (the whole reason a client token
	// exists: a lost response must not turn a successful create into a hard
	// failure on retry).
	if !scheduledForDeletion && cfg.ClientRequestToken != "" {
		if ver, found := existing.versionByID(cfg.ClientRequestToken); found {
			return m.idempotentCreateSecret(ctx, existing, ver, value)
		}
	}

	if scheduledForDeletion {
		return nil, errors.New(errors.FailedPrecondition, msgCreateScheduledForDeletion)
	}

	return nil, errors.Newf(errors.AlreadyExists, "secret %q already exists", cfg.Name)
}

// idempotentCreateSecret handles a CreateSecret call whose ClientRequestToken
// names a version that already exists on the secret found under the requested
// name (i.e. a retried CreateSecret): with identical content it returns the
// existing secret unchanged (idempotent no-op); with different content the
// existing version can't be modified in place, so it reports the same
// AlreadyExists a plain name collision would.
func (m *Mock) idempotentCreateSecret(
	ctx context.Context, existing *secretData, ver *driver.SecretVersion, value []byte,
) (*driver.SecretInfo, error) {
	existingPlain, err := m.decrypt(ctx, ver.Value)
	if err != nil {
		return nil, err
	}

	if !bytes.Equal(existingPlain, value) {
		return nil, errors.Newf(errors.AlreadyExists, "secret %q already exists", existing.info.Name)
	}

	result := existing.info

	return &result, nil
}

// DeleteSecret soft-deletes a secret by name, scheduling it for deletion after
// the default recovery window. It satisfies the portable driver; the AWS wire
// layer uses DeleteSecretWithOptions to honor RecoveryWindowInDays and
// ForceDeleteWithoutRecovery.
func (m *Mock) DeleteSecret(ctx context.Context, name string) error {
	_, _, err := m.DeleteSecretWithOptions(ctx, name, nil, false)

	return err
}

// DeleteSecretWithOptions is the AWS DeleteSecret surface. A nil recoveryWindow
// applies the 30-day default; ForceDeleteWithoutRecovery removes the secret
// permanently (no recovery window, unrecoverable). It returns the deleted
// secret's metadata plus the scheduled DeletionDate (RFC3339). Passing both a
// recovery window and force, or a window outside 7-30, is rejected.
func (m *Mock) DeleteSecretWithOptions(
	_ context.Context, name string, recoveryWindow *int64, force bool,
) (*driver.SecretInfo, string, error) {
	if force && recoveryWindow != nil {
		return nil, "", errors.New(errors.InvalidArgument,
			"RecoveryWindowInDays can't be used together with ForceDeleteWithoutRecovery")
	}

	window := defaultRecoveryWindowDays

	if recoveryWindow != nil {
		if *recoveryWindow < minRecoveryWindowDays || *recoveryWindow > maxRecoveryWindowDays {
			return nil, "", errors.New(errors.InvalidArgument,
				"RecoveryWindowInDays must be between 7 and 30 days")
		}

		window = int(*recoveryWindow)
	}

	sd, ok := m.secrets.Get(name)
	if !ok {
		return nil, "", errors.Newf(errors.NotFound, "secret %q not found", name)
	}

	now := m.opts.Clock.Now().UTC()

	// The replica check and the delete happen in one edit of the stored
	// secret, so a concurrent ReplicateSecretToRegions (which refuses a secret
	// marked for deletion) can't slip in between them.
	var info driver.SecretInfo

	err := m.editSecret(sd, func(cur *secretData) error {
		// Real Secrets Manager refuses to delete a primary secret that still
		// has replicas: they must be removed with RemoveRegionsFromReplication
		// first
		// (https://docs.aws.amazon.com/secretsmanager/latest/apireference/API_DeleteSecret.html).
		if len(cur.info.ReplicationStatus) > 0 {
			return errors.New(errors.FailedPrecondition,
				"You can't delete a primary secret that is replicated to other Regions. "+
					"Remove the replicas with RemoveRegionsFromReplication first.")
		}

		if !force && !cur.deletedAt.IsZero() {
			return errors.New(errors.FailedPrecondition, msgMarkedForDeletion)
		}

		// A forced delete marks the secret deleted before the store removal
		// below, so any call that reads it in between sees it as gone.
		cur.deletedAt = now

		if !force {
			cur.recoveryWindow = window
			m.touch(cur)
		}

		info = cur.info

		return nil
	})
	if err != nil {
		return nil, "", err
	}

	if force {
		m.secrets.Delete(name)

		return &info, now.Format(time.RFC3339), nil
	}

	return &info, now.AddDate(0, 0, window).Format(time.RFC3339), nil
}

// GetSecret retrieves secret metadata by name.
func (m *Mock) GetSecret(_ context.Context, name string) (*driver.SecretInfo, error) {
	sd, ok := m.secrets.Get(name)
	if !ok {
		return nil, errors.Newf(errors.NotFound, "secret %q not found", name)
	}

	if !sd.deletedAt.IsZero() {
		return nil, errors.New(errors.FailedPrecondition, msgMarkedForDeletion)
	}

	result := sd.info

	return &result, nil
}

// ListSecrets lists all secrets, excluding soft-deleted ones.
func (m *Mock) ListSecrets(ctx context.Context) ([]driver.SecretInfo, error) {
	return m.ListSecretsWithOptions(ctx, false)
}

// ListSecretsWithOptions is the AWS ListSecrets surface: secrets scheduled for
// deletion are excluded unless includePlannedDeletion is set, matching the
// IncludePlannedDeletion request flag.
func (m *Mock) ListSecretsWithOptions(_ context.Context, includePlannedDeletion bool) ([]driver.SecretInfo, error) {
	all := m.secrets.All()

	secrets := make([]driver.SecretInfo, 0, len(all))

	for _, sd := range all {
		if includePlannedDeletion || sd.deletedAt.IsZero() {
			secrets = append(secrets, sd.info)
		}
	}

	return secrets, nil
}

// PutSecretValue stores a new version of a secret value and promotes it to
// AWSCURRENT. It is the shared cross-cloud append-a-version path; the AWS wire
// layer uses PutSecretValueStaged to honor ClientRequestToken and VersionStages.
func (m *Mock) PutSecretValue(ctx context.Context, name string, value []byte) (*driver.SecretVersion, error) {
	return m.PutSecretValueStaged(ctx, name, value, "", nil)
}

// PutSecretValueStaged stores a new secret version honoring the AWS
// ClientRequestToken/VersionStages semantics:
//   - clientRequestToken, when set, becomes the new version's id. Reusing it with
//     identical content is an idempotent no-op (the existing version is returned);
//     reusing it with different content is ResourceExistsException.
//   - versionStages, when non-empty, are the exact labels the new version takes,
//     and AWSCURRENT is NOT implied, so staging a candidate as [AWSPENDING]
//     leaves the prior AWSCURRENT untouched. An empty versionStages promotes the
//     new version to AWSCURRENT (demoting the prior current to AWSPREVIOUS).
func (m *Mock) PutSecretValueStaged(
	ctx context.Context, name string, value []byte, clientRequestToken string, versionStages []string,
) (*driver.SecretVersion, error) {
	if len(value) == 0 {
		return nil, errors.New(errors.InvalidArgument, "You must provide a value for either SecretString or SecretBinary")
	}

	sd, ok := m.secrets.Get(name)
	if !ok {
		return nil, errors.Newf(errors.NotFound, "secret %q not found", name)
	}

	if !sd.deletedAt.IsZero() {
		return nil, errors.New(errors.FailedPrecondition, msgMarkedForDeletion)
	}

	if clientRequestToken != "" {
		if existing, dup := sd.versionByID(clientRequestToken); dup {
			return m.reusedTokenVersion(ctx, existing, value, clientRequestToken)
		}
	}

	// KMS runs before the edit, outside the store's lock.
	stored, err := m.encrypt(ctx, sd.info.KMSKeyID, value)
	if err != nil {
		return nil, err
	}

	versionID := clientRequestToken
	if versionID == "" {
		versionID = idgen.UUID()
	}

	var result *driver.SecretVersion

	err = m.editSecret(sd, func(cur *secretData) error {
		if !cur.deletedAt.IsZero() {
			return errors.New(errors.FailedPrecondition, msgMarkedForDeletion)
		}

		if _, dup := cur.versionByID(versionID); dup {
			return errors.Newf(errors.AlreadyExists,
				"a version with ClientRequestToken %q already exists with different content", versionID)
		}

		now := m.opts.Clock.Now().UTC().Format(time.RFC3339)
		cur.versions = append(cur.versions, driver.SecretVersion{
			VersionID: versionID,
			Value:     stored,
			CreatedAt: now,
		})
		cur.applyStages(versionID, versionStages)
		cur.info.UpdatedAt = now

		v, _ := cur.versionByID(versionID)
		result = copyVersion(v)

		return nil
	})
	if err != nil {
		return nil, err
	}

	return result, nil
}

// reusedTokenVersion enforces ClientRequestToken idempotency: same token + same
// content returns the existing version unchanged; same token + different content
// is ResourceExistsException. The comparison is on plaintext. The stored value
// is ciphertext whose bytes differ per write even for identical content.
func (m *Mock) reusedTokenVersion(
	ctx context.Context, existing *driver.SecretVersion, value []byte, token string,
) (*driver.SecretVersion, error) {
	existingPlain, err := m.decrypt(ctx, existing.Value)
	if err != nil {
		return nil, err
	}

	if bytes.Equal(existingPlain, value) {
		return copyVersion(existing), nil
	}

	return nil, errors.Newf(errors.AlreadyExists,
		"a version with ClientRequestToken %q already exists with different content", token)
}

// GetSecretValue retrieves a secret value. Empty versionID returns the current
// version. The stored value is decrypted through KMS; a secret whose KMS key was
// later disabled or deleted fails here with the KMS error, as in real AWS.
func (m *Mock) GetSecretValue(ctx context.Context, name, versionID string) (*driver.SecretVersion, error) {
	sd, ok := m.secrets.Get(name)
	if !ok {
		return nil, errors.Newf(errors.NotFound, "secret %q not found", name)
	}

	if !sd.deletedAt.IsZero() {
		return nil, errors.New(errors.FailedPrecondition, msgMarkedForDeletion)
	}

	for i := range sd.versions {
		v := &sd.versions[i]
		if (versionID == "" && v.Current) || v.VersionID == versionID {
			return m.retrieveVersion(ctx, sd, v)
		}
	}

	return nil, errors.Newf(errors.NotFound, "version %q not found for secret %q", versionID, name)
}

// ListSecretVersions lists all versions of a secret.
func (m *Mock) ListSecretVersions(_ context.Context, name string) ([]driver.SecretVersion, error) {
	sd, ok := m.secrets.Get(name)
	if !ok {
		return nil, errors.Newf(errors.NotFound, "secret %q not found", name)
	}

	if !sd.deletedAt.IsZero() {
		return nil, errors.New(errors.FailedPrecondition, msgMarkedForDeletion)
	}

	versions := make([]driver.SecretVersion, len(sd.versions))
	for i, v := range sd.versions {
		versions[i] = driver.SecretVersion{
			VersionID: v.VersionID,
			CreatedAt: v.CreatedAt,
			Current:   v.Current,
		}
	}

	return versions, nil
}
