package secretmanager

import (
	"context"
	"fmt"
	"time"

	"github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/secrets/driver"
)

// Compile-time check that Mock implements the GCP-specific optional surface.
var _ driver.GCPSecrets = (*Mock)(nil)

// findVersion returns a pointer to the stored version with the given id.
// Caller must hold sd.mu.
func findVersion(sd *secretData, versionID string) (*driver.SecretVersion, bool) {
	for i := range sd.versions {
		v := &sd.versions[i]
		if versionID == "" && v.Current {
			return v, true
		}

		if v.VersionID == versionID {
			return v, true
		}
	}

	return nil, false
}

// mutateVersion loads a live secret, locates a version, checks its etag
// precondition, and applies fn to it, all under the secret's write lock, so
// the etag comparison and the mutation happen in one atomic step (a separate
// check-then-write pair would let two concurrent callers starting from the
// same etag both pass the check before either wrote). It centralizes the
// not-found/precondition checks shared by enable/disable/destroy.
func (m *Mock) mutateVersion(ctx context.Context, name, versionID, etag string,
	fn func(sd *secretData, v *driver.SecretVersion) error,
) (*driver.SecretVersion, error) {
	sd, err := m.find(ctx, name)
	if err != nil {
		return nil, err
	}

	sd.mu.Lock()
	defer sd.mu.Unlock()

	v, ok := findVersion(sd, versionID)
	if !ok {
		return nil, errors.Newf(errors.NotFound, "version %q not found for secret %q", versionID, name)
	}

	if etagMismatch(etag, v.Etag) {
		return nil, &driver.GCPSecretPreconditionError{
			Message: fmt.Sprintf("etag mismatch for version %q of secret %q", v.VersionID, name),
		}
	}

	if err := fn(sd, v); err != nil {
		return nil, err
	}

	result := *v
	result.Value = nil // lifecycle responses carry metadata only

	return &result, nil
}

// etagMismatch reports whether a caller-supplied precondition etag is
// non-empty and does not match the currently stored one. An empty etag always
// skips the check, matching real GCP's leniency when the caller omits it.
func etagMismatch(want, got string) bool {
	return want != "" && want != got
}

// EnableSecretVersion moves a version to ENABLED, canceling a pending
// delayed destruction.
func (m *Mock) EnableSecretVersion(ctx context.Context, name, versionID, etag string) (*driver.SecretVersion, error) {
	return m.mutateVersion(ctx, name, versionID, etag, setState(driver.VersionEnabled))
}

// DisableSecretVersion moves a version to DISABLED, canceling a pending
// delayed destruction.
func (m *Mock) DisableSecretVersion(ctx context.Context, name, versionID, etag string) (*driver.SecretVersion, error) {
	return m.mutateVersion(ctx, name, versionID, etag, setState(driver.VersionDisabled))
}

func setState(state string) func(*secretData, *driver.SecretVersion) error {
	return func(_ *secretData, v *driver.SecretVersion) error {
		if v.State == driver.VersionDestroyed {
			return errors.Newf(errors.FailedPrecondition, "version %q is destroyed", v.VersionID)
		}

		v.State = state
		v.ScheduledDestroyTime = ""
		v.Etag = newEtag()

		return nil
	}
}

// DestroySecretVersion moves a version to DESTROYED, wiping its payload. When
// the secret has a versionDestroyTtl the version is disabled and destroyed once
// that window passes.
func (m *Mock) DestroySecretVersion(ctx context.Context, name, versionID, etag string) (*driver.SecretVersion, error) {
	return m.mutateVersion(ctx, name, versionID, etag, func(sd *secretData, v *driver.SecretVersion) error {
		if v.State == driver.VersionDestroyed {
			return errors.Newf(errors.FailedPrecondition, "version %q is already destroyed", v.VersionID)
		}

		now := m.opts.Clock.Now().UTC()

		if ttl := sd.info.VersionDestroyTTL; ttl != "" {
			d, err := parseProtoDuration(ttl)
			if err != nil {
				return err
			}

			if v.ScheduledDestroyTime == "" {
				v.State = driver.VersionDisabled
				v.ScheduledDestroyTime = now.Add(d).Format(time.RFC3339Nano)
				v.Etag = newEtag()
			}

			return nil
		}

		destroy(v, now)

		return nil
	})
}

func destroy(v *driver.SecretVersion, at time.Time) {
	v.State = driver.VersionDestroyed
	v.Value = nil
	v.ScheduledDestroyTime = ""
	v.DestroyTime = at.Format(time.RFC3339Nano)
	v.Etag = newEtag()
}

// settle applies time-driven transitions to sd and reports whether the secret
// still exists (false once its expireTime has passed).
func (m *Mock) settle(sd *secretData) bool {
	now := m.opts.Clock.Now().UTC()

	sd.mu.Lock()
	defer sd.mu.Unlock()

	if passed(sd.info.ExpireTime, now) {
		return false
	}

	for i := range sd.versions {
		if due := sd.versions[i].ScheduledDestroyTime; passed(due, now) {
			at, err := time.Parse(time.RFC3339Nano, due)
			if err == nil {
				destroy(&sd.versions[i], at)
			}
		}
	}

	sd.info.Rotation = advanceRotation(sd.info.Rotation, now)

	return true
}

