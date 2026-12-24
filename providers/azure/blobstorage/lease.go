package blobstorage

import (
	"context"
	"net/http"
	"strings"
	"time"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/idgen"
	"github.com/stackshy/cloudemu/v2/services/storage/driver"
)

// Compile-time check that Mock satisfies the optional AzureLeases capability.
var _ driver.AzureLeases = (*Mock)(nil)

// Lease status and duration values reported by Get Properties and List.
const (
	// leaseBreakMaxSec is the longest x-ms-lease-break-period.
	leaseBreakMaxSec = 60
	// guidDigits and guidHyphenatedLen are the lengths of a GUID written as
	// 32 hex digits and in 8-4-4-4-12 form.
	guidDigits        = 32
	guidHyphenatedLen = 36

	leaseStatusLocked       = "locked"
	leaseStatusUnlocked     = "unlocked"
	leaseStateAvailableWire = "available"
	leaseDurationFixed      = "fixed"
	leaseDurationInfinity   = "infinite"
)

// leaseRecord is the Lease Blob / Lease Container state shared by blobs and
// containers. state is one of leaseStateAvailable (""), leaseStateLeased,
// leaseStateBreaking or leaseStateBroken; a leased or breaking lease moves to
// expired or broken lazily (see effectiveState) once its deadline passes, with
// no background timer.
type leaseRecord struct {
	leaseState       string
	leaseID          string
	leaseDurationSec int32
	leaseExpiresAt   time.Time
	leaseBreakAt     time.Time
	// leaseModTimeAtAcquire is the resource's LastModified at the last
	// successful Acquire/Renew, used to detect "modified since lease" on a
	// Renew of an expired-but-unreleased lease.
	leaseModTimeAtAcquire string
}

// leaseSnapshot is the persisted form of a container's leaseRecord.
type leaseSnapshot struct {
	State            string    `json:"state,omitempty"`
	ID               string    `json:"id,omitempty"`
	DurationSec      int32     `json:"durationSec,omitempty"`
	ExpiresAt        time.Time `json:"expiresAt,omitempty"`
	BreakAt          time.Time `json:"breakAt,omitempty"`
	ModTimeAtAcquire string    `json:"modTimeAtAcquire,omitempty"`
}

func (l *leaseRecord) snapshot() *leaseSnapshot {
	if l.leaseState == leaseStateAvailable {
		return nil
	}

	return &leaseSnapshot{
		State: l.leaseState, ID: l.leaseID, DurationSec: l.leaseDurationSec,
		ExpiresAt: l.leaseExpiresAt, BreakAt: l.leaseBreakAt, ModTimeAtAcquire: l.leaseModTimeAtAcquire,
	}
}

func restoreLease(s *leaseSnapshot) leaseRecord {
	if s == nil {
		return leaseRecord{}
	}

	return leaseRecord{
		leaseState: s.State, leaseID: s.ID, leaseDurationSec: s.DurationSec,
		leaseExpiresAt: s.ExpiresAt, leaseBreakAt: s.BreakAt, leaseModTimeAtAcquire: s.ModTimeAtAcquire,
	}
}

// effectiveState computes the current lease state, applying the
// leased->expired and breaking->broken transitions real Azure ties to elapsed
// time. Pure: lease-management calls persist any transition themselves.
func (l *leaseRecord) effectiveState(now time.Time) string {
	switch l.leaseState {
	case leaseStateLeased:
		if !l.leaseExpiresAt.IsZero() && !now.Before(l.leaseExpiresAt) {
			return leaseStateExpired
		}

		return leaseStateLeased
	case leaseStateBreaking:
		if !l.leaseBreakAt.IsZero() && !now.Before(l.leaseBreakAt) {
			return leaseStateBroken
		}

		return leaseStateBreaking
	case leaseStateBroken:
		return leaseStateBroken
	default:
		return leaseStateAvailable
	}
}

