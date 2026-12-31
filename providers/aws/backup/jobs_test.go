package backup_test

import (
	"context"
	"encoding/json"
	"fmt"
	"reflect"
	"sync"
	"testing"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
	"github.com/stackshy/cloudemu/v2/providers/aws/backup"
	"github.com/stackshy/cloudemu/v2/services/backup/driver"
	mondriver "github.com/stackshy/cloudemu/v2/services/monitoring/driver"
)

const (
	testRole   = "arn:aws:iam::123456789012:role/backup"
	testVolume = "arn:aws:ec2:us-east-1:123456789012:volume/vol-1"
	testTable  = "arn:aws:dynamodb:us-east-1:123456789012:table/orders"
)

var testStart = time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)

// fakeBackend is a ResourceBackend whose snapshots are only names.
type fakeBackend struct {
	mu         sync.Mutex
	region     string
	n          int
	snapshots  map[string]bool
	restored   []backup.RestoreRequest
	captureErr error
	discardErr error
	onCapture  func()
	onDiscard  func()
	onRestore  func()
	// gone makes every resource missing.
	gone bool
}

func newBackend(region string) *fakeBackend {
	return &fakeBackend{region: region, snapshots: map[string]bool{}}
}

func (b *fakeBackend) Describe(_ context.Context, arn string) (*backup.Resource, error) {
	if b.gone || (arn != testVolume && arn != testTable) {
		return nil, cerrors.New(cerrors.NotFound, "no such resource")
	}

	return &backup.Resource{Name: "data", SizeBytes: 42, Tags: map[string]string{"team": "a"}, RestoreMetadata: map[string]string{"k": "v"}}, nil
}

func (b *fakeBackend) add() string {
	b.mu.Lock()
	defer b.mu.Unlock()

	b.n++
	arn := fmt.Sprintf("arn:aws:ec2:%s::snapshot/snap-%d", b.region, b.n)
	b.snapshots[arn] = true

	return arn
}

func (b *fakeBackend) Capture(context.Context, string, string, map[string]string) (string, error) {
	if b.captureErr != nil {
		return "", b.captureErr
	}

	arn := b.add()

	if b.onCapture != nil {
		b.onCapture()
	}

	return arn, nil
}

func (*fakeBackend) CopyTo(_ context.Context, _, _ string, _ map[string]string, dst backup.ResourceBackend) (string, error) {
	return dst.(*fakeBackend).add(), nil
}

func (b *fakeBackend) Restore(_ context.Context, req *backup.RestoreRequest) (string, error) {
	switch req.Lookup("target") {
	case "":
		return "", cerrors.New(cerrors.InvalidArgument, "target is required")
	case "taken":
		return "", cerrors.New(cerrors.AlreadyExists, "target is taken")
	}

	if b.onRestore != nil {
		b.onRestore()
	}

	b.restored = append(b.restored, *req)

	return "arn:restored", nil
}

func (b *fakeBackend) Discard(_ context.Context, arn string) error {
	if b.onDiscard != nil {
		b.onDiscard()
	}

	b.mu.Lock()
	defer b.mu.Unlock()

	if b.discardErr != nil {
		return b.discardErr
	}

	delete(b.snapshots, arn)

	return nil
}

func (b *fakeBackend) count() int {
	b.mu.Lock()
	defer b.mu.Unlock()

	return len(b.snapshots)
}

type env struct {
	*backup.Mock
	clock   *config.FakeClock
	backend *fakeBackend
}

func newEnv(t *testing.T, opts ...config.Option) *env {
	t.Helper()

	clock := config.NewFakeClock(testStart)
	m := backup.New(config.NewOptions(append([]config.Option{config.WithClock(clock)}, opts...)...))
	b := newBackend("us-east-1")
	m.SetResourceBackend(backup.TypeEBS, b)
	m.SetResourceBackend(backup.TypeDynamoDB, b)
	mustVault(t, m, "vault")

	return &env{Mock: m, clock: clock, backend: b}
}

func (e *env) start(t *testing.T, edit ...func(*driver.StartBackupJobInput)) *driver.BackupJob {
	t.Helper()

	in := &driver.StartBackupJobInput{BackupVaultName: "vault", ResourceArn: testVolume, IamRoleArn: testRole}
	for _, f := range edit {
		f(in)
	}

	j, err := e.StartBackupJob(context.Background(), in)
	requireNoError(t, err)

	return j
}

func days(n int64) *int64 { return &n }

func TestBackupJobCompletesAndCountsRecoveryPoint(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()

	j := e.start(t, func(in *driver.StartBackupJobInput) { in.RecoveryPointTags = map[string]string{"by": "me"} })
	if j.State != driver.StateCompleted || j.BackupSizeInBytes != 42 || j.CompletionDate == nil {
		t.Fatalf("job = %+v, want COMPLETED with a size", j)
	}

	v, err := e.DescribeBackupVault(ctx, "vault")
	requireNoError(t, err)

	if v.NumberOfRecoveryPoints != 1 {
		t.Fatalf("NumberOfRecoveryPoints = %d, want 1", v.NumberOfRecoveryPoints)
	}

	p, err := e.DescribeRecoveryPoint(ctx, "vault", j.RecoveryPointArn)
	requireNoError(t, err)

	want := map[string]string{"team": "a", "by": "me"}
	if p.Status != driver.RecoveryPointCompleted || !reflect.DeepEqual(p.Tags, want) {
		t.Fatalf("recovery point = %+v, want COMPLETED with tags %v", p, want)
	}

	requireException(t, e.DeleteBackupVault(ctx, "vault"), driver.ExInvalidRequest)
	requireNoError(t, e.DeleteRecoveryPoint(ctx, "vault", j.RecoveryPointArn))

	if e.backend.count() != 0 {
		t.Fatal("the snapshot behind a deleted recovery point is still there")
	}

	requireException(t, e.DeleteRecoveryPoint(ctx, "vault", j.RecoveryPointArn), driver.ExResourceNotFound)
	requireNoError(t, e.DeleteBackupVault(ctx, "vault"))
}