// advanceRotation moves a passed nextRotationTime forward by whole rotation
// periods. It returns a new value: the stored pointer is shared with readers.
func advanceRotation(rot *driver.GCPRotation, now time.Time) *driver.GCPRotation {
	if rot == nil || rot.RotationPeriod == "" || !passed(rot.NextRotationTime, now) {
		return rot
	}

	period, perr := parseProtoDuration(rot.RotationPeriod)
	next, nerr := time.Parse(time.RFC3339Nano, rot.NextRotationTime)

	if perr != nil || nerr != nil || period <= 0 {
		return rot
	}

	next = next.Add((now.Sub(next)/period + 1) * period)

	return &driver.GCPRotation{RotationPeriod: rot.RotationPeriod, NextRotationTime: next.Format(time.RFC3339Nano)}
}

// passed reports whether the RFC3339 stamp is set and not after now.
func passed(stamp string, now time.Time) bool {
	if stamp == "" {
		return false
	}

	t, err := time.Parse(time.RFC3339Nano, stamp)

	return err == nil && !now.Before(t)
}

// PatchSecret applies a partial update to a secret's metadata.
//
//nolint:gocritic // hugeParam: interface method signature cannot be changed.
func (m *Mock) PatchSecret(ctx context.Context, name string, patch driver.GCPSecretPatch) (*driver.SecretInfo, error) {
	sd, err := m.find(ctx, name)
	if err != nil {
		return nil, err
	}

	sd.mu.Lock()
	defer sd.mu.Unlock()

	if etagMismatch(patch.Etag, sd.info.Etag) {
		return nil, &driver.GCPSecretPreconditionError{Message: fmt.Sprintf("etag mismatch for secret %q", name)}
	}

	now := m.opts.Clock.Now().UTC()
	// The patch is applied to a copy, so a rejected field changes nothing.
	next := sd.info

	applyMaps(&next, &patch)
	applySettings(&next, &patch)
	applyRotation(&next, &patch)

	if patch.SetExpireTime {
		if next.ExpireTime, err = resolveExpiry(now, patch.TTL, patch.ExpireTime); err != nil {
			return nil, err
		}
	}

	if err := validatePatched(now, &next, &patch); err != nil {
		return nil, err
	}

	if patch.SetKMSKeyName {
		if err := checkSecretKey(m.project(ctx), next.KMSKeyID); err != nil {
			return nil, err
		}
	}

	next.UpdatedAt = now.Format(time.RFC3339Nano)
	next.Etag = newEtag()
	sd.info = next

	result := next

	return &result, nil
}

func applyMaps(info *driver.SecretInfo, patch *driver.GCPSecretPatch) {
	if patch.SetLabels {
		info.Tags = copyMap(patch.Labels)
	}

	if patch.SetAnnotations {
		info.Annotations = copyMap(patch.Annotations)
	}

	if patch.SetVersionAliases {
		info.VersionAliases = copyMap(patch.VersionAliases)
	}
}

func applySettings(info *driver.SecretInfo, patch *driver.GCPSecretPatch) {
	if patch.SetTopics {
		info.Topics = copySlice(patch.Topics)
	}

	if patch.SetVersionDestroyTTL {
		info.VersionDestroyTTL = patch.VersionDestroyTTL
	}

	if patch.SetKMSKeyName {
		info.KMSKeyID = patch.KMSKeyName
	}
}

func applyRotation(info *driver.SecretInfo, patch *driver.GCPSecretPatch) {
	if patch.SetRotation {
		info.Rotation = cloneRotation(patch.Rotation)
		return
	}

	if !patch.SetRotationPeriod && !patch.SetNextRotationTime {
		return
	}

	rot := driver.GCPRotation{}
	if info.Rotation != nil {
		rot = *info.Rotation
	}

	var from driver.GCPRotation
	if patch.Rotation != nil {
		from = *patch.Rotation
	}

	if patch.SetRotationPeriod {
		rot.RotationPeriod = from.RotationPeriod
	}

	if patch.SetNextRotationTime {
		rot.NextRotationTime = from.NextRotationTime
	}

	info.Rotation = &rot
}

// validatePatched checks the resulting metadata. Rotation is only rechecked
// when the patch touches it or the topics: an untouched nextRotationTime that
// has since passed must not block unrelated updates.
func validatePatched(now time.Time, info *driver.SecretInfo, patch *driver.GCPSecretPatch) error {
	if err := validateMetadata(info); err != nil {
		return err
	}

	if patch.SetRotation || patch.SetNextRotationTime {
		return validateRotation(now, info.Rotation, info.Topics)
	}

	// A period-only change leaves the scheduled time alone, however near it is.
	if patch.SetRotationPeriod && info.Rotation != nil {
		return validateRotationPeriod(info.Rotation, info.Topics)
	}

	if patch.SetTopics && info.Rotation != nil && len(info.Topics) == 0 {
		return errors.New(errors.InvalidArgument, "topics must be set to configure rotation")
	}

	return nil
}