// properties renders the lease as Get Properties reports it.
func (l *leaseRecord) properties(now time.Time) driver.LeaseProperties {
	state := l.effectiveState(now)

	switch state {
	case leaseStateLeased:
		duration := leaseDurationFixed
		if l.leaseDurationSec == leaseDurationInfinite {
			duration = leaseDurationInfinity
		}

		return driver.LeaseProperties{Status: leaseStatusLocked, State: state, Duration: duration}
	case leaseStateBreaking:
		return driver.LeaseProperties{Status: leaseStatusLocked, State: state}
	case leaseStateAvailable:
		return driver.LeaseProperties{Status: leaseStatusUnlocked, State: leaseStateAvailableWire}
	default:
		return driver.LeaseProperties{Status: leaseStatusUnlocked, State: state}
	}
}

// reset clears the lease entirely (Available, no lease id).
func (l *leaseRecord) reset() {
	*l = leaseRecord{}
}

// grant puts the lease into the Leased state under leaseID for
// durationSeconds, starting from now.
func (l *leaseRecord) grant(now time.Time, leaseID string, durationSeconds int32, lastModified string) {
	l.leaseState = leaseStateLeased
	l.leaseID = leaseID
	l.leaseDurationSec = durationSeconds

	if durationSeconds == leaseDurationInfinite {
		l.leaseExpiresAt = time.Time{}
	} else {
		l.leaseExpiresAt = now.Add(time.Duration(durationSeconds) * time.Second)
	}

	l.leaseBreakAt = time.Time{}
	l.leaseModTimeAtAcquire = lastModified
}

// leaseManagementError builds the 409 Conflict a lease-management call
// (acquire/renew/change/release/break) returns when it cannot proceed given
// the current lease state.
func leaseManagementError(code, msg string) error {
	return &driver.BlobOpError{Status: http.StatusConflict, Code: code, Message: msg}
}

func leaseMismatch() error {
	return leaseManagementError("LeaseIdMismatchWithLeaseOperation",
		"The lease ID specified did not match the lease ID for the resource with the specified lease operation.")
}

func leaseNotPresent() error {
	return leaseManagementError("LeaseNotPresentWithLeaseOperation", "There is currently no lease on the resource.")
}

// validLeaseDuration reports whether d is -1 (infinite) or 15-60 seconds.
// A bad value is 400 InvalidHeaderValue.
func validLeaseDuration(d int32) error {
	if d == leaseDurationInfinite || (d >= leaseDurationMinSec && d <= leaseDurationMaxSec) {
		return nil
	}

	return invalidLeaseHeader("x-ms-lease-duration", "must be -1 or 15-60")
}

// invalidLeaseHeader is the 400 InvalidHeaderValue a malformed lease header
// gets.
func invalidLeaseHeader(header, rule string) error {
	return &driver.BlobOpError{
		Status: http.StatusBadRequest, Code: codeInvalidHeaderValue,
		Message: "The value for one of the HTTP headers is not in the correct format: " + header + " " + rule + ".",
	}
}

// validProposedLeaseID checks x-ms-proposed-lease-id is a GUID, in any of the
// string forms .NET Guid.Parse accepts (hyphenated, 32 digits, or wrapped in
// braces or parentheses).
func validProposedLeaseID(id string) error {
	if isGUID(id) {
		return nil
	}

	return invalidLeaseHeader("x-ms-proposed-lease-id", "must be a GUID")
}

func isGUID(s string) bool {
	s = unwrapGUID(s)

	switch len(s) {
	case guidDigits:
		return isHex(s)
	case guidHyphenatedLen:
		return s[8] == '-' && s[13] == '-' && s[18] == '-' && s[23] == '-' &&
			isHex(s[:8]+s[9:13]+s[14:18]+s[19:23]+s[24:])
	default:
		return false
	}
}

// canonicalGUID writes a GUID in the lower-case 8-4-4-4-12 form Azure
// returns, whichever accepted form it arrived in; anything else is returned
// unchanged.
func canonicalGUID(s string) string {
	if !isGUID(s) {
		return s
	}

	h := strings.ToLower(strings.ReplaceAll(unwrapGUID(s), "-", ""))

	return h[:8] + "-" + h[8:12] + "-" + h[12:16] + "-" + h[16:20] + "-" + h[20:]
}

