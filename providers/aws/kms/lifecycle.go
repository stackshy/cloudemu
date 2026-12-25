package kms

import (
	"context"
	"crypto/rand"
	"strings"
	"time"

	"github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/regionctx"
	"github.com/stackshy/cloudemu/v2/services/kms/driver"
)

const symmetricKeyBytes = 32 // AES-256

// CreateKey creates a customer master key, generating its material.
//
//nolint:gocritic // in is the public CreateKey input, taken by value to match the driver API
func (m *Mock) CreateKey(ctx context.Context, in driver.CreateKeyInput) (*driver.KeyMetadata, error) {
	usage := in.KeyUsage
	if usage == "" {
		usage = driver.UsageEncryptDecrypt
	}

	spec := in.KeySpec
	if spec == "" {
		spec = driver.SpecSymmetricDefault
	}

	if err := validateSpec(spec); err != nil {
		return nil, err
	}

	if err := validateSpecUsage(spec, usage); err != nil {
		return nil, err
	}

	if err := validateTags(in.Tags); err != nil {
		return nil, err
	}

	origin := in.Origin
	if origin == "" {
		origin = driver.OriginAWSKMS
	}

	// Keys placed in a custom key store are checked (and inserted) under the
	// store lock, so a concurrent DeleteCustomKeyStore can't miss them.
	m.cksMu.Lock()
	defer m.cksMu.Unlock()

	store, err := m.customKeyStoreForNewKey(&in, origin, spec, usage)
	if err != nil {
		return nil, err
	}

	id := newKeyID(in.MultiRegion)
	now := m.now()

	kd := &keyData{
		meta: driver.KeyMetadata{
			KeyID:        id,
			ARN:          m.keyARN(ctx, id),
			AWSAccountID: m.opts.AccountID,
			Description:  in.Description,
			Enabled:      true,
			KeyUsage:     usage,
			KeyState:     driver.StateEnabled,
			KeySpec:      spec,
			Origin:       origin,
			KeyManager:   driver.ManagerCustomer,
			MultiRegion:  in.MultiRegion,
			CreationDate: now,
		},
		tags:     copyTags(in.Tags),
		policies: map[string]string{driver.DefaultPolicyName: defaultKeyPolicy(in.Policy, m.opts.AccountID)},
	}

	setDerivedMetadata(&kd.meta, store, in.XksKeyID)

	if in.MultiRegion {
		kd.meta.MultiRegionKeyType = "PRIMARY"
		kd.meta.PrimaryRegion = regionctx.RegionOr(ctx, m.opts.Region)
	}

	if err := populateKeyMaterial(kd, spec, origin); err != nil {
		return nil, err
	}

	m.keys.Set(id, kd)

	out := kd.meta

	return &out, nil
}

// setDerivedMetadata fills the algorithm lists KMS advertises for the key's
// spec+usage and, for a key in a custom key store, its store placement.
func setDerivedMetadata(md *driver.KeyMetadata, store *driver.CustomKeyStore, xksKeyID string) {
	md.EncryptionAlgorithms = driver.EncryptionAlgorithmsFor(md.KeySpec, md.KeyUsage)
	md.SigningAlgorithms = driver.SigningAlgorithmsFor(md.KeySpec, md.KeyUsage)
	md.MacAlgorithms = driver.MacAlgorithmsFor(md.KeySpec, md.KeyUsage)
	md.KeyAgreementAlgorithms = driver.KeyAgreementAlgorithmsFor(md.KeySpec, md.KeyUsage)

	if store != nil {
		md.CustomKeyStoreID = store.CustomKeyStoreID
		md.CloudHsmClusterID = store.CloudHsmClusterID
		md.XksKeyID = xksKeyID
	}
}

// populateKeyMaterial fills in a new key's material based on its origin and
// spec. EXTERNAL-origin keys start with no material (PendingImport, disabled);
// asymmetric specs get a generated private key; everything else gets raw bytes.
func populateKeyMaterial(kd *keyData, spec, origin string) error {
	switch {
	case origin == driver.OriginExternal:
		kd.meta.Enabled = false
		kd.meta.KeyState = driver.StatePendingImport
	case isAsymmetricSpec(spec):
		priv, err := generateAsymmetric(spec)
		if err != nil {
			return err
		}

		kd.privKey = priv
	default:
		mat, err := generateMaterial(spec)
		if err != nil {
			return err
		}

		kd.materials = [][]byte{mat}
	}

	return nil
}

