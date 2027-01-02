package gcs

import (
	"context"
	"time"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/storage/driver"
)

var _ driver.GCSRetention = (*Mock)(nil)

// SetBucketRetentionPolicyGCS sets or updates the bucket retention period (in
// seconds). A locked policy can only be increased: attempting to shorten or
// remove it returns driver.GCSReasonRetentionPolicyNotMet. A period of 0 on an unlocked
// bucket removes the policy. effectiveTime is stamped once, when the policy is
// first established, and preserved across later increases. The change advances
// the bucket's metageneration.
func (m *Mock) SetBucketRetentionPolicyGCS(_ context.Context, bucket string, periodSeconds int64) error {
	return m.setRetention(bucket, periodSeconds, true)
}

// SetInitialRetentionPolicyGCS sets the policy that is part of a bucket's
// creation, so the new bucket stays at its first metageneration.
//
//cloudemu:name SetBucketRetentionPolicyGCS
func (m *Mock) SetInitialRetentionPolicyGCS(_ context.Context, bucket string, periodSeconds int64) error {
	return m.setRetention(bucket, periodSeconds, false)
}

func (m *Mock) setRetention(bucket string, periodSeconds int64, advance bool) error {
	return m.editSettings(bucket, func(s *bucketSettings) error {
		if s.retentionLocked && periodSeconds < s.retentionPeriod {
			return cerrors.NewReason(cerrors.PermissionDenied, driver.GCSReasonRetentionPolicyNotMet,
				"cannot shorten or remove a locked retention policy")
		}

		if advance {
			s.metageneration = max(s.metageneration, 1) + 1
			s.updated = m.opts.Clock.Now().UTC().Format(gcsTimeFormat)
		}

		if periodSeconds <= 0 {
			s.retentionPeriod = 0
			s.retentionEffectiveTime = ""

			return nil
		}

		if s.retentionEffectiveTime == "" {
			s.retentionEffectiveTime = m.opts.Clock.Now().UTC().Format(gcsTimeFormat)
		}

		s.retentionPeriod = periodSeconds

		return nil
	})
}

// LockBucketRetentionPolicyGCS makes the bucket's current retention policy
// permanent. Locking a bucket without a retention policy is rejected.
func (m *Mock) LockBucketRetentionPolicyGCS(_ context.Context, bucket string) error {
	return m.lockRetention(bucket, driver.GCSPrecondition{})
}

// LockBucketRetentionPolicyIfGCS checks the required metageneration under the
// same lock as the policy change, so a stale request cannot lock a new policy.
//
//cloudemu:name LockBucketRetentionPolicyGCS
func (m *Mock) LockBucketRetentionPolicyIfGCS(_ context.Context, bucket string, match *int64) error {
	if match == nil {
		return cerrors.NewReason(cerrors.InvalidArgument, "required", "Required parameter: ifMetagenerationMatch")
	}

	return m.lockRetention(bucket, driver.GCSPrecondition{IfMetagenerationMatch: match})
}

func (m *Mock) lockRetention(bucket string, pre driver.GCSPrecondition) error {
	return m.editSettings(bucket, func(s *bucketSettings) error {
		if err := checkBucketCondition(s, pre); err != nil {
			return err
		}

		if s.retentionPeriod <= 0 {
			return cerrors.Newf(cerrors.FailedPrecondition, "bucket %q has no retention policy to lock", bucket)
		}

		s.retentionLocked = true
		s.metageneration++
		s.updated = m.opts.Clock.Now().UTC().Format(gcsTimeFormat)

		return nil
	})
}

// BucketRetentionPolicyGCS returns the bucket's retention policy, or nil when no
// policy is set.
func (m *Mock) BucketRetentionPolicyGCS(_ context.Context, bucket string) (*driver.GCSRetentionPolicy, error) {
	s, err := m.settingsOf(bucket)
	if err != nil {
		return nil, err
	}

	if s.retentionPeriod <= 0 {
		return nil, nil //nolint:nilnil // no policy is a valid, non-error state
	}

	return &driver.GCSRetentionPolicy{
		RetentionPeriod: s.retentionPeriod,
		EffectiveTime:   s.retentionEffectiveTime,
		IsLocked:        s.retentionLocked,
	}, nil
}

// objectImmutable returns driver.GCSReasonRetentionPolicyNotMet when obj is protected by
// an active hold or an unelapsed retention period. archiving means the
// generation is only becoming noncurrent, which object retention permits.
func (m *Mock) objectImmutable(bkt *bucketMeta, obj *gcsObject, archiving bool) error {
	if obj.TemporaryHold {
		return cerrors.NewReason(cerrors.PermissionDenied, driver.GCSReasonObjectUnderActiveHold,
			"object is under an active temporary hold and cannot be deleted or overwritten")
	}

	if obj.EventBasedHold {
		return cerrors.NewReason(cerrors.PermissionDenied, driver.GCSReasonObjectUnderActiveHold,
			"object is under an active event-based hold and cannot be deleted or overwritten")
	}

	if until, ok := parseTime(obj.RetainUntil); ok && !archiving && m.opts.Clock.Now().Before(until) {
		return cerrors.NewReason(cerrors.PermissionDenied, driver.GCSReasonRetentionPolicyNotMet,
			"object is under a retention configuration and cannot be deleted or overwritten until "+obj.RetainUntil)
	}

	period := bkt.settings.Load().retentionPeriod
	if period <= 0 {
		return nil
	}

	expiry := retentionRefTime(obj).Add(time.Duration(period) * time.Second)

	if m.opts.Clock.Now().UTC().Before(expiry) {
		return cerrors.NewReason(cerrors.PermissionDenied, driver.GCSReasonRetentionPolicyNotMet,
			"object is subject to the bucket's retention policy and cannot be deleted or "+
				"overwritten until "+expiry.UTC().Format(gcsTimeFormat))
	}

	return nil
}

// retentionExpiration returns the object's retentionExpirationTime under the
// bucket's current retention policy, or "" when the bucket has no policy or an
// event-based hold is currently pinning the object (its clock is paused).
func retentionExpiration(bkt *bucketMeta, obj *gcsObject) string {
	period := bkt.settings.Load().retentionPeriod
	until, hasUntil := parseTime(obj.RetainUntil)

	if period > 0 && !obj.EventBasedHold {
		bucketUntil := retentionRefTime(obj).Add(time.Duration(period) * time.Second)
		if !hasUntil || bucketUntil.After(until) {
			return bucketUntil.UTC().Format(gcsTimeFormat)
		}
	}

	if !hasUntil {
		return ""
	}

	return until.UTC().Format(gcsTimeFormat)
}

// retentionRefTime resolves the instant from which retention is measured for an
// object: its RetentionRef (reset when an event-based hold is released), falling
// back to Created, then to the zero time when neither parses.
func retentionRefTime(obj *gcsObject) time.Time {
	for _, s := range []string{obj.RetentionRef, obj.Created} {
		if t, ok := parseTime(s); ok {
			return t
		}
	}

	return time.Time{}
}

// parseTime parses an RFC3339 instant, reporting false for an empty or
// malformed one.
func parseTime(s string) (time.Time, bool) {
	t, err := time.Parse(time.RFC3339, s)

	return t, err == nil
}
