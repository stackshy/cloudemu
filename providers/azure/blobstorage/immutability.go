package blobstorage

import (
	"context"
	"time"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/storage/driver"
)

// Compile-time check that Mock satisfies the optional AzureImmutableBlob
// capability the blob wire handler reaches by type assertion.
var _ driver.AzureImmutableBlob = (*Mock)(nil)

// immutabilityBlock reports the WORM error blocking a delete or overwrite of
// obj, or nil when the blob is not currently protected. A legal hold protects
// the blob unconditionally; a time-based policy protects it until its
// retain-until instant elapses.
func immutabilityBlock(obj *blobObject, now time.Time) error {
	if obj.legalHold {
		return cerrors.NewReason(cerrors.FailedPrecondition, driver.BlobReasonBlobImmutableDueToLegalHold,
			"This operation is not permitted as the blob is immutable due to one or more legal holds.")
	}

	if obj.immutabilityMode != "" && now.Before(obj.immutabilityExpiry) {
		return cerrors.NewReason(cerrors.FailedPrecondition, driver.BlobReasonBlobImmutableDueToPolicy,
			"This operation is not permitted as the blob is immutable due to a policy.")
	}

	return nil
}

// enforceImmutable returns the WORM error blocking a delete/overwrite of the
// named blob, or nil when it is absent or not currently protected.
func (m *Mock) enforceImmutable(ctr *containerMeta, key string) error {
	obj, ok := ctr.objects.Get(key)
	if !ok {
		return nil
	}

	return immutabilityBlock(obj, m.opts.Clock.Now().UTC())
}

// SetBlobImmutabilityPolicy implements driver.AzureImmutableBlob, setting or
// updating the blob's time-based retention policy. The retain-until date must be
// in the future. A Locked policy may only be extended and can never revert to
// Unlocked; an Unlocked policy may be raised, lowered, or promoted to Locked.
func (m *Mock) SetBlobImmutabilityPolicy(
	_ context.Context, container, blob string, policy driver.BlobImmutabilityPolicy,
) (driver.BlobImmutabilityPolicy, error) {
	if policy.ExpiryTime.IsZero() {
		return driver.BlobImmutabilityPolicy{}, cerrors.NewReason(cerrors.InvalidArgument, "MissingRequiredHeader",
			"x-ms-immutability-policy-until-date is required")
	}

	mode := policy.Mode
	if mode == "" {
		mode = driver.BlobImmutabilityUnlocked
	}

	if mode != driver.BlobImmutabilityUnlocked && mode != driver.BlobImmutabilityLocked {
		return driver.BlobImmutabilityPolicy{}, cerrors.Newf(cerrors.InvalidArgument,
			"invalid immutability policy mode %q: must be Unlocked or Locked", policy.Mode)
	}

	err := m.mutateBlob(container, blob, func(_ *containerMeta, obj *blobObject) error {
		if !policy.ExpiryTime.After(m.opts.Clock.Now().UTC()) {
			return cerrors.New(cerrors.InvalidArgument,
				"immutability policy retain-until date must be in the future")
		}

		if err := checkLockedPolicy(obj, mode, policy.ExpiryTime); err != nil {
			return err
		}

		obj.immutabilityMode = mode
		obj.immutabilityExpiry = policy.ExpiryTime

		return nil
	})
	if err != nil {
		return driver.BlobImmutabilityPolicy{}, err
	}

	return driver.BlobImmutabilityPolicy{ExpiryTime: policy.ExpiryTime, Mode: mode}, nil
}

// checkLockedPolicy refuses a change that weakens a Locked policy.
func checkLockedPolicy(obj *blobObject, mode string, expiry time.Time) error {
	if obj.immutabilityMode != driver.BlobImmutabilityLocked {
		return nil
	}

	if mode != driver.BlobImmutabilityLocked {
		return cerrors.New(cerrors.FailedPrecondition,
			"a locked immutability policy cannot be changed to unlocked")
	}

	if expiry.Before(obj.immutabilityExpiry) {
		return cerrors.New(cerrors.FailedPrecondition,
			"a locked immutability policy retain-until date can only be extended")
	}

	return nil
}

// DeleteBlobImmutabilityPolicy implements driver.AzureImmutableBlob, removing an
// Unlocked immutability policy. A Locked policy can never be deleted. Removing a
// policy that was never set is a no-op success.
func (m *Mock) DeleteBlobImmutabilityPolicy(_ context.Context, container, blob string) error {
	return m.mutateBlob(container, blob, func(_ *containerMeta, obj *blobObject) error {
		if obj.immutabilityMode == driver.BlobImmutabilityLocked {
			return cerrors.NewReason(cerrors.FailedPrecondition, driver.BlobReasonBlobImmutableDueToPolicy,
				"This operation is not permitted as the blob is immutable due to a policy.")
		}

		obj.immutabilityMode = ""
		obj.immutabilityExpiry = time.Time{}

		return nil
	})
}

// SetBlobLegalHold implements driver.AzureImmutableBlob, setting or clearing the
// blob's legal hold.
func (m *Mock) SetBlobLegalHold(_ context.Context, container, blob string, hold bool) error {
	return m.mutateBlob(container, blob, func(_ *containerMeta, obj *blobObject) error {
		obj.legalHold = hold

		return nil
	})
}

// BlobImmutability implements driver.AzureImmutableBlob, reporting the blob's
// current immutability policy and legal hold for Get Blob Properties.
func (m *Mock) BlobImmutability(
	_ context.Context, container, blob string,
) (driver.BlobImmutabilityPolicy, bool, error) {
	obj, err := m.getBlobObject(container, blob)
	if err != nil {
		return driver.BlobImmutabilityPolicy{}, false, err
	}

	return driver.BlobImmutabilityPolicy{ExpiryTime: obj.immutabilityExpiry, Mode: obj.immutabilityMode}, obj.legalHold, nil
}
