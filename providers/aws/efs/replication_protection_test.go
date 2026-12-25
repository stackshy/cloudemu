package efs_test

import (
	"context"
	stderrors "errors"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
	"github.com/stackshy/cloudemu/v2/providers/aws/cloudwatch"
	"github.com/stackshy/cloudemu/v2/providers/aws/efs"
	"github.com/stackshy/cloudemu/v2/services/efs/driver"
	mondriver "github.com/stackshy/cloudemu/v2/services/monitoring/driver"
)

func mkFS(t *testing.T, m *efs.Mock, token string) string {
	t.Helper()

	fs, err := m.CreateFileSystem(context.Background(), driver.CreateFileSystemInput{CreationToken: token})
	if err != nil {
		t.Fatalf("CreateFileSystem %s: %v", token, err)
	}

	return fs.FileSystemID
}

func protectionOf(t *testing.T, m *efs.Mock, id string) string {
	t.Helper()

	got, err := m.DescribeFileSystems(context.Background(), id, "")
	if err != nil || len(got) != 1 {
		t.Fatalf("DescribeFileSystems %s: %v", id, err)
	}

	return got[0].Protection.ReplicationOverwriteProtection
}

func disable(t *testing.T, m *efs.Mock, id string) {
	t.Helper()

	if _, err := m.UpdateFileSystemProtection(context.Background(), id, driver.ProtectionDisabled); err != nil {
		t.Fatalf("disable protection %s: %v", id, err)
	}
}

func wantKind(t *testing.T, err error, kind string, check func(error) bool) {
	t.Helper()

	var re *driver.ResourceError
	if !stderrors.As(err, &re) || re.Kind != kind || !check(err) {
		t.Fatalf("want kind %q, got %v", kind, err)
	}
}

func assertNoReplication(t *testing.T, m *efs.Mock, src string) {
	t.Helper()

	_, err := m.DescribeReplicationConfigurations(context.Background(), src)
	wantKind(t, err, driver.KindReplication, errors.IsNotFound)
}

func TestReplicationDestinationMustHaveProtectionDisabled(t *testing.T) {
	ctx := context.Background()
	m := newMock(t)
	src, dst := mkFS(t, m, "s"), mkFS(t, m, "d")

	_, err := m.CreateReplicationConfiguration(ctx, src, []driver.DestinationToCreate{{FileSystemID: dst}})
	wantKind(t, err, driver.KindValidation, errors.IsInvalidArgument)
	assertNoReplication(t, m, src)

	if got := protectionOf(t, m, dst); got != driver.ProtectionEnabled {
		t.Fatalf("failed create changed destination protection to %s", got)
	}
}

func TestReplicationMovesDestinationToReplicatingAndBack(t *testing.T) {
	ctx := context.Background()
	m := newMock(t)
	src, dst := mkFS(t, m, "s"), mkFS(t, m, "d")
	disable(t, m, dst)

	for _, ref := range []string{dst, "arn:aws:elasticfilesystem:us-east-1:000000000000:file-system/" + dst} {
		if _, err := m.CreateReplicationConfiguration(ctx, src, []driver.DestinationToCreate{{FileSystemID: ref}}); err != nil {
			t.Fatalf("create with %s: %v", ref, err)
		}

		if got := protectionOf(t, m, dst); got != driver.ProtectionReplicating {
			t.Fatalf("destination protection = %s, want REPLICATING", got)
		}

		if got := protectionOf(t, m, src); got != driver.ProtectionEnabled {
			t.Fatalf("source protection = %s, want unchanged ENABLED", got)
		}

		if err := m.DeleteReplicationConfiguration(ctx, src); err != nil {
			t.Fatalf("delete: %v", err)
		}

		if got := protectionOf(t, m, dst); got != driver.ProtectionEnabled {
			t.Fatalf("after delete destination protection = %s, want ENABLED", got)
		}

		disable(t, m, dst)
	}
}

func TestReplicationSourceCannotBeDestination(t *testing.T) {
	m := newMock(t)
	src := mkFS(t, m, "s")
	disable(t, m, src)

	_, err := m.CreateReplicationConfiguration(context.Background(), src, []driver.DestinationToCreate{{FileSystemID: src}})
	wantKind(t, err, driver.KindValidation, errors.IsInvalidArgument)
	assertNoReplication(t, m, src)
}

func TestReplicationDestinationAlreadyInReplication(t *testing.T) {
	ctx := context.Background()
	m := newMock(t)
	a, b, dst := mkFS(t, m, "a"), mkFS(t, m, "b"), mkFS(t, m, "d")
	disable(t, m, dst)

	if _, err := m.CreateReplicationConfiguration(ctx, a, []driver.DestinationToCreate{{FileSystemID: dst}}); err != nil {
		t.Fatal(err)
	}

	_, err := m.CreateReplicationConfiguration(ctx, b, []driver.DestinationToCreate{{FileSystemID: dst}})
	wantKind(t, err, driver.KindConflict, errors.IsAlreadyExists)
	assertNoReplication(t, m, b)
}