func TestStartBackupJobRejects(t *testing.T) {
	e := newEnv(t)

	cases := map[string]struct {
		edit func(*driver.StartBackupJobInput)
		want string
	}{
		"no vault name":     {func(in *driver.StartBackupJobInput) { in.BackupVaultName = "" }, driver.ExMissingParameter},
		"no role":           {func(in *driver.StartBackupJobInput) { in.IamRoleArn = "" }, driver.ExMissingParameter},
		"bad role":          {func(in *driver.StartBackupJobInput) { in.IamRoleArn = "admin" }, driver.ExInvalidParameter},
		"unknown vault":     {func(in *driver.StartBackupJobInput) { in.BackupVaultName = "other" }, driver.ExResourceNotFound},
		"bad resource":      {func(in *driver.StartBackupJobInput) { in.ResourceArn = "vol-1" }, driver.ExInvalidParameter},
		"unsupported type":  {func(in *driver.StartBackupJobInput) { in.ResourceArn = "arn:aws:sqs:us-east-1:1:q" }, driver.ExInvalidParameter},
		"missing resource":  {func(in *driver.StartBackupJobInput) { in.ResourceArn = testVolume + "2" }, driver.ExResourceNotFound},
		"short window":      {func(in *driver.StartBackupJobInput) { in.StartWindowMinutes = days(59) }, driver.ExInvalidParameter},
		"zero complete":     {func(in *driver.StartBackupJobInput) { in.CompleteWindowMinutes = days(0) }, driver.ExInvalidParameter},
		"zero delete after": {func(in *driver.StartBackupJobInput) { in.Lifecycle = &driver.Lifecycle{DeleteAfterDays: days(0)} }, driver.ExInvalidParameter},
		"cold too close": {func(in *driver.StartBackupJobInput) {
			in.Lifecycle = &driver.Lifecycle{MoveToColdStorageAfterDays: days(10), DeleteAfterDays: days(99)}
		}, driver.ExInvalidParameter},
		"other region": {func(in *driver.StartBackupJobInput) {
			in.ResourceArn = "arn:aws:ec2:eu-west-1:123456789012:volume/vol-1"
		}, driver.ExResourceNotFound},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			in := &driver.StartBackupJobInput{BackupVaultName: "vault", ResourceArn: testVolume, IamRoleArn: testRole}
			tc.edit(in)

			_, err := e.StartBackupJob(context.Background(), in)
			requireException(t, err, tc.want)
		})
	}

	jobs, _, err := e.ListBackupJobs(context.Background(), &driver.JobFilter{}, driver.Page{})
	requireNoError(t, err)

	if len(jobs) != 0 {
		t.Fatalf("rejected requests left %d jobs", len(jobs))
	}
}

func TestBackupJobFailures(t *testing.T) {
	ctx := context.Background()

	t.Run("no backend", func(t *testing.T) {
		e := newEnv(t)

		j := e.start(t, func(in *driver.StartBackupJobInput) { in.ResourceArn = "arn:aws:s3:::bucket" })
		if j.State != driver.StateFailed || j.StatusMessage == "" || j.RecoveryPointArn != "" {
			t.Fatalf("job = %+v, want FAILED with a message and no recovery point", j)
		}
	})

	t.Run("capture error", func(t *testing.T) {
		e := newEnv(t)
		e.backend.captureErr = cerrors.New(cerrors.FailedPrecondition, "busy")

		if j := e.start(t); j.State != driver.StateFailed || j.StatusMessage != "busy" {
			t.Fatalf("job = %+v, want FAILED: busy", j)
		}
	})

	t.Run("vault deleted meanwhile", func(t *testing.T) {
		e := newEnv(t)
		e.backend.onCapture = func() { requireNoError(t, e.DeleteBackupVault(ctx, "vault")) }

		if j := e.start(t); j.State != driver.StateFailed || e.backend.count() != 0 {
			t.Fatalf("job = %+v with %d snapshots, want FAILED and none", j, e.backend.count())
		}
	})

	t.Run("vault lock retention", func(t *testing.T) {
		e := newEnv(t)
		requireNoError(t, e.PutBackupVaultLockConfiguration(ctx, &driver.PutVaultLockInput{
			Name: "vault", MinRetentionDays: days(7), MaxRetentionDays: days(30),
		}))

		for _, tc := range []struct {
			lc   *driver.Lifecycle
			want string
		}{
			{nil, driver.StateFailed},
			{&driver.Lifecycle{DeleteAfterDays: days(6)}, driver.StateFailed},
			{&driver.Lifecycle{DeleteAfterDays: days(31)}, driver.StateFailed},
			{&driver.Lifecycle{DeleteAfterDays: days(7)}, driver.StateCompleted},
		} {
			if j := e.start(t, func(in *driver.StartBackupJobInput) { in.Lifecycle = tc.lc }); j.State != tc.want {
				t.Errorf("lifecycle %+v: state = %s, want %s", tc.lc, j.State, tc.want)
			}
		}

		points, _, err := e.ListRecoveryPointsByBackupVault(ctx, "vault", nil, driver.Page{})
		requireNoError(t, err)

		if len(points) != 1 || e.backend.count() != 1 {
			t.Fatalf("%d recovery points and %d snapshots, want only those of the job that completed", len(points), e.backend.count())
		}
	})
}

func TestBackupJobIdempotencyToken(t *testing.T) {
	e := newEnv(t)
	token := func(in *driver.StartBackupJobInput) { in.IdempotencyToken = "t" }

	if a, b := e.start(t, token), e.start(t, token); a.BackupJobID != b.BackupJobID || e.backend.count() != 1 {
		t.Fatalf("the same token started jobs %s and %s", a.BackupJobID, b.BackupJobID)
	}
}

