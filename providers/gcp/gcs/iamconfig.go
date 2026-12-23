package gcs

import (
	"context"
	"encoding/json"
	"net/http"
	"time"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/storage/driver"
)

// ublaLockDays is how far ahead GCS stamps a bucket's uniform bucket-level
// access lockedTime when UBLA is enabled, the window during which it can still
// be disabled before becoming permanent.
const ublaLockDays = 90

// iamConfigStore mirrors the server-side capability the GCS wire handler
// type-asserts for; declaring it here compile-checks the Mock keeps the exact
// signatures the handler needs.
var _ interface {
	SetBucketIAMConfigGCS(ctx context.Context, bucket string, ublaEnabled *bool, publicAccessPrevention string) error
	BucketIAMConfigGCS(ctx context.Context, bucket string) (enabled bool, lockedTime, publicAccessPrevention string, err error)
} = (*Mock)(nil)

// SetBucketIAMConfigGCS updates the bucket's iamConfiguration. A non-nil
// ublaEnabled toggles Uniform Bucket-Level Access, stamping lockedTime on
// enable and clearing it on disable; a non-empty publicAccessPrevention sets
// that field. Both are left unchanged when their argument is nil/empty, matching
// the JSON merge-patch the Buckets.patch endpoint applies.
func (m *Mock) SetBucketIAMConfigGCS(_ context.Context, bucket string, ublaEnabled *bool, publicAccessPrevention string) error {
	switch publicAccessPrevention {
	case "", papEnforced, "inherited", "unspecified":
	default:
		return cerrors.Newf(cerrors.InvalidArgument, "Invalid value for publicAccessPrevention: %s", publicAccessPrevention)
	}

	bkt, ok := m.buckets.Get(bucket)
	if !ok {
		return cerrors.Newf(cerrors.NotFound, "bucket %q not found", bucket)
	}

	bkt.mu.Lock()
	defer bkt.mu.Unlock()

	if ublaEnabled != nil {
		if *ublaEnabled {
			bkt.ublaEnabled = true
			// Preserve an existing lock window across a redundant enable; stamp a
			// fresh one only on the enable transition.
			if bkt.ublaLockedTime == "" {
				lock := m.opts.Clock.Now().UTC().Add(ublaLockDays * gcsHoursPerDay * time.Hour)
				bkt.ublaLockedTime = lock.Format(gcsTimeFormat)
			}
		} else {
			bkt.ublaEnabled = false
			bkt.ublaLockedTime = ""
		}
	}

	if publicAccessPrevention != "" {
		bkt.publicAccessPrevention = publicAccessPrevention
	}

	return nil
}

// BucketIAMConfigGCS returns the bucket's UBLA enablement, its lockedTime (empty
// when UBLA is off), and its public-access-prevention setting.
func (m *Mock) BucketIAMConfigGCS(_ context.Context, bucket string) (enabled bool, lockedTime, publicAccessPrevention string, err error) {
	bkt, ok := m.buckets.Get(bucket)
	if !ok {
		return false, "", "", cerrors.Newf(cerrors.NotFound, "bucket %q not found", bucket)
	}

	bkt.mu.Lock()
	defer bkt.mu.Unlock()

	return bkt.ublaEnabled, bkt.ublaLockedTime, bkt.publicAccessPrevention, nil
}

const papEnforced = "enforced"

// papError is the 412 real GCS returns for a public grant on a bucket with
// public access prevention enforced.
func papError() error {
	const message = "Public access prevention is enforced on this bucket."

	return &driver.GCSAPIError{
		Status: http.StatusPreconditionFailed, Reason: "conditionNotMet", Message: message,
		Cause: cerrors.New(cerrors.FailedPrecondition, message),
	}
}

func publicEntity(entity string) bool {
	return entity == entityAllUsers || entity == entityAllAuthenticated
}

// publicACLBlocked rejects public ACL entries under public access prevention.
// The caller holds bkt.mu.
func publicACLBlocked(bkt *bucketMeta, entries []aclEntry) error {
	if bkt.publicAccessPrevention != papEnforced {
		return nil
	}

	for _, e := range entries {
		if publicEntity(e.Entity) {
			return papError()
		}
	}

	return nil
}

// publicPolicyBlocked rejects an IAM policy granting a public principal under
// public access prevention. The caller holds bkt.mu.
func publicPolicyBlocked(bkt *bucketMeta, policyJSON []byte) error {
	if bkt.publicAccessPrevention != papEnforced {
		return nil
	}

	var policy struct {
		Bindings []struct {
			Members []string `json:"members"`
		} `json:"bindings"`
	}

	if err := json.Unmarshal(policyJSON, &policy); err != nil {
		return cerrors.Newf(cerrors.InvalidArgument, "invalid IAM policy document: %v", err)
	}

	for _, b := range policy.Bindings {
		for _, member := range b.Members {
			if publicEntity(member) {
				return papError()
			}
		}
	}

	return nil
}
