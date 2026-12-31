package virtualmachines

import (
	"context"
	"maps"
	"slices"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/compute/driver"
)

// SSH public key names are unique per resource group, so the key pair store is
// keyed by subscription, resource group and name. The scope comes from the
// cloudemu:azureSub and cloudemu:azureRG tags the ARM wire records; a key pair
// created without them is filed under the provider's own subscription.

// keyPairKey is the store key of a key pair.
func (m *Mock) keyPairKey(subscription, resourceGroup, name string) string {
	if subscription == "" {
		subscription = m.opts.AccountID
	}

	return strings.ToLower(subscription) + "/" + strings.ToLower(resourceGroup) + "/" + name
}

// findKeyPair resolves a key pair by name alone, for the portable calls that
// carry no scope. An unscoped key pair is tried first; otherwise the first
// match in key order wins, so the choice is stable.
func (m *Mock) findKeyPair(name string) (string, *driver.KeyPairInfo, bool) {
	key := m.keyPairKey("", "", name)
	if kp, ok := m.keyPairs.Get(key); ok {
		return key, kp, true
	}

	matches := m.keyPairs.Filter(func(_ string, kp *driver.KeyPairInfo) bool { return kp.Name == name })
	if len(matches) == 0 {
		return "", nil, false
	}

	keys := slices.Sorted(maps.Keys(matches))

	return keys[0], matches[keys[0]], true
}

// GetKeyPairScoped returns the SSH public key of that name in the given
// subscription and resource group, without its private key.
func (m *Mock) GetKeyPairScoped(_ context.Context, subscription, resourceGroup, name string) (*driver.KeyPairInfo, error) {
	kp, ok := m.keyPairs.Get(m.keyPairKey(subscription, resourceGroup, name))
	if !ok {
		return nil, cerrors.Newf(cerrors.NotFound, "sshPublicKey %q not found", name)
	}

	cp := *kp
	cp.PrivateKey = ""

	return &cp, nil
}

// UpdateKeyPairScoped is UpdateKeyPair for the key in the given resource group.
// The write runs under keyPairMu — the same lock a scoped create-or-replace
// and a generate hold — and the publicKey tag is (re)derived inside the
// write step from the PublicKey stored at that moment: with a supplied key
// it records that key, and with a nil key (a tags-only update) it records
// the key current at write time, so a merged tag set computed earlier
// cannot resurrect a stale key tag over a key a PUT or a generate installed
// meanwhile. A nil tags map keeps the stored tags (apart from that tag
// resync when a key is supplied). CreateOrUpdateKeyPairScoped calls
// updateKeyPairAt directly while already holding the lock.
func (m *Mock) UpdateKeyPairScoped(
	_ context.Context, subscription, resourceGroup, name string, publicKey *string, tags map[string]string,
) (*driver.KeyPairInfo, error) {
	if publicKey != nil {
		if err := validateSSHPublicKey(*publicKey); err != nil {
			return nil, err
		}
	}

	key := m.keyPairKey(subscription, resourceGroup, name)

	m.keyPairMu.Lock()
	defer m.keyPairMu.Unlock()

	return m.editKeyPair(key, name, func(kp *driver.KeyPairInfo) {
		if publicKey != nil {
			kp.PublicKey = *publicKey
		}

		if tags != nil {
			kp.Tags = copyTags(tags)
		}

		if publicKey != nil || tags != nil {
			syncPublicKeyTag(kp)
		}
	})
}

// syncPublicKeyTag records the stored PublicKey under publicKeyTag, on a
// copy of the tag map (a key with no tags gains one), so readers that
// prefer the tag never return key material the store no longer holds.
func syncPublicKeyTag(kp *driver.KeyPairInfo) {
	tags := copyTags(kp.Tags)
	if tags == nil {
		tags = make(map[string]string)
	}

	if kp.PublicKey != "" {
		tags[publicKeyTag] = kp.PublicKey
	} else {
		delete(tags, publicKeyTag)
	}

	kp.Tags = tags
}

