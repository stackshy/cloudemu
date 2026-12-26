package blobstorage

import (
	"context"
	"net/http"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
	"github.com/stackshy/cloudemu/v2/services/storage/driver"
)

func requireOpError(t *testing.T, err error, code cerrors.Code, reason string) {
	t.Helper()

	require.Error(t, err)
	assert.Equal(t, code, cerrors.GetCode(err))
	assert.Equal(t, reason, cerrors.ReasonOf(err))
}

func TestContainerLeaseLifecycle(t *testing.T) {
	ctx := context.Background()
	m, clk := newMock()
	require.NoError(t, m.CreateBucket(ctx, "ctr"))

	props, err := m.ContainerLease(ctx, "ctr")
	require.NoError(t, err)
	assert.Equal(t, driver.LeaseProperties{Status: "unlocked", State: "available"}, props)

	res, err := m.AcquireContainerLease(ctx, "ctr", 15, "")
	require.NoError(t, err)
	require.NotEmpty(t, res.LeaseID)

	props, _ = m.ContainerLease(ctx, "ctr")
	assert.Equal(t, driver.LeaseProperties{Status: "locked", State: "leased", Duration: "fixed"}, props)

	_, err = m.AcquireContainerLease(ctx, "ctr", -1, "")
	requireOpError(t, err, cerrors.FailedPrecondition, "LeaseAlreadyPresent")

	// Delete must name the lease; a wrong id is a container-operation mismatch.
	requireOpError(t, m.CheckContainerLease(ctx, "ctr", "", true), cerrors.FailedPrecondition, "LeaseIdMissing")
	requireOpError(t, m.CheckContainerLease(ctx, "ctr", "other", true),
		http.StatusPreconditionFailed, "LeaseIdMismatchWithContainerOperation")
	require.NoError(t, m.CheckContainerLease(ctx, "ctr", res.LeaseID, true))
	require.NoError(t, m.CheckContainerLease(ctx, "ctr", "", false))

	_, err = m.RenewContainerLease(ctx, "ctr", res.LeaseID)
	require.NoError(t, err)

	changed, err := m.ChangeContainerLease(ctx, "ctr", res.LeaseID, "22222222-2222-2222-2222-222222222222")
	require.NoError(t, err)
	assert.Equal(t, "22222222-2222-2222-2222-222222222222", changed.LeaseID)

	// A fixed lease expires on its own.
	clk.Advance(16 * time.Second)

	props, _ = m.ContainerLease(ctx, "ctr")
	assert.Equal(t, "expired", props.State)
	assert.Equal(t, "unlocked", props.Status)

	_, err = m.ReleaseContainerLease(ctx, "ctr", changed.LeaseID)
	require.NoError(t, err)
	requireOpError(t, m.CheckContainerLease(ctx, "ctr", changed.LeaseID, true),
		http.StatusPreconditionFailed, "LeaseNotPresentWithContainerOperation")
}