// isLease reports whether id names this lease, comparing GUIDs by value so
// {A...} and a... match.
func (l *leaseRecord) isLease(id string) bool {
	return id != "" && canonicalGUID(id) == canonicalGUID(l.leaseID)
}

// unwrapGUID strips the braces or parentheses a GUID string may be wrapped in.
func unwrapGUID(s string) string {
	if s == "" {
		return s
	}

	if (s[0] == '{' && s[len(s)-1] == '}') || (s[0] == '(' && s[len(s)-1] == ')') {
		return s[1 : len(s)-1]
	}

	return s
}

func isHex(s string) bool {
	for i := 0; i < len(s); i++ {
		c := s[i]
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') && (c < 'A' || c > 'F') {
			return false
		}
	}

	return true
}

// validBreakPeriod checks an x-ms-lease-break-period is 0-60 seconds.
func validBreakPeriod(breakPeriod *int32) error {
	if breakPeriod != nil && (*breakPeriod < 0 || *breakPeriod > leaseBreakMaxSec) {
		return invalidLeaseHeader("x-ms-lease-break-period", "must be 0-60")
	}

	return nil
}

// acquire follows the acquire-outcome table of the Lease Blob doc
// (https://learn.microsoft.com/en-us/rest/api/storageservices/lease-blob).
func (l *leaseRecord) acquire(now time.Time, durationSeconds int32, proposedLeaseID, lastModified string) (string, error) {
	if err := validLeaseDuration(durationSeconds); err != nil {
		return "", err
	}

	if proposedLeaseID != "" {
		if err := validProposedLeaseID(proposedLeaseID); err != nil {
			return "", err
		}
	}

	switch l.effectiveState(now) {
	case leaseStateBreaking:
		return "", leaseManagementError("LeaseIsBreakingAndCannotBeAcquired",
			"There is already a lease present and the lease is breaking, so it cannot be acquired.")
	case leaseStateLeased:
		if proposedLeaseID == "" || !l.isLease(proposedLeaseID) {
			return "", leaseManagementError("LeaseAlreadyPresent", "There is already a lease present.")
		}
	}

	leaseID := canonicalGUID(proposedLeaseID)
	if leaseID == "" {
		leaseID = idgen.SyntheticGUID(idgen.GenerateID("lease-"))
	}

	l.grant(now, leaseID, durationSeconds, lastModified)

	return leaseID, nil
}

// renew resets the lease's duration clock. A lease that has merely expired can
// still be renewed with its old id, but only if the resource has not changed
// since: otherwise someone else took and released it in between.
func (l *leaseRecord) renew(now time.Time, leaseID, lastModified string) error {
	state := l.effectiveState(now)

	switch {
	case state == leaseStateAvailable:
		return leaseNotPresent()
	case leaseID == "" || !l.isLease(leaseID):
		return leaseMismatch()
	case state == leaseStateBroken || state == leaseStateBreaking:
		return leaseManagementError("LeaseIsBrokenAndCannotBeRenewed",
			"The lease ID matched, but the lease has been broken explicitly and cannot be renewed.")
	case state == leaseStateExpired && l.leaseModTimeAtAcquire != lastModified:
		return leaseMismatch()
	}

	l.grant(now, l.leaseID, l.leaseDurationSec, lastModified)

	return nil
}

