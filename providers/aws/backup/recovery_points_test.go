package backup_test

import (
	"context"
	"reflect"
	"testing"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
	"github.com/stackshy/cloudemu/v2/providers/aws/backup"
	"github.com/stackshy/cloudemu/v2/services/backup/driver"
)

var errInUse = cerrors.New(cerrors.FailedPrecondition, "in use")

func (e *env) copyPoint(t *testing.T, arn string, lc *driver.Lifecycle) (*driver.CopyJob, error) {
	t.Helper()

	v, err := e.DescribeBackupVault(context.Background(), "vault")
	requireNoError(t, err)

	return e.StartCopyJob(context.Background(), &driver.StartCopyJobInput{
		RecoveryPointArn: arn, SourceBackupVaultName: "vault", DestinationBackupVaultArn: v.Arn, IamRoleArn: testRole, Lifecycle: lc,
	})
}

func (e *env) points(t *testing.T) []*driver.RecoveryPoint {
	t.Helper()

	points, _, err := e.ListRecoveryPointsByBackupVault(context.Background(), "vault", nil, driver.Page{})
	requireNoError(t, err)

	return points
}

func keepFor(n int64) func(*driver.StartBackupJobInput) {
	return func(in *driver.StartBackupJobInput) { in.Lifecycle = &driver.Lifecycle{DeleteAfterDays: days(n)} }
}

// TestCopyKeepsSourceRetention copies a backup some days after it was made. The
// copy has the creation date and, unless the request sets one, the retention of
// its source.
func TestCopyKeepsSourceRetention(t *testing.T) {
	for name, tc := range map[string]struct {
		lifecycle *driver.Lifecycle
		want      *int64
	}{
		"not set":    {nil, days(30)},
		"set":        {&driver.Lifecycle{DeleteAfterDays: days(60)}, days(60)},
		"indefinite": {&driver.Lifecycle{DeleteAfterDays: days(-1)}, nil},
	} {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t)
			src := e.start(t, keepFor(30))
			e.clock.Advance(10 * 24 * time.Hour)

			c, err := e.copyPoint(t, src.RecoveryPointArn, tc.lifecycle)
			requireNoError(t, err)

			p, err := e.DescribeRecoveryPoint(context.Background(), "vault", c.DestinationRecoveryPointArn)
			requireNoError(t, err)

			if !p.CreationDate.Equal(testStart) {
				t.Errorf("CreationDate = %s, want the source's %s", p.CreationDate, testStart)
			}

			if tc.want == nil {
				if p.DeleteAt != nil {
					t.Fatalf("DeleteAt = %s, want none", p.DeleteAt)
				}

				return
			}

			if at := testStart.AddDate(0, 0, int(*tc.want)); p.DeleteAt == nil || !p.DeleteAt.Equal(at) {
				t.Fatalf("DeleteAt = %v, want %s", p.DeleteAt, at)
			}
		})
	}
}

// TestCopyChecksSourceRetentionAgainstVaultLock copies without a lifecycle into
// a vault that limits retention.
func TestCopyChecksSourceRetentionAgainstVaultLock(t *testing.T) {
	e := newEnv(t)
	short, long := e.start(t, keepFor(5)), e.start(t, keepFor(20))

	requireNoError(t, e.PutBackupVaultLockConfiguration(context.Background(), &driver.PutVaultLockInput{
		Name: "vault", MinRetentionDays: days(7), MaxRetentionDays: days(30),
	}))

	for arn, want := range map[string]string{short.RecoveryPointArn: driver.StateFailed, long.RecoveryPointArn: driver.StateCompleted} {
		c, err := e.copyPoint(t, arn, nil)
		requireNoError(t, err)

		if c.State != want {
			t.Errorf("copy job = %s (%s), want %s", c.State, c.StatusMessage, want)
		}
	}
}