func TestContainerLeaseBreakStates(t *testing.T) {
	ctx := context.Background()
	m, clk := newMock()
	require.NoError(t, m.CreateBucket(ctx, "ctr"))

	_, err := m.BreakContainerLease(ctx, "ctr", nil)
	requireOpError(t, err, cerrors.FailedPrecondition, "LeaseNotPresentWithLeaseOperation")

	res, err := m.AcquireContainerLease(ctx, "ctr", -1, "11111111-1111-1111-1111-111111111111")
	require.NoError(t, err)

	period := int32(10)
	leaseTime, err := m.BreakContainerLease(ctx, "ctr", &period)
	require.NoError(t, err)
	assert.Equal(t, int32(10), leaseTime)

	props, _ := m.ContainerLease(ctx, "ctr")
	assert.Equal(t, driver.LeaseProperties{Status: "locked", State: "breaking"}, props)

	_, err = m.AcquireContainerLease(ctx, "ctr", -1, "")
	requireOpError(t, err, cerrors.FailedPrecondition, "LeaseIsBreakingAndCannotBeAcquired")

	_, err = m.ChangeContainerLease(ctx, "ctr", res.LeaseID, "33333333-3333-3333-3333-333333333333")
	requireOpError(t, err, cerrors.FailedPrecondition, "LeaseIsBreakingAndCannotBeChanged")

	clk.Advance(11 * time.Second)

	props, _ = m.ContainerLease(ctx, "ctr")
	assert.Equal(t, driver.LeaseProperties{Status: "unlocked", State: "broken"}, props)

	_, err = m.RenewContainerLease(ctx, "ctr", res.LeaseID)
	requireOpError(t, err, cerrors.FailedPrecondition, "LeaseIsBrokenAndCannotBeRenewed")

	_, err = m.AcquireContainerLease(ctx, "ctr", 5, "")
	requireOpError(t, err, cerrors.InvalidArgument, "InvalidHeaderValue")

	_, err = m.AcquireContainerLease(ctx, "ctr", 30, "")
	require.NoError(t, err, "a broken lease can be acquired again")

	_, err = m.AcquireContainerLease(ctx, "missing", -1, "")
	require.Error(t, err)
}

func TestBlobLeaseProperties(t *testing.T) {
	ctx := context.Background()
	m, _ := newMock()
	require.NoError(t, m.CreateBucket(ctx, "ctr"))
	require.NoError(t, m.PutObject(ctx, "ctr", "b", []byte("x"), "text/plain", nil))

	props, err := m.BlobLease(ctx, "ctr", "b")
	require.NoError(t, err)
	assert.Equal(t, driver.LeaseProperties{Status: "unlocked", State: "available"}, props)

	_, err = m.AcquireLease(ctx, "ctr", "b", -1, "")
	require.NoError(t, err)

	props, _ = m.BlobLease(ctx, "ctr", "b")
	assert.Equal(t, driver.LeaseProperties{Status: "locked", State: "leased", Duration: "infinite"}, props)

	_, err = m.AcquireLease(ctx, "ctr", "b", 61, "")
	requireOpError(t, err, cerrors.InvalidArgument, "InvalidHeaderValue")
}

func TestContainerLeaseSnapshotRoundTrip(t *testing.T) {
	ctx := context.Background()
	m, _ := newMock()
	require.NoError(t, m.CreateBucket(ctx, "ctr"))

	res, err := m.AcquireContainerLease(ctx, "ctr", -1, "")
	require.NoError(t, err)

	snap, err := snapshottest.Take(ctx, m, snapshot.Options{IncludeBodies: true})
	require.NoError(t, err)

	restored, _ := newMock()
	require.NoError(t, restored.Restore(ctx, snap))

	props, err := restored.ContainerLease(ctx, "ctr")
	require.NoError(t, err)
	assert.Equal(t, "leased", props.State)
	require.NoError(t, restored.CheckContainerLease(ctx, "ctr", res.LeaseID, true))
}

func TestLeaseHeaderValidation(t *testing.T) {
	ctx := context.Background()
	m, _ := newMock()
	require.NoError(t, m.CreateBucket(ctx, "ctr"))

	_, err := m.AcquireContainerLease(ctx, "ctr", -1, "notaguid")
	requireOpError(t, err, cerrors.InvalidArgument, "InvalidHeaderValue")

	for _, id := range []string{
		"11111111-1111-1111-1111-111111111111",
		"{11111111-1111-1111-1111-111111111111}",
		"(11111111111111111111111111111111)",
	} {
		_, err = m.AcquireContainerLease(ctx, "ctr", -1, id)
		require.NoError(t, err, "GUID form %q", id)

		_, err = m.ReleaseContainerLease(ctx, "ctr", id)
		require.NoError(t, err)
	}

	res, err := m.AcquireContainerLease(ctx, "ctr", -1, "")
	require.NoError(t, err)

	_, err = m.ChangeContainerLease(ctx, "ctr", res.LeaseID, "1111-zzzz")
	requireOpError(t, err, cerrors.InvalidArgument, "InvalidHeaderValue")

	for _, p := range []int32{-1, 61} {
		period := p
		_, err = m.BreakContainerLease(ctx, "ctr", &period)
		requireOpError(t, err, cerrors.InvalidArgument, "InvalidHeaderValue")
	}

	require.NoError(t, m.PutObject(ctx, "ctr", "b", []byte("x"), "text/plain", nil))

	_, err = m.AcquireLease(ctx, "ctr", "b", -1, "bad")
	requireOpError(t, err, cerrors.InvalidArgument, "InvalidHeaderValue")
}