// change swaps the lease id. Changing to the id the lease already has is a
// no-op success, as in the Lease Blob outcome table.
func (l *leaseRecord) change(now time.Time, leaseID, proposedLeaseID string) error {
	if proposedLeaseID == "" {
		return cerrors.New(cerrors.InvalidArgument, "x-ms-proposed-lease-id is required for change")
	}

	if err := validProposedLeaseID(proposedLeaseID); err != nil {
		return err
	}

	state := l.effectiveState(now)

	switch {
	case state == leaseStateAvailable || state == leaseStateExpired || state == leaseStateBroken:
		return leaseNotPresent()
	case !l.isLease(leaseID) && !l.isLease(proposedLeaseID):
		return leaseMismatch()
	case state == leaseStateBreaking:
		return leaseManagementError("LeaseIsBreakingAndCannotBeChanged",
			"The lease ID matched, but the lease is currently in breaking state and cannot be changed.")
	}

	l.leaseID = canonicalGUID(proposedLeaseID)

	return nil
}

// release frees the lease so a new Acquire succeeds at once.
func (l *leaseRecord) release(now time.Time, leaseID string) error {
	if l.effectiveState(now) == leaseStateAvailable || leaseID == "" || !l.isLease(leaseID) {
		return leaseMismatch()
	}

	l.reset()

	return nil
}

// breakLease breaks the lease. With no break period a fixed lease breaks
// after its remaining time and an infinite lease at once; a period caps (and
// for an already-breaking lease can only shorten) the wait.
func (l *leaseRecord) breakLease(now time.Time, breakPeriod *int32) (int32, error) {
	state := l.effectiveState(now)

	switch state {
	case leaseStateAvailable:
		return 0, leaseNotPresent()
	case leaseStateBroken:
		return 0, nil
	case leaseStateExpired:
		l.leaseState = leaseStateBroken
		l.leaseBreakAt = time.Time{}

		return 0, nil
	}

	breakAfter := l.breakAfter(now, breakPeriod)
	if state == leaseStateBreaking {
		if remaining := l.leaseBreakAt.Sub(now); remaining > 0 && breakAfter > remaining {
			breakAfter = remaining
		}
	}

	if breakAfter <= 0 {
		l.leaseState = leaseStateBroken
		l.leaseBreakAt = time.Time{}

		return 0, nil
	}

	l.leaseState = leaseStateBreaking
	l.leaseBreakAt = now.Add(breakAfter)

	return int32(breakAfter.Seconds()), nil
}

// breakAfter resolves how long from now a Leased/Breaking lease takes to
// break: a break period only shortens a fixed lease's remaining time, and an
// infinite lease with no period breaks immediately.
func (l *leaseRecord) breakAfter(now time.Time, breakPeriod *int32) time.Duration {
	var remaining time.Duration
	if l.leaseDurationSec != leaseDurationInfinite && !l.leaseExpiresAt.IsZero() {
		if remaining = l.leaseExpiresAt.Sub(now); remaining < 0 {
			remaining = 0
		}
	}

	if breakPeriod == nil {
		return remaining
	}

	candidate := time.Duration(*breakPeriod) * time.Second

	if l.leaseDurationSec != leaseDurationInfinite && candidate > remaining {
		return remaining
	}

	return candidate
}

// writeLeaseError builds the 412 a write that must name the lease returns
// (see the Delete Blob / Delete Container docs), unlike the 409s of
// lease-management calls.
func writeLeaseError(code, msg string) error {
	return &driver.BlobOpError{Status: http.StatusPreconditionFailed, Code: code, Message: msg}
}

// check validates a write's x-ms-lease-id against the lease. subject is
// "Blob" or "Container" and picks the operation-specific error codes. When
// requireID is false a missing header passes even while leased (Set Container
// Metadata and ACL only check a supplied id).
func (l *leaseRecord) check(now time.Time, headerLeaseID, subject string, requireID bool) error {
	switch l.effectiveState(now) {
	case leaseStateLeased, leaseStateBreaking:
		if headerLeaseID == "" {
			if !requireID {
				return nil
			}

			return writeLeaseError("LeaseIdMissing",
				"There is currently a lease on the "+subjectNoun(subject)+" and no lease ID was specified in the request.")
		}

		if !l.isLease(headerLeaseID) {
			return writeLeaseError("LeaseIdMismatchWith"+subject+"Operation",
				"The lease ID specified did not match the lease ID for the "+subjectNoun(subject)+".")
		}

		return nil
	default:
		if headerLeaseID != "" {
			return writeLeaseError("LeaseNotPresentWith"+subject+"Operation",
				"There is currently no lease on the "+subjectNoun(subject)+".")
		}

		return nil
	}
}