func TestCopyRejectsColdStorage(t *testing.T) {
	e := newEnv(t)
	j := e.start(t, func(in *driver.StartBackupJobInput) {
		in.ResourceArn = testTable
		in.Lifecycle = &driver.Lifecycle{MoveToColdStorageAfterDays: days(1)}
	})
	e.clock.Advance(25 * time.Hour)

	_, err := e.copyPoint(t, j.RecoveryPointArn, nil)
	requireException(t, err, driver.ExInvalidRequest)

	jobs, _, err := e.ListCopyJobs(context.Background(), nil, driver.Page{})
	requireNoError(t, err)

	if len(jobs) != 0 {
		t.Fatalf("a rejected copy left %d jobs", len(jobs))
	}
}

// TestBackupTokenOutlivesItsResource repeats a request after its resource was
// deleted.
func TestBackupTokenOutlivesItsResource(t *testing.T) {
	e := newEnv(t)
	token := func(in *driver.StartBackupJobInput) { in.IdempotencyToken = "t" }
	first := e.start(t, token)

	e.backend.gone = true

	if again := e.start(t, token); again.BackupJobID != first.BackupJobID {
		t.Fatalf("the repeated request started job %s, want %s", again.BackupJobID, first.BackupJobID)
	}
}

func TestUnsupportedBackupOptionsAreRefused(t *testing.T) {
	for name, tc := range map[string]struct {
		edit func(*driver.StartBackupJobInput)
		want string
	}{
		"index":        {func(in *driver.StartBackupJobInput) { in.Index = "ENABLED" }, driver.ExInvalidRequest},
		"bad index":    {func(in *driver.StartBackupJobInput) { in.Index = "YES" }, driver.ExInvalidParameter},
		"no index":     {func(in *driver.StartBackupJobInput) { in.Index = "DISABLED" }, ""},
		"air gapped":   {func(in *driver.StartBackupJobInput) { in.LogicallyAirGappedBackupVaultArn = "arn:v" }, driver.ExInvalidRequest},
		"without them": {func(*driver.StartBackupJobInput) {}, ""},
	} {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t)
			in := &driver.StartBackupJobInput{BackupVaultName: "vault", ResourceArn: testVolume, IamRoleArn: testRole}
			tc.edit(in)

			_, err := e.StartBackupJob(context.Background(), in)
			if tc.want == "" {
				requireNoError(t, err)

				return
			}

			requireException(t, err, tc.want)

			if e.backend.count() != 0 {
				t.Fatal("a refused request took a snapshot")
			}
		})
	}
}

// TestExpiredPointStaysUntilItsSnapshotIsDeleted ends a retention while the
// snapshot is in use.
func TestExpiredPointStaysUntilItsSnapshotIsDeleted(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	rec := &recorder{}
	j := e.start(t, keepFor(1))

	e.SetEventPublisher(rec)

	e.backend.discardErr = errInUse
	e.clock.Advance(48 * time.Hour)

	if !e.Tick(ctx, e.clock.Now()) || e.Tick(ctx, e.clock.Now()) {
		t.Fatal("Tick must report the expiry exactly once")
	}

	p, err := e.DescribeRecoveryPoint(ctx, "vault", j.RecoveryPointArn)
	requireNoError(t, err)

	if p.Status != driver.RecoveryPointExpired {
		t.Fatalf("status = %s, want EXPIRED", p.Status)
	}

	e.backend.discardErr = nil

	if !e.Tick(ctx, e.clock.Now()) {
		t.Fatal("Tick must report the deletion")
	}

	if n := len(e.points(t)); n != 0 || e.backend.count() != 0 {
		t.Fatalf("%d recovery points and %d snapshots are left", n, e.backend.count())
	}

	want := []string{"aws.backup/Recovery Point State Change/EXPIRED", "aws.backup/Recovery Point State Change/DELETING"}
	if !reflect.DeepEqual(rec.events, want) {
		t.Fatalf("events = %v, want %v", rec.events, want)
	}
}