func TestAsyncJobStates(t *testing.T) {
	e := newEnv(t, config.WithAsyncSettle())
	ctx := context.Background()

	j := e.start(t)
	if j.State != driver.StateCreated {
		t.Fatalf("state = %s, want CREATED", j.State)
	}

	p, err := e.DescribeRecoveryPoint(ctx, "vault", j.RecoveryPointArn)
	requireNoError(t, err)

	if p.Status != driver.RecoveryPointCreating {
		t.Fatalf("status = %s, want CREATING", p.Status)
	}

	requireException(t, e.DeleteRecoveryPoint(ctx, "vault", j.RecoveryPointArn), driver.ExInvalidState)

	_, err = e.StartRestoreJob(ctx, &driver.StartRestoreJobInput{RecoveryPointArn: j.RecoveryPointArn, Metadata: map[string]string{"target": "x"}})
	requireException(t, err, driver.ExInvalidRequest)

	e.clock.Advance(2 * time.Second)

	j, err = e.DescribeBackupJob(ctx, j.BackupJobID)
	requireNoError(t, err)

	if j.State != driver.StateRunning || j.InitiationDate == nil {
		t.Fatalf("job = %+v, want RUNNING", j)
	}

	e.clock.Advance(10 * time.Second)

	j, err = e.DescribeBackupJob(ctx, j.BackupJobID)
	requireNoError(t, err)

	if j.State != driver.StateCompleted {
		t.Fatalf("state = %s, want COMPLETED", j.State)
	}

	requireException(t, e.StopBackupJob(ctx, j.BackupJobID), driver.ExInvalidRequest)
	requireException(t, e.StopBackupJob(ctx, "nope"), driver.ExResourceNotFound)
}

func TestStopBackupJob(t *testing.T) {
	e := newEnv(t, config.WithAsyncSettle())
	ctx := context.Background()

	j := e.start(t)
	requireNoError(t, e.StopBackupJob(ctx, j.BackupJobID))

	e.clock.Advance(time.Minute)

	j, err := e.DescribeBackupJob(ctx, j.BackupJobID)
	requireNoError(t, err)

	if j.State != driver.StateAborted || j.RecoveryPointArn != "" || e.backend.count() != 0 {
		t.Fatalf("job = %+v with %d snapshots, want ABORTED and none", j, e.backend.count())
	}
}

func TestListBackupJobsFilters(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()

	first := e.start(t)
	e.clock.Advance(time.Hour)
	second := e.start(t, func(in *driver.StartBackupJobInput) { in.ResourceArn = testTable })

	cases := map[string]struct {
		f    driver.JobFilter
		want []string
	}{
		"newest first":    {driver.JobFilter{}, []string{second.BackupJobID, first.BackupJobID}},
		"type":            {driver.JobFilter{ResourceType: "EBS"}, []string{first.BackupJobID}},
		"resource":        {driver.JobFilter{ResourceArn: testTable}, []string{second.BackupJobID}},
		"vault":           {driver.JobFilter{VaultName: "other"}, nil},
		"state":           {driver.JobFilter{State: driver.StateFailed}, nil},
		"created after":   {driver.JobFilter{CreatedAfter: testStart.Add(time.Minute)}, []string{second.BackupJobID}},
		"complete before": {driver.JobFilter{CompleteBefore: testStart.Add(time.Minute)}, []string{first.BackupJobID}},
		"other account":   {driver.JobFilter{AccountID: "999999999999"}, nil},
		"any account":     {driver.JobFilter{AccountID: "*", State: driver.StateCompleted}, []string{second.BackupJobID, first.BackupJobID}},
		"category":        {driver.JobFilter{MessageCategory: "AccessDenied"}, nil},
		"parent":          {driver.JobFilter{ParentJobID: "p"}, nil},
	}

	for name, tc := range cases {
		jobs, _, err := e.ListBackupJobs(ctx, &tc.f, driver.Page{})
		requireNoError(t, err)

		var got []string
		for _, j := range jobs {
			got = append(got, j.BackupJobID)
		}

		if !reflect.DeepEqual(got, tc.want) {
			t.Errorf("%s: jobs = %v, want %v", name, got, tc.want)
		}
	}

	page, next, err := e.ListBackupJobs(ctx, &driver.JobFilter{}, driver.Page{MaxResults: 1})
	requireNoError(t, err)

	if len(page) != 1 || next == "" {
		t.Fatalf("page = %d jobs, next %q", len(page), next)
	}

	_, _, err = e.ListBackupJobs(ctx, &driver.JobFilter{State: "DONE"}, driver.Page{})
	requireException(t, err, driver.ExInvalidParameter)
	_, _, err = e.ListBackupJobs(ctx, &driver.JobFilter{}, driver.Page{MaxResults: 1001})
	requireException(t, err, driver.ExInvalidParameter)

	e.clock.Advance(31 * 24 * time.Hour)

	if old, _, _ := e.ListBackupJobs(ctx, &driver.JobFilter{}, driver.Page{}); len(old) != 0 {
		t.Fatalf("%d jobs older than 30 days are listed", len(old))
	}
}

func TestRecoveryPointLifecycle(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()

	j := e.start(t, func(in *driver.StartBackupJobInput) {
		in.ResourceArn = testTable
		in.Lifecycle = &driver.Lifecycle{MoveToColdStorageAfterDays: days(1), DeleteAfterDays: days(100)}
	})

	_, err := e.UpdateRecoveryPointLifecycle(ctx, "vault", j.RecoveryPointArn, &driver.Lifecycle{DeleteAfterDays: days(50)})
	requireException(t, err, driver.ExInvalidParameter)

	p, err := e.UpdateRecoveryPointLifecycle(ctx, "vault", j.RecoveryPointArn, &driver.Lifecycle{DeleteAfterDays: days(120)})
	requireNoError(t, err)

	if want := testStart.AddDate(0, 0, 120); p.DeleteAt == nil || !p.DeleteAt.Equal(want) {
		t.Fatalf("DeleteAt = %v, want %v", p.DeleteAt, want)
	}

	e.clock.Advance(25 * time.Hour)

	p, err = e.DescribeRecoveryPoint(ctx, "vault", j.RecoveryPointArn)
	requireNoError(t, err)

	if p.StorageClass != driver.StorageClassCold {
		t.Fatalf("StorageClass = %s, want COLD", p.StorageClass)
	}

	_, err = e.UpdateRecoveryPointLifecycle(ctx, "vault", j.RecoveryPointArn, &driver.Lifecycle{MoveToColdStorageAfterDays: days(5)})
	requireException(t, err, driver.ExInvalidRequest)

	e.clock.Advance(120 * 24 * time.Hour)
	e.Tick(context.Background(), e.clock.Now())

	_, err = e.DescribeRecoveryPoint(ctx, "vault", j.RecoveryPointArn)
	requireException(t, err, driver.ExResourceNotFound)

	if e.backend.count() != 0 {
		t.Fatal("the snapshot of an expired recovery point is still there")
	}
}