// Delete Container checks the lease and deletes as one step: whichever of a
// concurrent Acquire and Delete wins, a container is never deleted while a
// lease granted to the other caller is active.
func TestDeleteLeasedContainerIsAtomic(t *testing.T) {
	ctx := context.Background()

	for i := 0; i < 200; i++ {
		m, _ := newMock()
		require.NoError(t, m.CreateBucket(ctx, "ctr"))
		require.NoError(t, m.PutObject(ctx, "ctr", "b", []byte("x"), "text/plain", nil))

		var (
			wg               sync.WaitGroup
			acqErr, deleteEr error
		)

		wg.Add(2)

		go func() {
			defer wg.Done()

			_, acqErr = m.AcquireContainerLease(ctx, "ctr", -1, "")
		}()

		go func() {
			defer wg.Done()

			deleteEr = m.DeleteLeasedContainer(ctx, "ctr", "")
		}()

		wg.Wait()

		if acqErr == nil {
			// The lease was granted, so the delete must have been refused.
			require.Error(t, deleteEr, "run %d: container deleted under a granted lease", i)

			_, err := m.ContainerLease(ctx, "ctr")
			require.NoError(t, err, "run %d: leased container is gone", i)
		}
	}
}

func TestDeleteLeasedContainerRemovesBlobs(t *testing.T) {
	ctx := context.Background()
	m, _ := newMock()
	require.NoError(t, m.CreateBucket(ctx, "ctr"))
	require.NoError(t, m.PutObject(ctx, "ctr", "b", []byte("x"), "text/plain", nil))

	res, err := m.AcquireContainerLease(ctx, "ctr", -1, "")
	require.NoError(t, err)

	requireOpError(t, m.DeleteLeasedContainer(ctx, "ctr", ""), cerrors.FailedPrecondition, "LeaseIdMissing")
	require.NoError(t, m.DeleteLeasedContainer(ctx, "ctr", res.LeaseID))

	_, err = m.ContainerLease(ctx, "ctr")
	require.Error(t, err)

	require.NoError(t, m.CreateBucket(ctx, "ctr"))

	list, err := m.ListObjects(ctx, "ctr", driver.ListOptions{})
	require.NoError(t, err)
	assert.Empty(t, list.Objects, "a recreated container starts empty")
}

// A proposed lease id in any GUID form is stored and returned in the
// lower-case hyphenated form, and later requests match it by value.
func TestLeaseIDsCompareAsGUIDs(t *testing.T) {
	ctx := context.Background()
	m, _ := newMock()
	require.NoError(t, m.CreateBucket(ctx, "ctr"))

	res, err := m.AcquireContainerLease(ctx, "ctr", -1, "{AAAAAAAA-1111-1111-1111-111111111111}")
	require.NoError(t, err)
	assert.Equal(t, "aaaaaaaa-1111-1111-1111-111111111111", res.LeaseID)

	require.NoError(t, m.CheckContainerLease(ctx, "ctr", "AAAAAAAA111111111111111111111111", true))
	require.NoError(t, m.DeleteLeasedContainer(ctx, "ctr", "aaaaaaaa-1111-1111-1111-111111111111"))
}