func subjectNoun(subject string) string {
	if subject == leaseSubjectContainer {
		return "container"
	}

	return "blob"
}

const (
	leaseSubjectBlob      = "Blob"
	leaseSubjectContainer = "Container"
)

func leaseResult(leaseID, etag, lastModified string) *driver.BlobLeaseResult {
	return &driver.BlobLeaseResult{LeaseID: leaseID, ETag: etag, LastModified: lastModified}
}

// AcquireLease acquires a lease on a blob.
func (m *Mock) AcquireLease(
	_ context.Context, container, blob string, durationSeconds int32, proposedLeaseID string,
) (*driver.BlobLeaseResult, error) {
	if err := validLeaseDuration(durationSeconds); err != nil {
		return nil, err
	}

	obj, err := m.getBlobObject(container, blob)
	if err != nil {
		return nil, err
	}

	obj.mu.Lock()
	defer obj.mu.Unlock()

	leaseID, err := obj.acquire(m.opts.Clock.Now().UTC(), durationSeconds, proposedLeaseID, obj.LastModified)
	if err != nil {
		return nil, err
	}

	return leaseResult(leaseID, obj.ETag, obj.LastModified), nil
}

// RenewLease renews the blob's current lease, resetting its duration clock.
func (m *Mock) RenewLease(_ context.Context, container, blob, leaseID string) (*driver.BlobLeaseResult, error) {
	obj, err := m.getBlobObject(container, blob)
	if err != nil {
		return nil, err
	}

	obj.mu.Lock()
	defer obj.mu.Unlock()

	if err := obj.renew(m.opts.Clock.Now().UTC(), leaseID, obj.LastModified); err != nil {
		return nil, err
	}

	return leaseResult(obj.leaseID, obj.ETag, obj.LastModified), nil
}

// ChangeLease changes the blob's lease id from leaseID to proposedLeaseID.
func (m *Mock) ChangeLease(
	_ context.Context, container, blob, leaseID, proposedLeaseID string,
) (*driver.BlobLeaseResult, error) {
	if proposedLeaseID == "" {
		return nil, cerrors.New(cerrors.InvalidArgument, "x-ms-proposed-lease-id is required for change")
	}

	obj, err := m.getBlobObject(container, blob)
	if err != nil {
		return nil, err
	}

	obj.mu.Lock()
	defer obj.mu.Unlock()

	if err := obj.change(m.opts.Clock.Now().UTC(), leaseID, proposedLeaseID); err != nil {
		return nil, err
	}

	return leaseResult(proposedLeaseID, obj.ETag, obj.LastModified), nil
}

// ReleaseLease releases the blob's current lease.
func (m *Mock) ReleaseLease(_ context.Context, container, blob, leaseID string) (*driver.BlobLeaseResult, error) {
	obj, err := m.getBlobObject(container, blob)
	if err != nil {
		return nil, err
	}

	obj.mu.Lock()
	defer obj.mu.Unlock()

	if err := obj.release(m.opts.Clock.Now().UTC(), leaseID); err != nil {
		return nil, err
	}

	return leaseResult("", obj.ETag, obj.LastModified), nil
}

// BreakLease breaks the blob's current lease.
func (m *Mock) BreakLease(_ context.Context, container, blob string, breakPeriod *int32) (int32, error) {
	if err := validBreakPeriod(breakPeriod); err != nil {
		return 0, err
	}

	obj, err := m.getBlobObject(container, blob)
	if err != nil {
		return 0, err
	}

	obj.mu.Lock()
	defer obj.mu.Unlock()

	return obj.breakLease(m.opts.Clock.Now().UTC(), breakPeriod)
}