// TestVaultLockKeepsRecoveryPoints covers every lock: AWS denies deletes and
// lifecycle changes as soon as a vault is locked, grace time included.
func TestVaultLockKeepsRecoveryPoints(t *testing.T) {
	for name, tc := range map[string]struct {
		changeable *int64
		wait       time.Duration
		removable  bool
	}{
		"governance":            {nil, 0, true},
		"compliance in grace":   {days(3), 24 * time.Hour, true},
		"compliance past grace": {days(3), 4 * 24 * time.Hour, false},
	} {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t)
			ctx := context.Background()
			j := e.start(t, func(in *driver.StartBackupJobInput) { in.Lifecycle = &driver.Lifecycle{DeleteAfterDays: days(60)} })

			requireNoError(t, e.PutBackupVaultLockConfiguration(ctx, &driver.PutVaultLockInput{
				Name: "vault", MinRetentionDays: days(30), ChangeableForDays: tc.changeable,
			}))
			e.clock.Advance(tc.wait)

			requireException(t, e.DeleteRecoveryPoint(ctx, "vault", j.RecoveryPointArn), driver.ExInvalidRequest)

			for _, d := range []int64{1, 90} {
				_, err := e.UpdateRecoveryPointLifecycle(ctx, "vault", j.RecoveryPointArn, &driver.Lifecycle{DeleteAfterDays: days(d)})
				requireException(t, err, driver.ExInvalidRequest)
			}

			requireException(t, e.DeleteBackupVault(ctx, "vault"), driver.ExInvalidRequest)

			p, err := e.DescribeRecoveryPoint(ctx, "vault", j.RecoveryPointArn)
			requireNoError(t, err)

			if *p.Lifecycle.DeleteAfterDays != 60 || e.backend.count() != 1 {
				t.Fatalf("recovery point = %+v with %d snapshots, want it untouched", p, e.backend.count())
			}

			err = e.DeleteBackupVaultLockConfiguration(ctx, "vault")
			if !tc.removable {
				requireException(t, err, driver.ExInvalidRequest)

				return
			}

			// Terraform destroys the lock first, then the recovery points and the vault.
			requireNoError(t, err)
			requireNoError(t, e.DeleteRecoveryPoint(ctx, "vault", j.RecoveryPointArn))
			requireNoError(t, e.DeleteBackupVault(ctx, "vault"))
		})
	}
}

// TestLockedVaultStillExpiresRecoveryPoints ends a retention period in an
// immutable vault. The empty vault can then be deleted.
func TestLockedVaultStillExpiresRecoveryPoints(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	e.start(t, func(in *driver.StartBackupJobInput) { in.Lifecycle = &driver.Lifecycle{DeleteAfterDays: days(10)} })

	requireNoError(t, e.PutBackupVaultLockConfiguration(ctx, &driver.PutVaultLockInput{Name: "vault", ChangeableForDays: days(3)}))
	e.clock.Advance(11 * 24 * time.Hour)
	requireNoError(t, e.DeleteBackupVault(ctx, "vault"))

	if e.backend.count() != 0 {
		t.Fatal("the snapshot of an expired recovery point is still there")
	}
}

// TestNoExpirySentinel starts and copies with -1, which AWS documents as keeping
// a recovery point indefinitely.
func TestNoExpirySentinel(t *testing.T) {
	for name, lc := range map[string]*driver.Lifecycle{
		"delete":        {DeleteAfterDays: days(-1)},
		"cold":          {MoveToColdStorageAfterDays: days(-1), OptInToArchiveForSupportedResources: ptrTo(true)},
		"both":          {MoveToColdStorageAfterDays: days(-1), DeleteAfterDays: days(-1), OptInToArchiveForSupportedResources: ptrTo(true)},
		"cold and days": {MoveToColdStorageAfterDays: days(-1), DeleteAfterDays: days(5000), OptInToArchiveForSupportedResources: ptrTo(true)},
	} {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t)
			ctx := context.Background()
			j := e.start(t, func(in *driver.StartBackupJobInput) { in.Lifecycle = lc })

			c, err := e.StartCopyJob(ctx, &driver.StartCopyJobInput{
				RecoveryPointArn: j.RecoveryPointArn, SourceBackupVaultName: "vault", DestinationBackupVaultArn: j.BackupVaultArn,
				IamRoleArn: testRole, Lifecycle: lc,
			})
			requireNoError(t, err)
			e.clock.Advance(1000 * 24 * time.Hour)

			for _, arn := range []string{j.RecoveryPointArn, c.DestinationRecoveryPointArn} {
				p, err := e.DescribeRecoveryPoint(ctx, "vault", arn)
				requireNoError(t, err)

				expires := lc.DeleteAfterDays != nil && *lc.DeleteAfterDays > 0
				if p.MoveToColdStorageAt != nil || p.StorageClass != driver.StorageClassWarm || (p.DeleteAt != nil) != expires {
					t.Fatalf("recovery point = %+v, want it warm, expiring: %v", p, expires)
				}
			}
		})
	}
}

// TestNoExpirySentinelBreaksMaximumRetention keeps a backup forever in a vault
// that limits retention.
func TestNoExpirySentinelBreaksMaximumRetention(t *testing.T) {
	e := newEnv(t)
	requireNoError(t, e.PutBackupVaultLockConfiguration(context.Background(), &driver.PutVaultLockInput{Name: "vault", MaxRetentionDays: days(30)}))

	j := e.start(t, func(in *driver.StartBackupJobInput) { in.Lifecycle = &driver.Lifecycle{DeleteAfterDays: days(-1)} })
	if j.State != driver.StateFailed || j.RecoveryPointArn != "" || e.backend.count() != 0 {
		t.Fatalf("job = %+v with %d snapshots, want FAILED and none", j, e.backend.count())
	}
}