func TestReplicationSourceAlreadyReplicating(t *testing.T) {
	ctx := context.Background()
	m := newMock(t)
	src := mkFS(t, m, "s")

	if _, err := m.CreateReplicationConfiguration(ctx, src, []driver.DestinationToCreate{{Region: "us-west-2"}}); err != nil {
		t.Fatal(err)
	}

	_, err := m.CreateReplicationConfiguration(ctx, src, []driver.DestinationToCreate{{Region: "eu-west-1"}})
	wantKind(t, err, driver.KindConflict, errors.IsAlreadyExists)
}

func TestReplicationDestinationDeleted(t *testing.T) {
	ctx := context.Background()
	m := newMock(t)
	src, dst := mkFS(t, m, "s"), mkFS(t, m, "d")
	disable(t, m, dst)

	if err := m.DeleteFileSystem(ctx, dst); err != nil {
		t.Fatal(err)
	}

	_, err := m.CreateReplicationConfiguration(ctx, src, []driver.DestinationToCreate{{FileSystemID: dst}})
	wantKind(t, err, driver.KindFileSystem, errors.IsNotFound)
	assertNoReplication(t, m, src)
}

func TestReplicationDestinationARNNotFound(t *testing.T) {
	m := newMock(t)
	src := mkFS(t, m, "s")

	_, err := m.CreateReplicationConfiguration(context.Background(), src, []driver.DestinationToCreate{
		{FileSystemID: "arn:aws:elasticfilesystem:us-east-1:000000000000:file-system/fs-missing"}})
	wantKind(t, err, driver.KindFileSystem, errors.IsNotFound)
}

func TestReplicationTakesOneDestination(t *testing.T) {
	m := newMock(t)
	src := mkFS(t, m, "s")

	_, err := m.CreateReplicationConfiguration(context.Background(), src,
		[]driver.DestinationToCreate{{Region: "us-west-2"}, {Region: "eu-west-1"}})
	wantKind(t, err, driver.KindValidation, errors.IsInvalidArgument)
	assertNoReplication(t, m, src)
}

func TestReplicatingProtectionSurvivesSnapshot(t *testing.T) {
	ctx := context.Background()
	m := newMock(t)
	src, dst := mkFS(t, m, "s"), mkFS(t, m, "d")
	disable(t, m, dst)

	if _, err := m.CreateReplicationConfiguration(ctx, src, []driver.DestinationToCreate{{FileSystemID: dst}}); err != nil {
		t.Fatal(err)
	}

	snap, err := snapshottest.Take(ctx, m, snapshot.Options{IncludeBodies: true})
	if err != nil {
		t.Fatal(err)
	}

	m2 := newMock(t)
	if err = m2.Restore(ctx, snap); err != nil {
		t.Fatal(err)
	}

	if got := protectionOf(t, m2, dst); got != driver.ProtectionReplicating {
		t.Fatalf("restored protection = %s, want REPLICATING", got)
	}

	if err = m2.DeleteReplicationConfiguration(ctx, src); err != nil {
		t.Fatal(err)
	}

	if got := protectionOf(t, m2, dst); got != driver.ProtectionEnabled {
		t.Fatalf("after delete on restored state = %s, want ENABLED", got)
	}
}

func TestPermittedThroughputModel(t *testing.T) {
	const (
		mib = 1 << 20
		gib = 1 << 30
	)

	tests := []struct {
		name   string
		region string
		in     driver.CreateFileSystemInput
		want   float64
	}{
		{"bursting small, minimum", "us-east-1", driver.CreateFileSystemInput{}, 100 * mib},
		{"elastic high region", "us-east-1", driver.CreateFileSystemInput{ThroughputMode: driver.ThroughputElastic}, 5 * gib},
		{"elastic other region", "eu-north-1", driver.CreateFileSystemInput{ThroughputMode: driver.ThroughputElastic}, 1 * gib},
		{"provisioned unchanged", "us-east-1", driver.CreateFileSystemInput{
			ThroughputMode: driver.ThroughputProvisioned, ProvisionedThroughputInMibps: 10}, 10 * mib},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			clk := config.NewFakeClock(time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC))
			opts := config.NewOptions(config.WithClock(clk), config.WithRegion(tc.region))
			m := efs.New(opts)
			cw := cloudwatch.New(opts)
			m.SetMonitoring(cw)

			tc.in.CreationToken = "t"

			fs, err := m.CreateFileSystem(ctx, tc.in)
			if err != nil {
				t.Fatal(err)
			}

			m.Tick(context.Background(), clk.Now())

			res, err := cw.GetMetricData(ctx, mondriver.GetMetricInput{
				Namespace: "AWS/EFS", MetricName: "PermittedThroughput",
				Dimensions: map[string]string{"FileSystemId": fs.FileSystemID},
				StartTime:  clk.Now().Add(-time.Minute), EndTime: clk.Now().Add(time.Minute), Period: 60, Stat: "Maximum",
			})
			if err != nil || len(res.Values) != 1 || res.Values[0] != tc.want {
				t.Fatalf("PermittedThroughput = %+v, %v; want %v", res, err, tc.want)
			}
		})
	}
}

