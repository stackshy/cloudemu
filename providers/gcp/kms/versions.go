package kms

import (
	"cmp"
	"context"
	"slices"
	"strconv"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/kms/driver"
)

func versionName(keyName, id string) string {
	return keyName + "/cryptoKeyVersions/" + id
}

// versionNumber is v's id as a number; newVersion only assigns numeric ids.
func versionNumber(v *driver.GCPKeyVersion) int {
	n, _ := strconv.Atoi(v.ID)

	return n
}

// readVersion returns what callers see of a version of keyName: its full name
// and no key material.
func readVersion(keyName string, in *keyVersion) driver.GCPKeyVersion {
	v := in.GCPKeyVersion
	v.Name = versionName(keyName, v.ID)

	return v
}

func (m *Mock) findVersion(ref *driver.GCPKeyRef) (cryptoKey, keyVersion, error) {
	ck, err := m.findKey(ref)
	if err != nil {
		return cryptoKey{}, keyVersion{}, err
	}

	v, ok := m.versions.Get(versionName(ck.Name, ref.Version))
	if !ok {
		return cryptoKey{}, keyVersion{}, notFound("CryptoKeyVersion", ref.Version)
	}

	return ck, v, nil
}

// UpdateCryptoKeyPrimaryVersion makes versionID the primary of an ENCRYPT_DECRYPT key.
func (m *Mock) UpdateCryptoKeyPrimaryVersion(_ context.Context, ref *driver.GCPKeyRef, versionID string) (driver.GCPCryptoKey, error) {
	if versionID == "" {
		return driver.GCPCryptoKey{}, cerrors.New(cerrors.InvalidArgument, "cryptoKeyVersionId is required")
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	ck, err := m.findKey(ref)
	if err != nil {
		return driver.GCPCryptoKey{}, err
	}

	if ck.Purpose != driver.GCPPurposeEncryptDecrypt {
		return driver.GCPCryptoKey{}, cerrors.New(cerrors.InvalidArgument,
			"UpdateCryptoKeyPrimaryVersion is only valid for keys with purpose ENCRYPT_DECRYPT")
	}

	v, ok := m.versions.Get(versionName(ck.Name, versionID))
	if !ok {
		return driver.GCPCryptoKey{}, notFound("CryptoKeyVersion", versionID)
	}

	if v.State != driver.GCPStateEnabled {
		return driver.GCPCryptoKey{}, cerrors.New(cerrors.FailedPrecondition, "the primary version must be ENABLED")
	}

	ck.PrimaryID = versionID
	m.keys.Set(ck.Name, ck)

	return m.withPrimary(&ck), nil
}

// CreateCryptoKeyVersion adds a generated version to ref's key in state
// (ENABLED when empty). An importOnly key only takes imported versions.
func (m *Mock) CreateCryptoKeyVersion(_ context.Context, ref *driver.GCPKeyRef, state string) (driver.GCPKeyVersion, error) {
	if state != "" && state != driver.GCPStateEnabled && state != driver.GCPStateDisabled {
		return driver.GCPKeyVersion{}, cerrors.New(cerrors.InvalidArgument, "state must be ENABLED or DISABLED on create")
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	ck, err := m.findKey(ref)
	if err != nil {
		return driver.GCPKeyVersion{}, err
	}

	if ck.ImportOnly {
		return driver.GCPKeyVersion{}, cerrors.Newf(cerrors.FailedPrecondition,
			"%s is importOnly: its versions must be imported, not generated", ck.Name)
	}

	if state == "" {
		state = driver.GCPStateEnabled
	}

	v := m.newVersion(&ck, m.clock.Now(), state)
	m.keys.Set(ck.Name, ck)

	return readVersion(ck.Name, &v), nil
}

// GetCryptoKeyVersion returns ref's version.
func (m *Mock) GetCryptoKeyVersion(_ context.Context, ref *driver.GCPKeyRef) (driver.GCPKeyVersion, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	ck, v, err := m.findVersion(ref)
	if err != nil {
		return driver.GCPKeyVersion{}, err
	}

	return readVersion(ck.Name, &v), nil
}

// ListCryptoKeyVersions returns ref's key versions newest first, matching real Cloud KMS.
func (m *Mock) ListCryptoKeyVersions(_ context.Context, ref *driver.GCPKeyRef) ([]driver.GCPKeyVersion, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	ck, err := m.findKey(ref)
	if err != nil {
		return nil, err
	}

	prefix := ck.Name + "/cryptoKeyVersions/"
	all := m.versions.Filter(func(k string, _ keyVersion) bool { return strings.HasPrefix(k, prefix) })

	out := make([]driver.GCPKeyVersion, 0, len(all))

	for k := range all {
		v := all[k]
		out = append(out, readVersion(ck.Name, &v))
	}

	slices.SortFunc(out, func(a, b driver.GCPKeyVersion) int { return cmp.Compare(versionNumber(&b), versionNumber(&a)) })

	return out, nil
}

// UpdateCryptoKeyVersion moves a version between ENABLED and DISABLED; empty state is a
// no-op.
func (m *Mock) UpdateCryptoKeyVersion(_ context.Context, ref *driver.GCPKeyRef, state string) (driver.GCPKeyVersion, error) {
	if state != "" && !known(driver.GCPVersionStates, state) {
		return driver.GCPKeyVersion{}, cerrors.New(cerrors.InvalidArgument, "invalid state")
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	ck, v, err := m.findVersion(ref)
	if err != nil {
		return driver.GCPKeyVersion{}, err
	}

	switch state {
	case driver.GCPStateEnabled, driver.GCPStateDisabled:
		if v.State != driver.GCPStateEnabled && v.State != driver.GCPStateDisabled {
			return driver.GCPKeyVersion{}, cerrors.Newf(cerrors.FailedPrecondition,
				"cannot move version from %s to %s", v.State, state)
		}

		v.State = state
	case "":
	default:
		return driver.GCPKeyVersion{}, cerrors.Newf(cerrors.InvalidArgument, "state %s is not user-settable", state)
	}

	m.versions.Set(versionName(ck.Name, v.ID), v)

	return readVersion(ck.Name, &v), nil
}

// DestroyCryptoKeyVersion schedules destruction after the key's
// destroyScheduledDuration; a destroyed primary leaves the key without one.
func (m *Mock) DestroyCryptoKeyVersion(_ context.Context, ref *driver.GCPKeyRef) (driver.GCPKeyVersion, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	ck, v, err := m.findVersion(ref)
	if err != nil {
		return driver.GCPKeyVersion{}, err
	}

	if v.State != driver.GCPStateEnabled && v.State != driver.GCPStateDisabled {
		return driver.GCPKeyVersion{}, cerrors.Newf(cerrors.FailedPrecondition,
			"CryptoKeyVersion in state %s cannot be destroyed", v.State)
	}

	now := m.clock.Now()
	v.State = driver.GCPStateDestroyScheduled
	v.DestroyTime = formatTime(now)

	if d, ok := driver.ParseGCPDuration(ck.DestroyScheduledDuration); ok {
		v.DestroyTime = formatTime(now.Add(d))
	}

	m.versions.Set(versionName(ck.Name, v.ID), v)

	if ck.PrimaryID == v.ID {
		ck.PrimaryID = ""
		m.keys.Set(ck.Name, ck)
	}

	return readVersion(ck.Name, &v), nil
}

// RestoreCryptoKeyVersion returns a DESTROY_SCHEDULED version to DISABLED.
func (m *Mock) RestoreCryptoKeyVersion(_ context.Context, ref *driver.GCPKeyRef) (driver.GCPKeyVersion, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	ck, v, err := m.findVersion(ref)
	if err != nil {
		return driver.GCPKeyVersion{}, err
	}

	if v.State != driver.GCPStateDestroyScheduled {
		return driver.GCPKeyVersion{}, cerrors.Newf(cerrors.FailedPrecondition,
			"only a DESTROY_SCHEDULED version can be restored, not one in state %s", v.State)
	}

	v.State, v.DestroyTime = driver.GCPStateDisabled, ""
	m.versions.Set(versionName(ck.Name, v.ID), v)

	return readVersion(ck.Name, &v), nil
}