// TestResourceARNWithoutID checks the ARN of every resource type that names
// its resource after a prefix.
func TestResourceARNWithoutID(t *testing.T) {
	e := newEnv(t)

	for _, r := range []string{
		"dynamodb:us-east-1:123456789012:table/", "ec2:us-east-1:123456789012:volume/", "ec2:us-east-1:123456789012:instance/",
		"elasticfilesystem:us-east-1:123456789012:file-system/", "rds:us-east-1:123456789012:db:", "rds:us-east-1:123456789012:cluster:",
		"s3:::", "fsx:us-east-1:123456789012:", "cloudformation:us-east-1:123456789012:stack/", "dsql:us-east-1:123456789012:cluster/",
		"eks:us-east-1:123456789012:cluster/", "redshift:us-east-1:123456789012:cluster:", "redshift-serverless:us-east-1:123456789012:",
		"ssm-sap:us-east-1:123456789012:", "storagegateway:us-east-1:123456789012:gateway/", "timestream:us-east-1:123456789012:database/",
		"backup-gateway:us-east-1:123456789012:vm/",
	} {
		_, err := e.StartBackupJob(context.Background(), &driver.StartBackupJobInput{
			BackupVaultName: "vault", ResourceArn: "arn:aws:" + r, IamRoleArn: testRole,
		})
		requireException(t, err, driver.ExInvalidParameter)
	}
}

func ptrTo[T any](v T) *T { return &v }

func TestDeleteRecoveryPointKeepsItWhenSnapshotIsInUse(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	j := e.start(t)
	e.backend.discardErr = cerrors.New(cerrors.FailedPrecondition, "in use")

	requireException(t, e.DeleteRecoveryPoint(ctx, "vault", j.RecoveryPointArn), driver.ExInvalidRequest)

	_, err := e.DescribeRecoveryPoint(ctx, "vault", j.RecoveryPointArn)
	requireNoError(t, err)
}

func TestCopyJobs(t *testing.T) {
	account := backup.NewAccount()
	east, west := newEnv(t), newEnv(t, config.WithRegion("us-west-2"))
	east.JoinAccount(account)
	west.JoinAccount(account)
	west.backend.region = "us-west-2"
	ctx := context.Background()

	dst, err := west.DescribeBackupVault(ctx, "vault")
	requireNoError(t, err)

	job := east.start(t)
	in := driver.StartCopyJobInput{
		RecoveryPointArn: job.RecoveryPointArn, SourceBackupVaultName: "vault", DestinationBackupVaultArn: dst.Arn, IamRoleArn: testRole,
		Lifecycle: &driver.Lifecycle{DeleteAfterDays: days(10)},
	}

	c, err := east.StartCopyJob(ctx, &in)
	requireNoError(t, err)

	if c.State != driver.StateCompleted || west.backend.count() != 1 {
		t.Fatalf("copy job = %+v with %d snapshots in the destination", c, west.backend.count())
	}

	p, err := west.DescribeRecoveryPoint(ctx, "vault", c.DestinationRecoveryPointArn)
	requireNoError(t, err)

	if p.SourceBackupVaultArn != c.SourceBackupVaultArn || p.DeleteAt == nil || p.Tags["team"] != "a" {
		t.Fatalf("copied recovery point = %+v", p)
	}

	if jobs, _, _ := west.ListCopyJobs(ctx, &driver.JobFilter{}, driver.Page{}); len(jobs) != 0 {
		t.Fatal("the destination Region lists the source Region's copy job")
	}

	for name, tc := range map[string]struct {
		edit func(*driver.StartCopyJobInput)
		want string
	}{
		"missing destination": {func(in *driver.StartCopyJobInput) { in.DestinationBackupVaultArn = dst.Arn + "x" }, driver.ExResourceNotFound},
		"bad destination":     {func(in *driver.StartCopyJobInput) { in.DestinationBackupVaultArn = "vault" }, driver.ExInvalidParameter},
		"missing source":      {func(in *driver.StartCopyJobInput) { in.RecoveryPointArn = "arn:none" }, driver.ExResourceNotFound},
		"no role":             {func(in *driver.StartCopyJobInput) { in.IamRoleArn = "" }, driver.ExMissingParameter},
		"other account": {func(in *driver.StartCopyJobInput) {
			in.DestinationBackupVaultArn = "arn:aws:backup:us-west-2:999999999999:backup-vault:vault"
		}, driver.ExInvalidRequest},
	} {
		bad := in
		tc.edit(&bad)

		if _, err := east.StartCopyJob(ctx, &bad); err == nil {
			t.Errorf("%s: no error", name)
		} else {
			requireException(t, err, tc.want)
		}
	}
}

func TestCopyNeedsFullManagementForDynamoDB(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	table := func(in *driver.StartBackupJobInput) { in.ResourceArn = testTable }

	requireNoError(t, e.UpdateRegionSettings(ctx, &driver.RegionSettings{ManagementPreference: map[string]bool{"DynamoDB": false}}))

	v, err := e.DescribeBackupVault(ctx, "vault")
	requireNoError(t, err)

	_, err = e.StartCopyJob(ctx, &driver.StartCopyJobInput{
		RecoveryPointArn: e.start(t, table).RecoveryPointArn, SourceBackupVaultName: "vault", DestinationBackupVaultArn: v.Arn, IamRoleArn: testRole,
	})
	requireException(t, err, driver.ExInvalidRequest)
}