// TestStoppedJobIsCleanedUpLater stops a job whose partial backup cannot be
// deleted yet. A legal hold does not keep that backup.
func TestStoppedJobIsCleanedUpLater(t *testing.T) {
	e := newEnv(t, config.WithAsyncSettle())
	ctx := context.Background()
	j := e.start(t)

	_, err := e.CreateLegalHold(ctx, &driver.LegalHold{Title: "t", Description: "d"})
	requireNoError(t, err)

	e.backend.discardErr = errInUse
	requireNoError(t, e.StopBackupJob(ctx, j.BackupJobID))

	if p := e.points(t); len(p) != 1 || p[0].Status != driver.RecoveryPointExpired {
		t.Fatalf("recovery points = %+v, want one EXPIRED", p)
	}

	e.backend.discardErr = nil
	e.Tick(ctx, e.clock.Now())

	if n := len(e.points(t)); n != 0 || e.backend.count() != 0 {
		t.Fatalf("%d recovery points and %d snapshots are left", n, e.backend.count())
	}
}

// TestDeletionCannotBeInterrupted uses a recovery point while its snapshot is
// being deleted.
func TestDeletionCannotBeInterrupted(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	arn := e.start(t).RecoveryPointArn

	var data snapshot.Segment

	e.backend.onDiscard = func() {
		_, err := e.UpdateRecoveryPointLifecycle(ctx, "vault", arn, &driver.Lifecycle{DeleteAfterDays: days(9)})
		requireException(t, err, driver.ExInvalidState)
		requireException(t, e.DeleteRecoveryPoint(ctx, "vault", arn), driver.ExInvalidState)

		_, err = e.copyPoint(t, arn, nil)
		requireException(t, err, driver.ExInvalidRequest)

		_, err = e.StartRestoreJob(ctx, &driver.StartRestoreJobInput{RecoveryPointArn: arn, Metadata: map[string]string{"target": "x"}})
		requireException(t, err, driver.ExInvalidRequest)

		p, err := e.DescribeRecoveryPoint(ctx, "vault", arn)
		requireNoError(t, err)

		if p.Status != driver.RecoveryPointDeleting {
			t.Errorf("status = %s, want DELETING", p.Status)
		}

		data, err = snapshottest.Take(ctx, e.Mock, snapshot.Options{})
		requireNoError(t, err)
	}

	requireNoError(t, e.DeleteRecoveryPoint(ctx, "vault", arn))

	if n := len(e.points(t)); n != 0 {
		t.Fatalf("%d recovery points are left", n)
	}

	// Nobody finishes that deletion after a restore, so the mark must be gone.
	fresh := backup.New(config.NewOptions(config.WithClock(e.clock)))
	requireNoError(t, fresh.Restore(ctx, data))

	p, err := fresh.DescribeRecoveryPoint(ctx, "vault", arn)
	requireNoError(t, err)

	if p.Status != driver.RecoveryPointCompleted {
		t.Fatalf("status after a restore = %s, want COMPLETED", p.Status)
	}
}

// TestLastRestoreTimeDoesNotGoBack finishes a restore inside a later one.
func TestLastRestoreTimeDoesNotGoBack(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	arn := e.start(t).RecoveryPointArn

	restore := func() {
		_, err := e.StartRestoreJob(ctx, &driver.StartRestoreJobInput{RecoveryPointArn: arn, Metadata: map[string]string{"target": "x"}})
		requireNoError(t, err)
	}

	e.backend.onRestore = func() {
		e.backend.onRestore = nil

		e.clock.Advance(time.Hour)
		restore()
	}
	restore()

	p, err := e.DescribeRecoveryPoint(ctx, "vault", arn)
	requireNoError(t, err)

	if want := testStart.Add(time.Hour); p.LastRestoreTime == nil || !p.LastRestoreTime.Equal(want) {
		t.Fatalf("LastRestoreTime = %v, want %s", p.LastRestoreTime, want)
	}
}