// CheckBlobLease validates a write/delete request's x-ms-lease-id header
// against any active lease on the blob.
func (m *Mock) CheckBlobLease(_ context.Context, container, blob, headerLeaseID string) error {
	ctr, ok := m.containers.Get(container)
	if !ok {
		return nil // let the caller's own existence check surface NotFound.
	}

	obj, ok := ctr.objects.Get(blob)
	if !ok {
		return nil
	}

	obj.mu.Lock()
	defer obj.mu.Unlock()

	return obj.check(m.opts.Clock.Now().UTC(), headerLeaseID, leaseSubjectBlob, true)
}

// BlobLease reports a live blob's lease state.
func (m *Mock) BlobLease(_ context.Context, container, blob string) (driver.LeaseProperties, error) {
	obj, err := m.getBlobObject(container, blob)
	if err != nil {
		return driver.LeaseProperties{}, err
	}

	obj.mu.Lock()
	defer obj.mu.Unlock()

	return obj.properties(m.opts.Clock.Now().UTC()), nil
}

// withContainerLease runs fn on a container's lease under the container lock.
func (m *Mock) withContainerLease(container string, fn func(c *containerMeta, now time.Time) error) error {
	ctr, ok := m.containers.Get(container)
	if !ok {
		return cerrors.Newf(cerrors.NotFound, "container %q not found", container)
	}

	ctr.mu.Lock()
	defer ctr.mu.Unlock()

	return fn(ctr, m.opts.Clock.Now().UTC())
}

// mutateContainerLease is withContainerLease for the lease actions, which a
// container being deleted refuses with 409 ContainerBeingDeleted.
func (m *Mock) mutateContainerLease(container string, fn func(c *containerMeta, now time.Time) error) error {
	return m.withContainerLease(container, func(c *containerMeta, now time.Time) error {
		if c.deleting {
			return containerBeingDeleted()
		}

		return fn(c, now)
	})
}

// AcquireContainerLease acquires a lease on a container (Lease Container).
// https://learn.microsoft.com/en-us/rest/api/storageservices/lease-container
func (m *Mock) AcquireContainerLease(
	_ context.Context, container string, durationSeconds int32, proposedLeaseID string,
) (*driver.BlobLeaseResult, error) {
	var res *driver.BlobLeaseResult

	err := m.mutateContainerLease(container, func(c *containerMeta, now time.Time) error {
		id, err := c.lease.acquire(now, durationSeconds, proposedLeaseID, c.CreatedAt)
		res = leaseResult(id, "", c.CreatedAt)

		return err
	})
	if err != nil {
		return nil, err
	}

	return res, nil
}

// RenewContainerLease renews a container's lease.
func (m *Mock) RenewContainerLease(_ context.Context, container, leaseID string) (*driver.BlobLeaseResult, error) {
	var res *driver.BlobLeaseResult

	err := m.mutateContainerLease(container, func(c *containerMeta, now time.Time) error {
		res = leaseResult(leaseID, "", c.CreatedAt)

		return c.lease.renew(now, leaseID, c.CreatedAt)
	})
	if err != nil {
		return nil, err
	}

	return res, nil
}

// ChangeContainerLease changes a container's lease id.
func (m *Mock) ChangeContainerLease(
	_ context.Context, container, leaseID, proposedLeaseID string,
) (*driver.BlobLeaseResult, error) {
	var res *driver.BlobLeaseResult

	err := m.mutateContainerLease(container, func(c *containerMeta, now time.Time) error {
		res = leaseResult(proposedLeaseID, "", c.CreatedAt)

		return c.lease.change(now, leaseID, proposedLeaseID)
	})
	if err != nil {
		return nil, err
	}

	return res, nil
}

// ReleaseContainerLease releases a container's lease.
func (m *Mock) ReleaseContainerLease(_ context.Context, container, leaseID string) (*driver.BlobLeaseResult, error) {
	var res *driver.BlobLeaseResult

	err := m.mutateContainerLease(container, func(c *containerMeta, now time.Time) error {
		res = leaseResult("", "", c.CreatedAt)

		return c.lease.release(now, leaseID)
	})
	if err != nil {
		return nil, err
	}

	return res, nil
}