func TestRestoreJobs(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	rp := e.start(t).RecoveryPointArn

	restore := func(target string) (*driver.RestoreJob, error) {
		return e.StartRestoreJob(ctx, &driver.StartRestoreJobInput{
			RecoveryPointArn: rp, Metadata: map[string]string{"Target": target}, CopySourceTagsToTarget: true,
		})
	}

	j, err := restore("new")
	requireNoError(t, err)

	if j.Status != driver.StateCompleted || j.CreatedResourceArn != "arn:restored" {
		t.Fatalf("job = %+v, want COMPLETED", j)
	}

	if got := e.backend.restored[0].Tags; !reflect.DeepEqual(got, map[string]string{"team": "a"}) {
		t.Fatalf("restored tags = %v, want the source's tags", got)
	}

	failed, err := restore("taken")
	requireNoError(t, err)

	if failed.Status != driver.StateFailed || failed.StatusMessage != "target is taken" || failed.CreatedResourceArn != "" {
		t.Fatalf("job = %+v, want FAILED", failed)
	}

	_, err = restore("")
	requireException(t, err, driver.ExInvalidParameter)

	_, err = e.StartRestoreJob(ctx, &driver.StartRestoreJobInput{RecoveryPointArn: rp})
	requireException(t, err, driver.ExMissingParameter)

	_, err = e.StartRestoreJob(ctx, &driver.StartRestoreJobInput{RecoveryPointArn: rp + "x", Metadata: map[string]string{}})
	requireException(t, err, driver.ExResourceNotFound)

	jobs, _, err := e.ListRestoreJobsByProtectedResource(ctx, &driver.JobFilter{ResourceArn: testVolume}, driver.Page{})
	requireNoError(t, err)

	if len(jobs) != 2 {
		t.Fatalf("%d restore jobs, want 2: a rejected request must not leave one", len(jobs))
	}

	metadata, err := e.GetRestoreJobMetadata(ctx, j.RestoreJobID)
	requireNoError(t, err)

	if metadata["Target"] != "new" {
		t.Fatalf("metadata = %v", metadata)
	}

	res, err := e.DescribeProtectedResource(ctx, testVolume)
	requireNoError(t, err)

	if res.LastRecoveryPointArn != rp || !res.LatestRestoreJobCreationDate.Equal(testStart) {
		t.Fatalf("protected resource = %+v", res)
	}

	_, err = e.DescribeProtectedResource(ctx, testTable)
	requireException(t, err, driver.ExResourceNotFound)
}

func TestSettings(t *testing.T) {
	account := backup.NewAccount()
	east, west := newEnv(t), newEnv(t, config.WithRegion("us-west-2"))
	east.JoinAccount(account)
	west.JoinAccount(account)
	ctx := context.Background()

	requireException(t, east.UpdateGlobalSettings(ctx, map[string]string{"nope": "true"}), driver.ExInvalidParameter)
	requireException(t, east.UpdateGlobalSettings(ctx, map[string]string{"isMpaEnabled": "yes"}), driver.ExInvalidParameter)
	requireNoError(t, east.UpdateGlobalSettings(ctx, map[string]string{"isCrossAccountBackupEnabled": "true"}))

	g, err := west.DescribeGlobalSettings(ctx)
	requireNoError(t, err)

	if g.Settings["isCrossAccountBackupEnabled"] != "true" || !g.LastUpdateTime.Equal(testStart) {
		t.Fatalf("the other Region sees %+v", g)
	}

	requireException(t, east.UpdateRegionSettings(ctx, &driver.RegionSettings{OptInPreference: map[string]bool{"Nope": true}}), driver.ExInvalidParameter)
	requireNoError(t, east.UpdateRegionSettings(ctx, &driver.RegionSettings{OptInPreference: map[string]bool{"EBS": false}}))

	_, err = east.StartBackupJob(ctx, &driver.StartBackupJobInput{BackupVaultName: "vault", ResourceArn: testVolume, IamRoleArn: testRole})
	requireException(t, err, driver.ExInvalidRequest)
	west.backend.region = "us-west-2"

	r, err := west.DescribeRegionSettings(ctx)
	requireNoError(t, err)

	if !r.OptInPreference["EBS"] || !r.ManagementPreference["DynamoDB"] {
		t.Fatalf("Region settings leaked across Regions: %+v", r)
	}
}

func TestLegalHold(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	j := e.start(t, func(in *driver.StartBackupJobInput) { in.Lifecycle = &driver.Lifecycle{DeleteAfterDays: days(1)} })

	_, err := e.CreateLegalHold(ctx, &driver.LegalHold{Title: "t"})
	requireException(t, err, driver.ExMissingParameter)

	h, err := e.CreateLegalHold(ctx, &driver.LegalHold{
		Title: "t", Description: "d", Selection: &driver.RecoveryPointSelection{VaultNames: []string{"vault"}},
	})
	requireNoError(t, err)
	requireException(t, e.DeleteRecoveryPoint(ctx, "vault", j.RecoveryPointArn), driver.ExInvalidRequest)

	e.clock.Advance(48 * time.Hour)

	held, _, err := e.ListRecoveryPointsByLegalHold(ctx, h.ID, driver.Page{})
	requireNoError(t, err)

	if len(held) != 1 || held[0].Status != driver.RecoveryPointExpired {
		t.Fatalf("held points = %+v, want one EXPIRED", held)
	}

	requireNoError(t, e.CancelLegalHold(ctx, h.ID, "over", days(5)))
	requireException(t, e.CancelLegalHold(ctx, h.ID, "over", nil), driver.ExInvalidState)

	// With the hold gone the expired recovery point is deleted.
	_, err = e.DescribeRecoveryPoint(ctx, "vault", j.RecoveryPointArn)
	requireException(t, err, driver.ExResourceNotFound)

	h, err = e.GetLegalHold(ctx, h.ID)
	requireNoError(t, err)

	if h.Status != driver.LegalHoldCanceled || h.RetainRecordUntil == nil {
		t.Fatalf("hold = %+v, want CANCELED with a retention date", h)
	}

	e.clock.Advance(6 * 24 * time.Hour)

	_, err = e.GetLegalHold(ctx, h.ID)
	requireException(t, err, driver.ExResourceNotFound)
}

func TestLegalHoldDateRange(t *testing.T) {
	m, clock := newMockAt(testStart)
	ctx := context.Background()
	from, to, future := testStart, testStart.Add(time.Hour), testStart.Add(time.Hour+time.Second)
	clock.Advance(time.Hour)

	for name, tc := range map[string]struct {
		from, to *time.Time
		want     string
	}{
		"only FromDate":   {&from, nil, driver.ExMissingParameter},
		"only ToDate":     {nil, &to, driver.ExMissingParameter},
		"zero ToDate":     {&from, &time.Time{}, driver.ExMissingParameter},
		"ToDate is first": {&to, &from, driver.ExInvalidParameter},
		"future ToDate":   {&from, &future, driver.ExInvalidParameter},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := m.CreateLegalHold(ctx, &driver.LegalHold{
				Title: "t", Description: "d", Selection: &driver.RecoveryPointSelection{FromDate: tc.from, ToDate: tc.to},
			})
			requireException(t, err, tc.want)
		})
	}

	_, err := m.CreateLegalHold(ctx, &driver.LegalHold{
		Title: "t", Description: "d", Selection: &driver.RecoveryPointSelection{FromDate: &from, ToDate: &to},
	})
	requireNoError(t, err)
}