// generateMaterial produces raw key bytes for symmetric and HMAC specs.
// Asymmetric material is generated in the crypto layer.
func generateMaterial(spec string) ([]byte, error) {
	var size int

	switch spec {
	case driver.SpecSymmetricDefault:
		size = symmetricKeyBytes
	case driver.SpecHMAC224:
		size = 28
	case driver.SpecHMAC256:
		size = 32
	case driver.SpecHMAC384:
		size = 48
	case driver.SpecHMAC512:
		size = 64
	default:
		// Asymmetric specs are handled by the crypto layer; nothing to do here.
		return nil, nil
	}

	buf := make([]byte, size)
	if _, err := rand.Read(buf); err != nil {
		return nil, errors.Newf(errors.Internal, "generate key material: %v", err)
	}

	return buf, nil
}

// validateSpec rejects KeySpec values this backend cannot create, so an
// unrecognized spec fails at CreateKey with ValidationException rather than
// producing a key with no usable material (which real KMS never does).
func validateSpec(spec string) error {
	switch spec {
	case driver.SpecSymmetricDefault,
		driver.SpecRSA2048, driver.SpecRSA3072, driver.SpecRSA4096,
		driver.SpecECCNISTP256, driver.SpecECCNISTP384, driver.SpecECCNISTP521,
		driver.SpecHMAC224, driver.SpecHMAC256, driver.SpecHMAC384, driver.SpecHMAC512:
		return nil
	default:
		return errors.Newf(errors.InvalidArgument, "unsupported KeySpec %q", spec)
	}
}

// validateSpecUsage rejects spec/usage combinations KMS does not allow.
//
//nolint:gocyclo // one case per key-spec family in the KMS key spec reference
func validateSpecUsage(spec, usage string) error {
	switch {
	case spec == driver.SpecSymmetricDefault && usage != driver.UsageEncryptDecrypt:
		return errors.Newf(errors.InvalidArgument,
			"symmetric keys only support ENCRYPT_DECRYPT, got %q", usage)
	case strings.HasPrefix(spec, "HMAC_") && usage != driver.UsageGenerateVerifyMac:
		return errors.Newf(errors.InvalidArgument,
			"HMAC keys only support GENERATE_VERIFY_MAC, got %q", usage)
	case strings.HasPrefix(spec, "RSA_") && usage != driver.UsageEncryptDecrypt && usage != driver.UsageSignVerify:
		return errors.Newf(errors.InvalidArgument,
			"RSA keys support ENCRYPT_DECRYPT or SIGN_VERIFY, got %q", usage)
	case strings.HasPrefix(spec, "ECC_") && usage != driver.UsageSignVerify && usage != driver.UsageKeyAgreement:
		return errors.Newf(errors.InvalidArgument,
			"ECC NIST keys support SIGN_VERIFY or KEY_AGREEMENT, got %q", usage)
	default:
		return nil
	}
}

// DescribeKey returns the metadata of a key referenced by ID/ARN/alias.
func (m *Mock) DescribeKey(_ context.Context, keyID string) (*driver.KeyMetadata, error) {
	kd, err := m.getKey(keyID)
	if err != nil {
		return nil, err
	}

	out := m.keyMetadata(kd)

	return &out, nil
}

// ListKeys returns every key's metadata.
func (m *Mock) ListKeys(_ context.Context) ([]driver.KeyMetadata, error) {
	all := m.keys.All()
	out := make([]driver.KeyMetadata, 0, len(all))

	for _, kd := range all {
		out = append(out, m.keyMetadata(kd))
	}

	return out, nil
}