// CreateOrUpdateKeyPairScoped is the scoped create-or-replace behind an ARM
// PUT, as one provider operation. A non-nil publicKey is validated before
// anything mutates, so a refused call leaves a stored key exactly as it was.
// The scope and the publicKey are recorded in the stored tags by this call
// (a nil publicKey records none, dropping any material a previous PUT
// supplied), so callers pass only their own tags. An existing key with a new
// publicKey is updated in place; an existing key without one is replaced
// (delete, reported to extensions, plus create), matching the keyless PUT
// the wire handler used to spell out as separate calls.
func (m *Mock) CreateOrUpdateKeyPairScoped(
	ctx context.Context, subscription, resourceGroup, name string, publicKey *string, tags map[string]string,
) (*driver.KeyPairInfo, error) {
	if name == "" {
		return nil, cerrors.New(cerrors.InvalidArgument, "key pair name must not be empty")
	}

	if publicKey != nil {
		if err := validateSSHPublicKey(*publicKey); err != nil {
			return nil, err
		}
	}

	effective := m.scopedKeyTags(subscription, resourceGroup, publicKey, tags)

	m.keyPairMu.Lock()
	defer m.keyPairMu.Unlock()

	key := m.keyPairKey(subscription, resourceGroup, name)

	_, exists := m.keyPairs.Get(key)

	if exists && publicKey != nil {
		return m.updateKeyPairAt(key, name, publicKey, effective)
	}

	if exists {
		if err := m.DeleteKeyPairScoped(ctx, subscription, resourceGroup, name); err != nil {
			return nil, err
		}
	}

	return m.CreateKeyPair(ctx, driver.KeyPairConfig{Name: name, Tags: effective})
}

// scopedKeyTags builds the tags a scoped create-or-replace stores: the
// caller's tags with the resolved scope recorded and the supplied key
// material written under publicKeyTag (or removed when no key was supplied).
// Caller-supplied scope tags are dropped first: the arguments (with the
// provider's default subscription when none is given, as keyPairKey
// resolves) are authoritative, so a stray cloudemu:azureSub tag can never
// file the key under a different scope than the lookup will use.
func (m *Mock) scopedKeyTags(subscription, resourceGroup string, publicKey *string, tags map[string]string) map[string]string {
	effective := copyTags(tags)
	if effective == nil {
		effective = make(map[string]string)
	}

	delete(effective, subTag)
	delete(effective, rgTag)

	if subscription == "" {
		subscription = m.opts.AccountID
	}

	if subscription != "" {
		effective[subTag] = subscription
	}

	if resourceGroup != "" {
		effective[rgTag] = resourceGroup
	}

	if publicKey != nil {
		effective[publicKeyTag] = *publicKey
	} else {
		delete(effective, publicKeyTag)
	}

	return effective
}

// GenerateKeyPairScoped is GenerateKeyPair for the key in the given resource
// group.
func (m *Mock) GenerateKeyPairScoped(_ context.Context, subscription, resourceGroup, name string) (*driver.KeyPairInfo, error) {
	return m.generateKeyPairAt(m.keyPairKey(subscription, resourceGroup, name), name, keyTypeRSA)
}

// GenerateKeyPairOfType is GenerateKeyPairScoped for a key of the given
// encryption type.
func (m *Mock) GenerateKeyPairOfType(
	_ context.Context, subscription, resourceGroup, name, encryptionType string,
) (*driver.KeyPairInfo, error) {
	keyType := strings.ToLower(encryptionType)
	if keyType != keyTypeRSA && keyType != keyTypeEd25519 {
		return nil, cerrors.Newf(cerrors.InvalidArgument, "encryptionType %q is not valid, want RSA or Ed25519", encryptionType)
	}

	return m.generateKeyPairAt(m.keyPairKey(subscription, resourceGroup, name), name, keyType)
}

// DeleteKeyPairScoped deletes the key of that name in the given resource group,
// leaving same-named keys in other resource groups alone.
func (m *Mock) DeleteKeyPairScoped(ctx context.Context, subscription, resourceGroup, name string) (err error) {
	defer m.Extensions().Deleted(ctx, &err, subscription, resourceGroup, "Microsoft.Compute/sshPublicKeys", name)

	if !m.keyPairs.Delete(m.keyPairKey(subscription, resourceGroup, name)) {
		return cerrors.Newf(cerrors.NotFound, "sshPublicKey %q not found", name)
	}

	return nil
}