func TestNilFilterListsEverything(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	j := e.start(t)

	jobs, _, err := e.ListBackupJobs(ctx, nil, driver.Page{})
	requireNoError(t, err)
	points, _, err := e.ListRecoveryPointsByBackupVault(ctx, "vault", nil, driver.Page{})
	requireNoError(t, err)

	if len(jobs) != 1 || len(points) != 1 || points[0].RecoveryPointArn != j.RecoveryPointArn {
		t.Fatalf("without a filter: %d jobs and %d recovery points, want 1 and 1", len(jobs), len(points))
	}

	_, _, err = e.ListCopyJobs(ctx, nil, driver.Page{})
	requireNoError(t, err)
	_, _, err = e.ListRestoreJobs(ctx, nil, driver.Page{})
	requireNoError(t, err)
	_, _, err = e.ListRestoreJobsByProtectedResource(ctx, nil, driver.Page{})
	requireException(t, err, driver.ExMissingParameter)
}

// TestNilInputIsRefused checks a nil input is answered like an empty request.
func TestNilInputIsRefused(t *testing.T) {
	m := newMock()
	ctx := context.Background()

	for name, call := range map[string]func() error{
		"StartBackupJob":                func() error { _, err := m.StartBackupJob(ctx, nil); return err },
		"StartCopyJob":                  func() error { _, err := m.StartCopyJob(ctx, nil); return err },
		"StartRestoreJob":               func() error { _, err := m.StartRestoreJob(ctx, nil); return err },
		"CreateLegalHold":               func() error { _, err := m.CreateLegalHold(ctx, nil); return err },
		"CreateFramework":               func() error { _, err := m.CreateFramework(ctx, nil); return err },
		"UpdateFramework":               func() error { _, err := m.UpdateFramework(ctx, nil); return err },
		"CreateReportPlan":              func() error { _, err := m.CreateReportPlan(ctx, nil); return err },
		"UpdateReportPlan":              func() error { _, err := m.UpdateReportPlan(ctx, nil); return err },
		"CreateRestoreTestingPlan":      func() error { _, err := m.CreateRestoreTestingPlan(ctx, nil); return err },
		"UpdateRestoreTestingPlan":      func() error { _, err := m.UpdateRestoreTestingPlan(ctx, nil); return err },
		"CreateRestoreTestingSelection": func() error { _, err := m.CreateRestoreTestingSelection(ctx, nil); return err },
		"UpdateRestoreTestingSelection": func() error { _, err := m.UpdateRestoreTestingSelection(ctx, nil); return err },
	} {
		if call() == nil {
			t.Errorf("%s accepted a nil input", name)
		}
	}

	requireNoError(t, m.UpdateRegionSettings(ctx, nil))
}

func TestTagRecoveryPoint(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	native := e.start(t).RecoveryPointArn
	managed := e.start(t, func(in *driver.StartBackupJobInput) { in.ResourceArn = testTable }).RecoveryPointArn

	for _, arn := range []string{native, managed} {
		requireNoError(t, e.TagResource(ctx, arn, map[string]string{"x": "1"}))
		requireNoError(t, e.UntagResource(ctx, arn, []string{"team"}))

		tags, _, err := e.ListTags(ctx, arn, driver.Page{})
		requireNoError(t, err)

		if !reflect.DeepEqual(tags, map[string]string{"x": "1"}) {
			t.Errorf("tags of %s = %v", arn, tags)
		}
	}

	requireException(t, e.TagResource(ctx, native+"0", nil), driver.ExResourceNotFound)
}

type recorder struct {
	mu       sync.Mutex
	events   []string
	details  []map[string]any
	metrics  []mondriver.MetricDatum
	messages []map[string]string
}

func (r *recorder) PublishServiceEvent(_ context.Context, source, detailType string, detail any, _ []string) {
	r.mu.Lock()
	defer r.mu.Unlock()

	var d map[string]any

	raw, _ := json.Marshal(detail)
	_ = json.Unmarshal(raw, &d)

	state, _ := d["state"].(string)
	if state == "" {
		state, _ = d["status"].(string)
	}

	r.events = append(r.events, source+"/"+detailType+"/"+state)
	r.details = append(r.details, d)
}

func (r *recorder) PublishBackupNotification(_ context.Context, topicArn, _, message string, attrs map[string]string) error {
	r.messages = append(r.messages, map[string]string{"topic": topicArn, "message": message, "state": attrs["State"], "type": attrs["EventType"]})

	return nil
}

func TestEventsAndNotifications(t *testing.T) {
	e := newEnv(t, config.WithAsyncSettle())
	ctx := context.Background()
	rec := &recorder{}

	e.SetEventPublisher(rec)
	e.SetSNS(rec)
	requireNoError(t, e.PutBackupVaultNotifications(ctx, &driver.PutVaultNotificationsInput{
		Name: "vault", SNSTopicArn: "arn:topic", BackupVaultEvents: []string{"BACKUP_JOB_COMPLETED"},
	}))

	j := e.start(t)
	e.clock.Advance(time.Minute)

	if !e.Tick(context.Background(), e.clock.Now()) || e.Tick(context.Background(), e.clock.Now()) {
		t.Fatal("Tick must report a change exactly once")
	}

	want := []string{
		"aws.backup/Backup Job State Change/CREATED", "aws.backup/Backup Job State Change/RUNNING",
		"aws.backup/Backup Job State Change/COMPLETED", "aws.backup/Recovery Point State Change/COMPLETED",
	}
	if !reflect.DeepEqual(rec.events, want) {
		t.Fatalf("events = %v, want %v", rec.events, want)
	}

	if d := rec.details[2]; d["backupSizeInBytes"] != "42" || d["backupJobId"] != j.BackupJobID || d["completionDate"] == nil {
		t.Fatalf("detail = %v", d)
	}

	message := "An AWS Backup job was completed successfully. Recovery point ARN: " + j.RecoveryPointArn +
		". Resource ARN : " + testVolume + ". BackupJob ID : " + j.BackupJobID
	if len(rec.messages) != 1 || rec.messages[0]["message"] != message || rec.messages[0]["topic"] != "arn:topic" {
		t.Fatalf("messages = %v, want one: %s", rec.messages, message)
	}
}