func TestReplicationOppositeDirectionCreatesDoNotDeadlock(t *testing.T) {
	const pairs = 300

	ctx := context.Background()
	m := newMock(t)

	done := make(chan struct{})

	go func() {
		defer close(done)

		for i := 0; i < pairs; i++ {
			a, b := mkFS(t, m, "a"+strconv.Itoa(i)), mkFS(t, m, "b"+strconv.Itoa(i))
			disable(t, m, a)
			disable(t, m, b)

			errs := make([]error, 2)

			var wg sync.WaitGroup

			wg.Add(2)

			go func() {
				defer wg.Done()

				_, errs[0] = m.CreateReplicationConfiguration(ctx, a, []driver.DestinationToCreate{{FileSystemID: b}})
			}()

			go func() {
				defer wg.Done()

				_, errs[1] = m.CreateReplicationConfiguration(ctx, b, []driver.DestinationToCreate{{FileSystemID: a}})
			}()

			wg.Wait()

			okCount := 0

			for _, err := range errs {
				if err == nil {
					okCount++

					continue
				}

				wantKind(t, err, driver.KindConflict, errors.IsAlreadyExists)
			}

			if okCount != 1 {
				t.Errorf("pair %d: %d creates succeeded, want exactly 1 (%v)", i, okCount, errs)
			}
		}
	}()

	select {
	case <-done:
	case <-time.After(30 * time.Second):
		t.Fatal("opposite-direction CreateReplicationConfiguration calls deadlocked")
	}
}

func TestDeleteFileSystemBlockedForReplicationDestination(t *testing.T) {
	ctx := context.Background()
	m := newMock(t)
	src, dst := mkFS(t, m, "s"), mkFS(t, m, "d")
	disable(t, m, dst)

	if _, err := m.CreateReplicationConfiguration(ctx, src, []driver.DestinationToCreate{{FileSystemID: dst}}); err != nil {
		t.Fatal(err)
	}

	err := m.DeleteFileSystem(ctx, dst)
	wantKind(t, err, driver.KindFileSystem, errors.IsFailedPrecondition)

	if got := protectionOf(t, m, dst); got != driver.ProtectionReplicating {
		t.Fatalf("blocked delete changed destination protection to %s", got)
	}

	if err = m.DeleteReplicationConfiguration(ctx, src); err != nil {
		t.Fatal(err)
	}

	if err = m.DeleteFileSystem(ctx, dst); err != nil {
		t.Fatalf("delete after replication removed: %v", err)
	}
}

func TestUpdateProtectionRacingCreateStaysConsistent(t *testing.T) {
	const iterations = 300

	ctx := context.Background()
	m := newMock(t)

	done := make(chan struct{})

	go func() {
		defer close(done)

		for i := 0; i < iterations; i++ {
			src, dst := mkFS(t, m, "s"+strconv.Itoa(i)), mkFS(t, m, "d"+strconv.Itoa(i))
			disable(t, m, dst)

			var (
				wg        sync.WaitGroup
				createErr error
			)

			wg.Add(2)

			go func() {
				defer wg.Done()

				_, createErr = m.CreateReplicationConfiguration(ctx, src, []driver.DestinationToCreate{{FileSystemID: dst}})
			}()

			go func() {
				defer wg.Done()

				_, _ = m.UpdateFileSystemProtection(ctx, dst, driver.ProtectionEnabled)
			}()

			wg.Wait()

			got := protectionOf(t, m, dst)

			if createErr == nil {
				if got != driver.ProtectionReplicating {
					t.Errorf("iteration %d: replication exists but destination protection is %s", i, got)
				}

				continue
			}

			wantKind(t, createErr, driver.KindValidation, errors.IsInvalidArgument)

			if got != driver.ProtectionEnabled {
				t.Errorf("iteration %d: create failed but destination protection is %s", i, got)
			}
		}
	}()

	select {
	case <-done:
	case <-time.After(30 * time.Second):
		t.Fatal("update/create race hung")
	}
}

func TestDeleteReplicationConfigurationByDestinationID(t *testing.T) {
	ctx := context.Background()
	m := newMock(t)
	src, dst, other := mkFS(t, m, "s"), mkFS(t, m, "d"), mkFS(t, m, "o")
	disable(t, m, dst)

	if _, err := m.CreateReplicationConfiguration(ctx, src, []driver.DestinationToCreate{{FileSystemID: dst}}); err != nil {
		t.Fatal(err)
	}

	err := m.DeleteReplicationConfiguration(ctx, other)
	wantKind(t, err, driver.KindReplication, errors.IsNotFound)

	err = m.DeleteReplicationConfiguration(ctx, "fs-missing")
	wantKind(t, err, driver.KindFileSystem, errors.IsNotFound)

	if err = m.DeleteReplicationConfiguration(ctx, dst); err != nil {
		t.Fatalf("delete via destination id: %v", err)
	}

	assertNoReplication(t, m, src)

	if got := protectionOf(t, m, dst); got != driver.ProtectionEnabled {
		t.Fatalf("destination protection = %s, want ENABLED", got)
	}

	err = m.DeleteReplicationConfiguration(ctx, dst)
	wantKind(t, err, driver.KindReplication, errors.IsNotFound)
}