// EnableKey marks a key enabled. A PendingDeletion or PendingImport key can't
// be enabled. The latter has no material, so enabling it would only make
// subsequent crypto fail with a confusing error.
func (m *Mock) EnableKey(_ context.Context, keyID string) error {
	return m.mutateKey(keyID, func(kd *keyData) error {
		switch kd.meta.KeyState {
		case driver.StatePendingDeletion:
			return errors.Newf(errors.FailedPrecondition, "key %q is pending deletion", keyID)
		case driver.StatePendingImport:
			return errors.Newf(errors.FailedPrecondition, "key %q has no imported material yet", keyID)
		}

		kd.meta.Enabled = true
		kd.meta.KeyState = driver.StateEnabled

		return nil
	})
}

// DisableKey marks a key disabled. PendingDeletion/PendingImport keys can't be
// transitioned to Disabled.
func (m *Mock) DisableKey(_ context.Context, keyID string) error {
	return m.mutateKey(keyID, func(kd *keyData) error {
		switch kd.meta.KeyState {
		case driver.StatePendingDeletion:
			return errors.Newf(errors.FailedPrecondition, "key %q is pending deletion", keyID)
		case driver.StatePendingImport:
			return errors.Newf(errors.FailedPrecondition, "key %q has no imported material yet", keyID)
		}

		kd.meta.Enabled = false
		kd.meta.KeyState = driver.StateDisabled

		return nil
	})
}

// UpdateKeyDescription changes a key's description.
func (m *Mock) UpdateKeyDescription(_ context.Context, keyID, description string) error {
	return m.mutateKey(keyID, func(kd *keyData) error {
		kd.meta.Description = description

		return nil
	})
}

// ScheduleKeyDeletion moves a key to PendingDeletion with a deletion date.
func (m *Mock) ScheduleKeyDeletion(
	_ context.Context, keyID string, pendingWindowDays int32,
) (*driver.KeyMetadata, error) {
	days := int(pendingWindowDays)
	if days == 0 {
		days = defaultPendingWindowDays
	}

	if days < minPendingWindowDays || days > maxPendingWindowDays {
		return nil, errors.Newf(errors.InvalidArgument,
			"pending window must be %d-%d days, got %d", minPendingWindowDays, maxPendingWindowDays, days)
	}

	var out driver.KeyMetadata

	err := m.mutateKey(keyID, func(kd *keyData) error {
		if kd.meta.KeyState == driver.StatePendingDeletion {
			return errors.Newf(errors.FailedPrecondition, "key %q is already pending deletion", keyID)
		}

		kd.meta.Enabled = false
		kd.meta.KeyState = driver.StatePendingDeletion
		kd.meta.DeletionDate = m.now().Add(time.Duration(days) * hoursPerDay * time.Hour)
		out = m.keyMetadata(kd)

		return nil
	})
	if err != nil {
		return nil, err
	}

	return &out, nil
}

// CancelKeyDeletion returns a PendingDeletion key to Disabled.
func (m *Mock) CancelKeyDeletion(_ context.Context, keyID string) (*driver.KeyMetadata, error) {
	var out driver.KeyMetadata

	err := m.mutateKey(keyID, func(kd *keyData) error {
		if kd.meta.KeyState != driver.StatePendingDeletion {
			return errors.Newf(errors.FailedPrecondition, "key %q is not pending deletion", keyID)
		}

		kd.meta.KeyState = driver.StateDisabled
		kd.meta.DeletionDate = time.Time{}
		out = m.keyMetadata(kd)

		return nil
	})
	if err != nil {
		return nil, err
	}

	return &out, nil
}

// mutateKey resolves a key and runs fn on a clone of it under the store's
// lock; the clone replaces the stored key when fn succeeds.
func (m *Mock) mutateKey(keyID string, fn func(*keyData) error) error {
	id, err := m.resolveKeyID(keyID)
	if err != nil {
		return err
	}

	found, err := m.keys.Mutate(id, func(kd **keyData) error { return fn(*kd) })
	if !found {
		return errors.Newf(errors.NotFound, "key %q not found", keyID)
	}

	return err
}

func copyTags(in map[string]string) map[string]string {
	out := make(map[string]string, len(in))
	for k, v := range in {
		out[k] = v
	}

	return out
}