func TestJobsSurviveSnapshot(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	j := e.start(t)

	_, err := e.StartRestoreJob(ctx, &driver.StartRestoreJobInput{RecoveryPointArn: j.RecoveryPointArn, Metadata: map[string]string{"target": "x"}})
	requireNoError(t, err)
	requireNoError(t, e.UpdateGlobalSettings(ctx, map[string]string{"isMpaEnabled": "true"}))
	requireNoError(t, e.UpdateRegionSettings(ctx, &driver.RegionSettings{OptInPreference: map[string]bool{"RDS": false}}))

	data, err := snapshottest.Take(ctx, e.Mock, snapshot.Options{IncludeBodies: true})
	requireNoError(t, err)

	fresh := backup.New(config.NewOptions(config.WithClock(e.clock)))
	rec := &recorder{}
	fresh.SetEventPublisher(rec)
	requireNoError(t, fresh.Restore(ctx, data))

	again, err := snapshottest.Take(ctx, fresh, snapshot.Options{IncludeBodies: true})
	requireNoError(t, err)

	if string(again.State) != string(data.State) {
		t.Fatalf("state changed across a restore:\n%s\n%s", data.State, again.State)
	}

	got, err := fresh.DescribeBackupJob(ctx, j.BackupJobID)
	requireNoError(t, err)

	if !reflect.DeepEqual(got, j) {
		t.Fatalf("job after restore = %+v, want %+v", got, j)
	}

	if len(rec.events) != 0 {
		t.Fatalf("a restore published %v again", rec.events)
	}
}

// TestDefaultSettingsSurviveSnapshot checks a snapshot that leaves the settings
// out because nobody changed them.
func TestDefaultSettingsSurviveSnapshot(t *testing.T) {
	ctx := context.Background()

	saved, _ := newMockAt(testStart)
	data, err := snapshottest.Take(ctx, saved, snapshot.Options{})
	requireNoError(t, err)

	fresh, _ := newMockAt(testStart)
	requireNoError(t, fresh.Restore(ctx, data))

	s, err := fresh.DescribeRegionSettings(ctx)
	requireNoError(t, err)

	if !s.OptInPreference["EBS"] {
		t.Fatal("a restore cleared the default Region settings")
	}
}

func TestConcurrentJobs(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()

	var wg sync.WaitGroup
	for range 20 {
		wg.Add(1)

		go func() {
			defer wg.Done()

			j, err := e.StartBackupJob(ctx, &driver.StartBackupJobInput{
				BackupVaultName: "vault", ResourceArn: testVolume, IamRoleArn: testRole, IdempotencyToken: "same",
			})
			if err != nil {
				t.Error(err)

				return
			}

			_ = e.TagResource(ctx, j.RecoveryPointArn, map[string]string{"a": "b"})
			_, _, _ = e.ListBackupVaults(ctx, driver.Page{})
			e.Tick(context.Background(), e.clock.Now())
		}()
	}

	wg.Wait()

	if e.backend.count() != 1 {
		t.Fatalf("one idempotency token took %d snapshots", e.backend.count())
	}
}

// TestInterruptedJobFailsAfterRestore snapshots the state while a job is still
// taking its backup: nothing would ever finish that job after a restore.
func TestInterruptedJobFailsAfterRestore(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()

	var data snapshot.Segment

	e.backend.onCapture = func() {
		var err error
		data, err = snapshottest.Take(ctx, e.Mock, snapshot.Options{IncludeBodies: true})
		requireNoError(t, err)
	}

	j := e.start(t)
	fresh := backup.New(config.NewOptions(config.WithClock(e.clock)))
	requireNoError(t, fresh.Restore(ctx, data))

	got, err := fresh.DescribeBackupJob(ctx, j.BackupJobID)
	requireNoError(t, err)

	if got.State != driver.StateFailed || got.StatusMessage == "" {
		t.Fatalf("job = %+v, want FAILED with a message", got)
	}
}

// TestGenerationCountsSettings checks that a save notices changed settings: the
// global ones are in the saved state of every Region of the account.
func TestGenerationCountsSettings(t *testing.T) {
	ctx := context.Background()
	account := backup.NewAccount()
	east := backup.New(config.NewOptions(config.WithClock(config.NewFakeClock(testStart)), config.WithRegion("us-east-1")))
	west := backup.New(config.NewOptions(config.WithClock(config.NewFakeClock(testStart)), config.WithRegion("eu-west-1")))
	east.JoinAccount(account)
	west.JoinAccount(account)

	global := func(m *backup.Mock) func() error {
		return func() error { return m.UpdateGlobalSettings(ctx, map[string]string{"isMpaEnabled": "true"}) }
	}

	requireNoError(t, snapshottest.MovesOnWrites(east,
		snapshottest.Call{Name: "region settings", Do: func() error {
			return east.UpdateRegionSettings(ctx, &driver.RegionSettings{OptInPreference: map[string]bool{"RDS": false}})
		}},
		snapshottest.Call{Name: "global settings", Do: global(east)},
		snapshottest.Call{Name: "global settings of another Region", Do: global(west)},
		snapshottest.Call{Name: "read", Do: func() error {
			_, err := east.DescribeGlobalSettings(ctx)

			return err
		}, Read: true},
	))

	late := backup.New(config.NewOptions(config.WithClock(config.NewFakeClock(testStart)), config.WithRegion("ap-south-1")))
	late.JoinAccount(account)

	got, err := late.DescribeGlobalSettings(ctx)
	requireNoError(t, err)

	if got.Settings["isMpaEnabled"] != "true" {
		t.Fatalf("settings of a Region that joined later = %v", got.Settings)
	}
}
