package gcs

import (
	"context"
	"net/http"
	"time"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/storage/driver"
)

const (
	retentionUnlocked   = "Unlocked"
	retentionLockedMode = "Locked"
	// maxRetentionYears bounds retainUntilTime.
	maxRetentionYears = 100
)

// EnableObjectRetentionGCS turns on per-object retention for a bucket. It
// cannot be turned off again.
func (m *Mock) EnableObjectRetentionGCS(_ context.Context, bucket string) error {
	bkt, ok := m.buckets.Get(bucket)
	if !ok {
		return cerrors.Newf(cerrors.NotFound, "bucket %q not found", bucket)
	}

	bkt.mu.Lock()
	defer bkt.mu.Unlock()

	bkt.objectRetention = true

	return nil
}

// ObjectRetentionEnabledGCS reports whether objects may carry retention.
func (m *Mock) ObjectRetentionEnabledGCS(_ context.Context, bucket string) (bool, error) {
	bkt, ok := m.buckets.Get(bucket)
	if !ok {
		return false, cerrors.Newf(cerrors.NotFound, "bucket %q not found", bucket)
	}

	bkt.mu.Lock()
	defer bkt.mu.Unlock()

	return bkt.objectRetention, nil
}

func (m *Mock) checkRetention(bkt *bucketMeta, eventHold bool, r *driver.GCSObjectRetention) error {
	bkt.mu.Lock()
	enabled := bkt.objectRetention
	bkt.mu.Unlock()

	now := m.opts.Clock.Now()
	until, ok := parseTime(r.RetainUntilTime)

	switch {
	case !enabled:
		return invalidRetention("The bucket does not have object retention enabled.")
	case r.Mode != retentionUnlocked && r.Mode != retentionLockedMode:
		return invalidRetention("Retention mode must be Unlocked or Locked.")
	case !ok || !until.After(now) || until.After(now.AddDate(maxRetentionYears, 0, 0)):
		return invalidRetention("retainUntilTime must be a future time at most 100 years away.")
	case eventHold:
		return invalidRetention("Retention cannot be set on an object under an event-based hold.")
	}

	return nil
}

// updateRetention applies the retention part of an object patch to next.
func (m *Mock) updateRetention(bkt *bucketMeta, cur, next *gcsObject, upd *driver.GCSObjectUpdate) error {
	if upd.Retention == nil && !upd.RemoveRetention {
		return nil
	}

	if err := m.checkRetentionChange(cur, upd); err != nil {
		return err
	}

	if upd.RemoveRetention {
		next.RetentionMode, next.RetainUntil = "", ""
		return nil
	}

	hold := cur.EventBasedHold
	if upd.EventBasedHold != nil {
		hold = *upd.EventBasedHold
	}

	if err := m.checkRetention(bkt, hold, upd.Retention); err != nil {
		return err
	}

	next.RetentionMode = upd.Retention.Mode
	next.RetainUntil = upd.Retention.RetainUntilTime

	return nil
}

// checkRetentionChange refuses to weaken an active configuration: a Locked one
// can only be extended, an Unlocked one needs overrideUnlockedRetention.
func (m *Mock) checkRetentionChange(cur *gcsObject, upd *driver.GCSObjectUpdate) error {
	until, ok := parseTime(cur.RetainUntil)
	if !ok || !until.After(m.opts.Clock.Now()) {
		return nil
	}

	var newUntil time.Time

	newMode := ""

	if upd.Retention != nil {
		newUntil, _ = parseTime(upd.Retention.RetainUntilTime)
		newMode = upd.Retention.Mode
	}

	weakens := upd.RemoveRetention || newUntil.Before(until)

	if cur.RetentionMode == retentionLockedMode && (weakens || newMode != retentionLockedMode) {
		return forbiddenRetention("A Locked retention configuration can only be extended.")
	}

	if weakens && !upd.OverrideUnlockedRetention {
		return forbiddenRetention("Shortening or removing retention requires overrideUnlockedRetention=true.")
	}

	return nil
}

func invalidRetention(message string) error {
	return cerrors.New(cerrors.InvalidArgument, message)
}

func forbiddenRetention(message string) error {
	return &driver.GCSAPIError{
		Status: http.StatusForbidden, Reason: "forbidden", Message: message,
		Cause: cerrors.New(cerrors.PermissionDenied, message),
	}
}