// BreakContainerLease breaks a container's lease.
func (m *Mock) BreakContainerLease(_ context.Context, container string, breakPeriod *int32) (int32, error) {
	if err := validBreakPeriod(breakPeriod); err != nil {
		return 0, err
	}

	var leaseTime int32

	err := m.mutateContainerLease(container, func(c *containerMeta, now time.Time) error {
		var err error
		leaseTime, err = c.lease.breakLease(now, breakPeriod)

		return err
	})

	return leaseTime, err
}

// CheckContainerLease validates a container operation's x-ms-lease-id.
func (m *Mock) CheckContainerLease(_ context.Context, container, headerLeaseID string, requireID bool) error {
	return m.withContainerLease(container, func(c *containerMeta, now time.Time) error {
		return c.lease.check(now, headerLeaseID, leaseSubjectContainer, requireID)
	})
}

// DeleteLeasedContainer deletes a container and its blobs once headerLeaseID
// passes the lease check. The check and the deleting mark are taken under the
// container lock, so a lease acquired after the check is refused with 409
// ContainerBeingDeleted instead of being silently deleted.
func (m *Mock) DeleteLeasedContainer(ctx context.Context, container, headerLeaseID string) error {
	err := m.withContainerLease(container, func(c *containerMeta, now time.Time) error {
		if c.deleting {
			return containerBeingDeleted()
		}

		if err := c.lease.check(now, headerLeaseID, leaseSubjectContainer, true); err != nil {
			return err
		}

		c.deleting = true

		return nil
	})
	if err != nil {
		return err
	}

	if err := m.deleteContainerBlobs(ctx, container); err != nil {
		_ = m.withContainerLease(container, func(c *containerMeta, _ time.Time) error {
			c.deleting = false
			return nil
		})

		return err
	}

	m.containers.Delete(container)
	m.endLegacy(container)

	return nil
}

// deleteContainerBlobs removes every blob through DeleteObject, so soft
// delete, immutability, byte purge and events apply as for Delete Blob.
func (m *Mock) deleteContainerBlobs(ctx context.Context, container string) error {
	ctr, ok := m.containers.Get(container)
	if !ok {
		return cerrors.Newf(cerrors.NotFound, "container %q not found", container)
	}

	for _, key := range ctr.objects.Keys() {
		if err := m.DeleteObject(ctx, container, key); err != nil && !cerrors.IsNotFound(err) {
			return err
		}
	}

	return nil
}

func containerBeingDeleted() error {
	return &driver.BlobOpError{
		Status: http.StatusConflict, Code: "ContainerBeingDeleted",
		Message: "The specified container is being deleted.",
	}
}

// ContainerLease reports a container's lease state.
func (m *Mock) ContainerLease(_ context.Context, container string) (driver.LeaseProperties, error) {
	var props driver.LeaseProperties

	err := m.withContainerLease(container, func(c *containerMeta, now time.Time) error {
		props = c.lease.properties(now)
		return nil
	})

	return props, err
}

// carryOverLease copies an existing blob's lease onto the replacement object
// built by an overwrite (Put Blob / Commit Block List / Copy Blob), so an
// authorized write does not silently clear an active lease.
func (m *Mock) carryOverLease(ctr *containerMeta, key string, next *blobObject) {
	prev, ok := ctr.objects.Get(key)
	if !ok {
		return
	}

	prev.mu.Lock()
	defer prev.mu.Unlock()

	next.leaseRecord = prev.leaseRecord

	// A write authorized under an active lease advances the blob's
	// last-modified; record it as the lease's reference time so a later renew
	// of that same lease (after it expires) still treats the blob as
	// unmodified by anyone else.
	if s := prev.effectiveState(m.opts.Clock.Now().UTC()); s == leaseStateLeased || s == leaseStateBreaking {
		next.leaseModTimeAtAcquire = next.LastModified
	}
}
