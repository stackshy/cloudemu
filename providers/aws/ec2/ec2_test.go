package ec2

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/compute"
	"github.com/stackshy/cloudemu/v2/services/compute/driver"
	mondriver "github.com/stackshy/cloudemu/v2/services/monitoring/driver"
)

func newTestMock() *Mock {
	fc := config.NewFakeClock(time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC))
	opts := config.NewOptions(config.WithClock(fc), config.WithRegion("us-east-1"))
	return New(opts)
}

// TestAsyncSettleInstanceAndVolume pins that with WithAsyncSettle a freshly
// created instance/volume reports the intermediate state until the settle
// window elapses on the FakeClock, then the final state. Default (no
// WithAsyncSettle) behavior is covered by every other test reporting terminal
// state immediately.
func TestAsyncSettleInstanceAndVolume(t *testing.T) {
	fc := config.NewFakeClock(time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC))
	opts := config.NewOptions(config.WithClock(fc), config.WithRegion("us-east-1"), config.WithAsyncSettle())
	m := New(opts)
	ctx := context.Background()

	run, err := m.RunInstances(ctx, defaultConfig(), 1)
	requireNoError(t, err)
	// RunInstances response reports pending (matches real EC2).
	assertEqual(t, "pending", run[0].State)

	got, err := m.DescribeInstances(ctx, []string{run[0].ID}, nil, driver.DescribeInstancesOptions{})
	requireNoError(t, err)
	assertEqual(t, "pending", got[0].State)

	fc.Advance(3 * time.Second) // past DefaultInstanceSettle (2s)
	got, err = m.DescribeInstances(ctx, []string{run[0].ID}, nil, driver.DescribeInstancesOptions{})
	requireNoError(t, err)
	assertEqual(t, "running", got[0].State)

	vol, err := m.CreateVolume(ctx, driver.VolumeConfig{Size: 10})
	requireNoError(t, err)
	assertEqual(t, "creating", vol.State)

	dv, err := m.DescribeVolumes(ctx, []string{vol.ID})
	requireNoError(t, err)
	assertEqual(t, "creating", dv[0].State)

	fc.Advance(2 * time.Second) // past DefaultVolumeSettle (1s)
	dv, err = m.DescribeVolumes(ctx, []string{vol.ID})
	requireNoError(t, err)
	assertEqual(t, "available", dv[0].State)
}

func defaultConfig() driver.InstanceConfig {
	return driver.InstanceConfig{
		ImageID:      "ami-12345",
		InstanceType: "t2.micro",
		Tags:         map[string]string{"env": "test"},
	}
}

func TestRunInstances(t *testing.T) {
	tests := []struct {
		name      string
		count     int
		expectErr bool
		expectLen int
	}{
		{name: "single instance", count: 1, expectLen: 1},
		{name: "multiple instances", count: 3, expectLen: 3},
		{name: "zero count", count: 0, expectErr: true},
		{name: "negative count", count: -1, expectErr: true},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			m := newTestMock()
			instances, err := m.RunInstances(context.Background(), defaultConfig(), tc.count)
			assertError(t, err, tc.expectErr)

			if tc.expectErr {
				return
			}

			assertEqual(t, tc.expectLen, len(instances))

			for _, inst := range instances {
				assertEqual(t, compute.StateRunning, inst.State)
				assertEqual(t, "ami-12345", inst.ImageID)
				assertEqual(t, "t2.micro", inst.InstanceType)
				assertNotEmpty(t, inst.ID)
				assertNotEmpty(t, inst.PrivateIP)
			}
		})
	}
}

func TestDescribeInstances(t *testing.T) {
	m := newTestMock()
	ctx := context.Background()

	instances, _ := m.RunInstances(ctx, defaultConfig(), 2)

	t.Run("all instances", func(t *testing.T) {
		result, err := m.DescribeInstances(ctx, nil, nil)
		requireNoError(t, err)
		assertEqual(t, 2, len(result))
	})

	t.Run("by ID", func(t *testing.T) {
		result, err := m.DescribeInstances(ctx, []string{instances[0].ID}, nil)
		requireNoError(t, err)
		assertEqual(t, 1, len(result))
		assertEqual(t, instances[0].ID, result[0].ID)
	})

	t.Run("filter by state", func(t *testing.T) {
		result, err := m.DescribeInstances(ctx, nil, []driver.DescribeFilter{
			{Name: "instance-state-name", Values: []string{"running"}},
		})
		requireNoError(t, err)
		assertEqual(t, 2, len(result))
	})

	t.Run("filter by instance-type", func(t *testing.T) {
		result, err := m.DescribeInstances(ctx, nil, []driver.DescribeFilter{
			{Name: "instance-type", Values: []string{"t2.micro"}},
		})
		requireNoError(t, err)
		assertEqual(t, 2, len(result))
	})

	t.Run("filter by tag", func(t *testing.T) {
		result, err := m.DescribeInstances(ctx, nil, []driver.DescribeFilter{
			{Name: "tag:env", Values: []string{"test"}},
		})
		requireNoError(t, err)
		assertEqual(t, 2, len(result))
	})

	t.Run("filter no match", func(t *testing.T) {
		result, err := m.DescribeInstances(ctx, nil, []driver.DescribeFilter{
			{Name: "instance-state-name", Values: []string{"stopped"}},
		})
		requireNoError(t, err)
		assertEqual(t, 0, len(result))
	})
}

func TestStartInstances(t *testing.T) {
	m := newTestMock()
	ctx := context.Background()

	instances, _ := m.RunInstances(ctx, defaultConfig(), 1)
	id := instances[0].ID

	_ = m.StopInstances(ctx, []string{id})

	t.Run("success", func(t *testing.T) {
		err := m.StartInstances(ctx, []string{id})
		requireNoError(t, err)

		result, _ := m.DescribeInstances(ctx, []string{id}, nil)
		assertEqual(t, compute.StateRunning, result[0].State)
	})

	t.Run("idempotent on already running", func(t *testing.T) {
		// Real AWS EC2 returns 200 OK with currentState=running when
		// StartInstances is called on an already-running instance.
		err := m.StartInstances(ctx, []string{id})
		requireNoError(t, err)

		result, _ := m.DescribeInstances(ctx, []string{id}, nil)
		assertEqual(t, compute.StateRunning, result[0].State)
	})

	t.Run("not found", func(t *testing.T) {
		err := m.StartInstances(ctx, []string{"i-nonexistent"})
		assertError(t, err, true)
	})

	t.Run("rejects start on terminated", func(t *testing.T) {
		// Real AWS rejects starting a terminated instance. The strict-state
		// behavior is intentional here.
		instances, _ := m.RunInstances(ctx, defaultConfig(), 1)
		termID := instances[0].ID
		_ = m.TerminateInstances(ctx, []string{termID})

		err := m.StartInstances(ctx, []string{termID})
		assertError(t, err, true)
	})
}

func TestStopInstances(t *testing.T) {
	m := newTestMock()
	ctx := context.Background()

	instances, _ := m.RunInstances(ctx, defaultConfig(), 1)
	id := instances[0].ID

	t.Run("success", func(t *testing.T) {
		err := m.StopInstances(ctx, []string{id})
		requireNoError(t, err)

		result, _ := m.DescribeInstances(ctx, []string{id}, nil)
		assertEqual(t, compute.StateStopped, result[0].State)
	})

	t.Run("idempotent on already stopped", func(t *testing.T) {
		// Real AWS EC2 returns 200 OK with currentState=stopped when
		// StopInstances is called on an already-stopped instance.
		err := m.StopInstances(ctx, []string{id})
		requireNoError(t, err)

		result, _ := m.DescribeInstances(ctx, []string{id}, nil)
		assertEqual(t, compute.StateStopped, result[0].State)
	})

	t.Run("rejects stop on terminated", func(t *testing.T) {
		// Real AWS rejects stopping a terminated instance. Strict-state behavior
		// is intentional here.
		instances, _ := m.RunInstances(ctx, defaultConfig(), 1)
		termID := instances[0].ID
		_ = m.TerminateInstances(ctx, []string{termID})

		err := m.StopInstances(ctx, []string{termID})
		assertError(t, err, true)
	})
}

func TestRebootInstances(t *testing.T) {
	m := newTestMock()
	ctx := context.Background()

	instances, _ := m.RunInstances(ctx, defaultConfig(), 1)
	id := instances[0].ID

	t.Run("success", func(t *testing.T) {
		err := m.RebootInstances(ctx, []string{id})
		requireNoError(t, err)

		result, _ := m.DescribeInstances(ctx, []string{id}, nil)
		assertEqual(t, compute.StateRunning, result[0].State)
	})
}

func TestTerminateInstances(t *testing.T) {
	m := newTestMock()
	ctx := context.Background()

	instances, _ := m.RunInstances(ctx, defaultConfig(), 1)
	id := instances[0].ID

	t.Run("success", func(t *testing.T) {
		err := m.TerminateInstances(ctx, []string{id})
		requireNoError(t, err)

		result, _ := m.DescribeInstances(ctx, []string{id}, nil)
		assertEqual(t, compute.StateTerminated, result[0].State)
	})

	t.Run("cannot terminate terminated", func(t *testing.T) {
		err := m.TerminateInstances(ctx, []string{id})
		assertError(t, err, true)
	})
}

func TestModifyInstance(t *testing.T) {
	m := newTestMock()
	ctx := context.Background()

	instances, _ := m.RunInstances(ctx, defaultConfig(), 1)
	id := instances[0].ID

	t.Run("must be stopped", func(t *testing.T) {
		err := m.ModifyInstance(ctx, id, driver.ModifyInstanceInput{InstanceType: "t2.large"})
		assertError(t, err, true)
	})

	_ = m.StopInstances(ctx, []string{id})

	t.Run("success - change type", func(t *testing.T) {
		err := m.ModifyInstance(ctx, id, driver.ModifyInstanceInput{InstanceType: "t2.large"})
		requireNoError(t, err)

		result, _ := m.DescribeInstances(ctx, []string{id}, nil)
		assertEqual(t, "t2.large", result[0].InstanceType)
	})

	t.Run("success - change tags", func(t *testing.T) {
		err := m.ModifyInstance(ctx, id, driver.ModifyInstanceInput{Tags: map[string]string{"new": "tag"}})
		requireNoError(t, err)

		result, _ := m.DescribeInstances(ctx, []string{id}, nil)
		assertEqual(t, "tag", result[0].Tags["new"])
	})

	t.Run("not found", func(t *testing.T) {
		err := m.ModifyInstance(ctx, "i-nonexistent", driver.ModifyInstanceInput{})
		assertError(t, err, true)
	})
}

func TestMatchesFilters(t *testing.T) {
	inst := &instanceData{
		ID:            "i-123",
		InstanceType:  "t2.micro",
		State:         "running",
		ImageID:       "ami-abc",
		VPCID:         "vpc-1",
		SubnetID:      "subnet-1",
		PrivateIP:     "10.0.0.5",
		keyName:       "my-key",
		reservationID: "r-1",
		Tags:          map[string]string{"env": "prod"},
	}

	f := func(name string, values ...string) []driver.DescribeFilter {
		return []driver.DescribeFilter{{Name: name, Values: values}}
	}

	tests := []struct {
		name    string
		filters []driver.DescribeFilter
		expect  bool
	}{
		{name: "no filters", filters: nil, expect: true},
		{name: "match instance-id", filters: f("instance-id", "i-123"), expect: true},
		{name: "no match instance-id", filters: f("instance-id", "i-999"), expect: false},
		{name: "match tag", filters: f("tag:env", "prod"), expect: true},
		{name: "no match tag", filters: f("tag:env", "dev"), expect: false},
		{name: "match tag-key", filters: f("tag-key", "env"), expect: true},
		{name: "no match tag-key", filters: f("tag-key", "team"), expect: false},
		{name: "match vpc-id", filters: f("vpc-id", "vpc-1"), expect: true},
		{name: "no match vpc-id", filters: f("vpc-id", "vpc-9"), expect: false},
		{name: "match subnet-id", filters: f("subnet-id", "subnet-1"), expect: true},
		{name: "no match subnet-id", filters: f("subnet-id", "subnet-9"), expect: false},
		{name: "match image-id", filters: f("image-id", "ami-abc"), expect: true},
		{name: "match private-ip-address", filters: f("private-ip-address", "10.0.0.5"), expect: true},
		{name: "match private-dns-name", filters: f("private-dns-name", "ip-10-0-0-5.ec2.internal"), expect: true},
		{name: "match key-name", filters: f("key-name", "my-key"), expect: true},
		{name: "match reservation-id", filters: f("reservation-id", "r-1"), expect: true},
		{name: "match availability-zone", filters: f("availability-zone", instanceZone), expect: true},
		{name: "match architecture", filters: f("architecture", instanceArchitecture), expect: true},
		{name: "no match instance-lifecycle spot", filters: f("instance-lifecycle", "spot"), expect: false},
		// An unknown filter never matches (DescribeInstances rejects it up front).
		{name: "unknown filter does not match", filters: f("unknown", "x"), expect: false},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			result := matchesFilters(inst, tc.filters, time.Now())
			assertEqual(t, tc.expect, result)
		})
	}
}

func TestLifecycleStateMachine(t *testing.T) {
	m := newTestMock()
	ctx := context.Background()

	instances, _ := m.RunInstances(ctx, defaultConfig(), 1)
	id := instances[0].ID

	// running -> stop -> stopped
	requireNoError(t, m.StopInstances(ctx, []string{id}))
	desc, _ := m.DescribeInstances(ctx, []string{id}, nil)
	assertEqual(t, compute.StateStopped, desc[0].State)

	// stopped -> start -> running
	requireNoError(t, m.StartInstances(ctx, []string{id}))
	desc, _ = m.DescribeInstances(ctx, []string{id}, nil)
	assertEqual(t, compute.StateRunning, desc[0].State)

	// running -> reboot -> running
	requireNoError(t, m.RebootInstances(ctx, []string{id}))
	desc, _ = m.DescribeInstances(ctx, []string{id}, nil)
	assertEqual(t, compute.StateRunning, desc[0].State)

	// running -> terminate -> terminated
	requireNoError(t, m.TerminateInstances(ctx, []string{id}))
	desc, _ = m.DescribeInstances(ctx, []string{id}, nil)
	assertEqual(t, compute.StateTerminated, desc[0].State)
}

// Volume Tests
func TestCreateVolume(t *testing.T) {
	tests := []struct {
		name      string
		cfg       driver.VolumeConfig
		expectErr bool
	}{
		{
			name:      "success",
			cfg:       driver.VolumeConfig{Size: 100, VolumeType: "gp3", Tags: map[string]string{"env": "test"}},
			expectErr: false,
		},
		{
			name:      "default volume type",
			cfg:       driver.VolumeConfig{Size: 50},
			expectErr: false,
		},
		{
			name:      "zero size without snapshot",
			cfg:       driver.VolumeConfig{Size: 0},
			expectErr: true,
		},
		{
			name:      "negative size",
			cfg:       driver.VolumeConfig{Size: -1},
			expectErr: true,
		},
		{
			name:      "size from snapshot",
			cfg:       driver.VolumeConfig{SnapshotID: "snap-0123456789abcdef0"},
			expectErr: false,
		},
		{
			name:      "largest gp3",
			cfg:       driver.VolumeConfig{Size: 16384, VolumeType: "gp3"},
			expectErr: false,
		},
		{
			name:      "gp3 above maximum",
			cfg:       driver.VolumeConfig{Size: 16385, VolumeType: "gp3"},
			expectErr: true,
		},
		{
			name:      "io2 above 16 TiB",
			cfg:       driver.VolumeConfig{Size: 65536, VolumeType: "io2"},
			expectErr: false,
		},
		{
			name:      "io2 above maximum",
			cfg:       driver.VolumeConfig{Size: 65537, VolumeType: "io2"},
			expectErr: true,
		},
		{
			name:      "standard above maximum",
			cfg:       driver.VolumeConfig{Size: 1025, VolumeType: "standard"},
			expectErr: true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			m := newTestMock()
			ctx := context.Background()

			vol, err := m.CreateVolume(ctx, tc.cfg)
			if tc.expectErr && !cerrors.IsInvalidArgument(err) {
				t.Fatalf("CreateVolume(%+v) error = %v, want InvalidArgument", tc.cfg, err)
			}
			assertError(t, err, tc.expectErr)

			if tc.expectErr {
				return
			}

			assertNotEmpty(t, vol.ID)
			assertEqual(t, tc.cfg.Size, vol.Size)
			assertEqual(t, "available", vol.State)
			assertNotEmpty(t, vol.CreatedAt)
		})
	}
}

func TestDeleteVolume(t *testing.T) {
	t.Run("success", func(t *testing.T) {
		m := newTestMock()
		ctx := context.Background()

		vol, err := m.CreateVolume(ctx, driver.VolumeConfig{Size: 10})
		requireNoError(t, err)

		err = m.DeleteVolume(ctx, vol.ID)
		requireNoError(t, err)

		// Should be gone: describing the deleted ID now yields NotFound,
		// matching real EC2 (InvalidVolume.NotFound) rather than empty success.
		_, err = m.DescribeVolumes(ctx, []string{vol.ID})
		assertError(t, err, true)
	})

	t.Run("not found", func(t *testing.T) {
		m := newTestMock()
		ctx := context.Background()

		err := m.DeleteVolume(ctx, "vol-nonexistent")
		assertError(t, err, true)
	})
}

func TestDescribeVolumes(t *testing.T) {
	m := newTestMock()
	ctx := context.Background()

	vol1, err := m.CreateVolume(ctx, driver.VolumeConfig{Size: 10})
	requireNoError(t, err)

	vol2, err := m.CreateVolume(ctx, driver.VolumeConfig{Size: 20})
	requireNoError(t, err)

	t.Run("describe all", func(t *testing.T) {
		vols, err := m.DescribeVolumes(ctx, nil)
		requireNoError(t, err)
		assertEqual(t, 2, len(vols))
	})

	t.Run("describe by ID", func(t *testing.T) {
		vols, err := m.DescribeVolumes(ctx, []string{vol1.ID})
		requireNoError(t, err)
		assertEqual(t, 1, len(vols))
		assertEqual(t, vol1.ID, vols[0].ID)
	})

	t.Run("empty list", func(t *testing.T) {
		fresh := newTestMock()
		vols, err := fresh.DescribeVolumes(ctx, nil)
		requireNoError(t, err)
		assertEqual(t, 0, len(vols))
	})

	// Keep vol2 referenced to avoid unused variable
	assertNotEmpty(t, vol2.ID)
}

func TestAttachVolume(t *testing.T) {
	t.Run("success", func(t *testing.T) {
		m := newTestMock()
		ctx := context.Background()

		instances, err := m.RunInstances(ctx, defaultConfig(), 1)
		requireNoError(t, err)

		vol, err := m.CreateVolume(ctx, driver.VolumeConfig{Size: 10})
		requireNoError(t, err)

		err = m.AttachVolume(ctx, vol.ID, instances[0].ID, "/dev/sdf")
		requireNoError(t, err)

		// Verify state changed to in-use
		vols, err := m.DescribeVolumes(ctx, []string{vol.ID})
		requireNoError(t, err)
		assertEqual(t, 1, len(vols))
		assertEqual(t, "in-use", vols[0].State)
		assertEqual(t, instances[0].ID, vols[0].AttachedTo)
	})

	t.Run("nonexistent instance", func(t *testing.T) {
		m := newTestMock()
		ctx := context.Background()

		vol, err := m.CreateVolume(ctx, driver.VolumeConfig{Size: 10})
		requireNoError(t, err)

		err = m.AttachVolume(ctx, vol.ID, "i-nonexistent", "/dev/sdf")
		assertError(t, err, true)
	})

	t.Run("nonexistent volume", func(t *testing.T) {
		m := newTestMock()
		ctx := context.Background()

		instances, err := m.RunInstances(ctx, defaultConfig(), 1)
		requireNoError(t, err)

		err = m.AttachVolume(ctx, "vol-nonexistent", instances[0].ID, "/dev/sdf")
		assertError(t, err, true)
	})
}

func TestDetachVolume(t *testing.T) {
	t.Run("success", func(t *testing.T) {
		m := newTestMock()
		ctx := context.Background()

		instances, err := m.RunInstances(ctx, defaultConfig(), 1)
		requireNoError(t, err)

		vol, err := m.CreateVolume(ctx, driver.VolumeConfig{Size: 10})
		requireNoError(t, err)

		err = m.AttachVolume(ctx, vol.ID, instances[0].ID, "/dev/sdf")
		requireNoError(t, err)

		err = m.DetachVolume(ctx, vol.ID, "", "")
		requireNoError(t, err)

		// Verify state changed back to available
		vols, err := m.DescribeVolumes(ctx, []string{vol.ID})
		requireNoError(t, err)
		assertEqual(t, 1, len(vols))
		assertEqual(t, "available", vols[0].State)
	})

	t.Run("detach unattached volume", func(t *testing.T) {
		m := newTestMock()
		ctx := context.Background()

		vol, err := m.CreateVolume(ctx, driver.VolumeConfig{Size: 10})
		requireNoError(t, err)

		err = m.DetachVolume(ctx, vol.ID, "", "")
		assertError(t, err, true)
	})
}

// TestAttachVolumeConcurrentSingleWinner reproduces audit #6: two concurrent
// AttachVolume calls on the same available volume must have exactly one winner
// (the loser sees VolumeInUse), and the field mutations must not race with a
// concurrent DescribeVolumes reader. Run under `go test -race` to prove it.
func TestAttachVolumeConcurrentSingleWinner(t *testing.T) {
	m := newTestMock()
	ctx := context.Background()

	insts, err := m.RunInstances(ctx, defaultConfig(), 2)
	requireNoError(t, err)

	vol, err := m.CreateVolume(ctx, driver.VolumeConfig{Size: 10})
	requireNoError(t, err)

	var (
		mu        sync.Mutex
		successes int
		wg        sync.WaitGroup
	)

	// Concurrent readers race the attach writers on the shared volume struct.
	stop := make(chan struct{})

	for range 2 {
		wg.Add(1)

		go func() {
			defer wg.Done()

			for {
				select {
				case <-stop:
					return
				default:
					_, _ = m.DescribeVolumes(ctx, []string{vol.ID})
				}
			}
		}()
	}

	for _, inst := range insts {
		wg.Add(1)

		go func(instanceID string) {
			defer wg.Done()

			if attachErr := m.AttachVolume(ctx, vol.ID, instanceID, "/dev/sdf"); attachErr == nil {
				mu.Lock()
				successes++
				mu.Unlock()
			}
		}(inst.ID)
	}

	// Let the two attach goroutines settle, then stop the readers.
	for range 2 {
		<-time.After(time.Millisecond)
	}

	close(stop)
	wg.Wait()

	if successes != 1 {
		t.Fatalf("expected exactly one concurrent attach to win, got %d successes", successes)
	}

	vols, err := m.DescribeVolumes(ctx, []string{vol.ID})
	requireNoError(t, err)
	assertEqual(t, 1, len(vols))
	assertEqual(t, "in-use", vols[0].State)
}

// Snapshot Tests
func TestCreateSnapshot(t *testing.T) {
	t.Run("success", func(t *testing.T) {
		m := newTestMock()
		ctx := context.Background()

		vol, err := m.CreateVolume(ctx, driver.VolumeConfig{Size: 50})
		requireNoError(t, err)

		snap, err := m.CreateSnapshot(ctx, driver.SnapshotConfig{
			VolumeID:    vol.ID,
			Description: "test snapshot",
			Tags:        map[string]string{"env": "test"},
		})
		requireNoError(t, err)

		assertNotEmpty(t, snap.ID)
		assertEqual(t, vol.ID, snap.VolumeID)
		assertEqual(t, "completed", snap.State)
		assertEqual(t, "test snapshot", snap.Description)
		assertEqual(t, 50, snap.Size)
		assertNotEmpty(t, snap.CreatedAt)
	})

	t.Run("nonexistent volume", func(t *testing.T) {
		m := newTestMock()
		ctx := context.Background()

		_, err := m.CreateSnapshot(ctx, driver.SnapshotConfig{
			VolumeID: "vol-nonexistent",
		})
		assertError(t, err, true)
	})
}

func TestDeleteSnapshot(t *testing.T) {
	t.Run("success", func(t *testing.T) {
		m := newTestMock()
		ctx := context.Background()

		vol, err := m.CreateVolume(ctx, driver.VolumeConfig{Size: 10})
		requireNoError(t, err)

		snap, err := m.CreateSnapshot(ctx, driver.SnapshotConfig{VolumeID: vol.ID})
		requireNoError(t, err)

		err = m.DeleteSnapshot(ctx, snap.ID)
		requireNoError(t, err)

		// Should be gone: describing the deleted ID now yields NotFound,
		// matching real EC2 (InvalidSnapshot.NotFound) rather than empty success.
		_, err = m.DescribeSnapshots(ctx, []string{snap.ID})
		assertError(t, err, true)
	})

	t.Run("not found", func(t *testing.T) {
		m := newTestMock()
		ctx := context.Background()

		err := m.DeleteSnapshot(ctx, "snap-nonexistent")
		assertError(t, err, true)
	})
}

func TestDescribeSnapshots(t *testing.T) {
	m := newTestMock()
	ctx := context.Background()

	vol, err := m.CreateVolume(ctx, driver.VolumeConfig{Size: 10})
	requireNoError(t, err)

	snap1, err := m.CreateSnapshot(ctx, driver.SnapshotConfig{VolumeID: vol.ID})
	requireNoError(t, err)

	snap2, err := m.CreateSnapshot(ctx, driver.SnapshotConfig{VolumeID: vol.ID})
	requireNoError(t, err)

	t.Run("describe all", func(t *testing.T) {
		snaps, err := m.DescribeSnapshots(ctx, nil)
		requireNoError(t, err)
		assertEqual(t, 2, len(snaps))
	})

	t.Run("describe by ID", func(t *testing.T) {
		snaps, err := m.DescribeSnapshots(ctx, []string{snap1.ID})
		requireNoError(t, err)
		assertEqual(t, 1, len(snaps))
		assertEqual(t, snap1.ID, snaps[0].ID)
	})

	// Keep snap2 referenced
	assertNotEmpty(t, snap2.ID)
}

// Image Tests
func TestCreateImage(t *testing.T) {
	t.Run("success", func(t *testing.T) {
		m := newTestMock()
		ctx := context.Background()

		instances, err := m.RunInstances(ctx, defaultConfig(), 1)
		requireNoError(t, err)

		img, err := m.CreateImage(ctx, driver.ImageConfig{
			InstanceID:  instances[0].ID,
			Name:        "my-image",
			Description: "test image",
			Tags:        map[string]string{"env": "test"},
		})
		requireNoError(t, err)

		assertNotEmpty(t, img.ID)
		assertEqual(t, "my-image", img.Name)
		assertEqual(t, "available", img.State)
		assertEqual(t, "test image", img.Description)
		assertNotEmpty(t, img.CreatedAt)
	})

	t.Run("nonexistent instance", func(t *testing.T) {
		m := newTestMock()
		ctx := context.Background()

		_, err := m.CreateImage(ctx, driver.ImageConfig{
			InstanceID: "i-nonexistent",
			Name:       "bad-image",
		})
		assertError(t, err, true)
	})
}

func TestDeregisterImage(t *testing.T) {
	t.Run("success", func(t *testing.T) {
		m := newTestMock()
		ctx := context.Background()

		instances, err := m.RunInstances(ctx, defaultConfig(), 1)
		requireNoError(t, err)

		img, err := m.CreateImage(ctx, driver.ImageConfig{
			InstanceID: instances[0].ID,
			Name:       "del-image",
		})
		requireNoError(t, err)

		err = m.DeregisterImage(ctx, img.ID)
		requireNoError(t, err)

		// Should be gone: describing the deleted ID now yields NotFound,
		// matching real EC2 (InvalidAMIID.NotFound) rather than empty success.
		_, err = m.DescribeImages(ctx, []string{img.ID})
		assertError(t, err, true)
	})

	t.Run("not found", func(t *testing.T) {
		m := newTestMock()
		ctx := context.Background()

		err := m.DeregisterImage(ctx, "ami-nonexistent")
		assertError(t, err, true)
	})
}

func TestDescribeImages(t *testing.T) {
	m := newTestMock()
	ctx := context.Background()

	instances, err := m.RunInstances(ctx, defaultConfig(), 1)
	requireNoError(t, err)

	img1, err := m.CreateImage(ctx, driver.ImageConfig{
		InstanceID: instances[0].ID,
		Name:       "image-1",
	})
	requireNoError(t, err)

	img2, err := m.CreateImage(ctx, driver.ImageConfig{
		InstanceID: instances[0].ID,
		Name:       "image-2",
	})
	requireNoError(t, err)

	t.Run("describe all", func(t *testing.T) {
		imgs, err := m.DescribeImages(ctx, nil)
		requireNoError(t, err)
		assertEqual(t, 2, len(imgs))
	})

	t.Run("describe by ID", func(t *testing.T) {
		imgs, err := m.DescribeImages(ctx, []string{img1.ID})
		requireNoError(t, err)
		assertEqual(t, 1, len(imgs))
		assertEqual(t, img1.ID, imgs[0].ID)
	})

	// Keep img2 referenced
	assertNotEmpty(t, img2.ID)
}

// TestCopySnapshotClonesSource pins that CopySnapshot copies the source size,
// encryption, description, and tags into a fresh snap-id, and reports NotFound
// for a missing source.
func TestCopySnapshotClonesSource(t *testing.T) {
	m := newTestMock()
	ctx := context.Background()

	vol, err := m.CreateVolume(ctx, driver.VolumeConfig{Size: 15, Encrypted: true})
	requireNoError(t, err)

	src, err := m.CreateSnapshot(ctx, driver.SnapshotConfig{VolumeID: vol.ID, Description: "orig"})
	requireNoError(t, err)

	cp, err := m.CopySnapshot(ctx, driver.CopySnapshotInput{
		SourceRegion:     "us-east-1",
		SourceSnapshotID: src.ID,
		Description:      "copy",
		Tags:             map[string]string{"k": "v"},
	})
	requireNoError(t, err)

	if cp.ID == src.ID || cp.ID == "" {
		t.Fatalf("copy id = %q, want fresh id != source %q", cp.ID, src.ID)
	}
	assertEqual(t, 15, cp.Size)
	assertEqual(t, true, cp.Encrypted)
	assertEqual(t, "copy", cp.Description)
	assertEqual(t, "v", cp.Tags["k"])
	// The copy is decoupled from the source volume, so it must not inherit the
	// source's volume id (a volume-id snapshot filter would otherwise match both).
	assertEqual(t, "vol-ffffffff", cp.VolumeID)

	_, err = m.CopySnapshot(ctx, driver.CopySnapshotInput{SourceSnapshotID: "snap-missing"})
	assertError(t, err, true)
	if !cerrors.IsNotFound(err) {
		t.Fatalf("CopySnapshot(missing) err = %v, want NotFound", err)
	}
}

// TestRegisterImageStoresMappings pins that RegisterImage records the supplied
// architecture, root device, and block device mappings, rejects duplicate
// names, and rejects references to a missing snapshot.
func TestRegisterImageStoresMappings(t *testing.T) {
	m := newTestMock()
	ctx := context.Background()

	vol, err := m.CreateVolume(ctx, driver.VolumeConfig{Size: 20})
	requireNoError(t, err)
	snap, err := m.CreateSnapshot(ctx, driver.SnapshotConfig{VolumeID: vol.ID})
	requireNoError(t, err)

	img, err := m.RegisterImage(ctx, driver.RegisterImageInput{
		Name:           "custom",
		Architecture:   "arm64",
		RootDeviceName: "/dev/xvda",
		BlockDeviceMappings: []driver.ImageBlockDeviceMapping{{
			DeviceName:          "/dev/xvda",
			SnapshotID:          snap.ID,
			VolumeSize:          20,
			VolumeType:          "gp3",
			DeleteOnTermination: true,
		}},
	})
	requireNoError(t, err)
	assertEqual(t, "arm64", img.Architecture)
	assertEqual(t, "/dev/xvda", img.RootDeviceName)
	assertEqual(t, 1, len(img.BlockDeviceMappings))
	assertEqual(t, snap.ID, img.BlockDeviceMappings[0].SnapshotID)

	_, err = m.RegisterImage(ctx, driver.RegisterImageInput{Name: "custom"})
	assertError(t, err, true)
	if !cerrors.IsAlreadyExists(err) {
		t.Fatalf("RegisterImage(dup) err = %v, want AlreadyExists", err)
	}

	_, err = m.RegisterImage(ctx, driver.RegisterImageInput{
		Name:                "refs-missing",
		BlockDeviceMappings: []driver.ImageBlockDeviceMapping{{DeviceName: "/dev/sda1", SnapshotID: "snap-missing"}},
	})
	assertError(t, err, true)
	if !cerrors.IsNotFound(err) {
		t.Fatalf("RegisterImage(missing snapshot) err = %v, want NotFound", err)
	}
}

// TestImportKeyPairStoresPublicKey pins that ImportKeyPair computes a
// colon-hex fingerprint, stores the public key, never retains private material,
// rejects duplicates, and rejects unparseable material.
func TestImportKeyPairStoresPublicKey(t *testing.T) {
	m := newTestMock()
	ctx := context.Background()

	priv, err := rsa.GenerateKey(rand.Reader, 2048)
	requireNoError(t, err)
	sshPub, err := ssh.NewPublicKey(&priv.PublicKey)
	requireNoError(t, err)
	authKey := ssh.MarshalAuthorizedKey(sshPub)

	kp, err := m.ImportKeyPair(ctx, driver.ImportKeyPairInput{Name: "k", PublicKeyMaterial: authKey})
	requireNoError(t, err)

	if len(kp.Fingerprint) != len("aa:bb:cc:dd:ee:ff:00:11:22:33:44:55:66:77:88:99") {
		t.Errorf("fingerprint = %q, want 16 colon-hex byte pairs (MD5)", kp.Fingerprint)
	}
	assertEqual(t, "", kp.PrivateKey)
	assertEqual(t, string(authKey), kp.PublicKey)

	_, err = m.ImportKeyPair(ctx, driver.ImportKeyPairInput{Name: "k", PublicKeyMaterial: authKey})
	assertError(t, err, true)
	if !cerrors.IsAlreadyExists(err) {
		t.Fatalf("ImportKeyPair(dup) err = %v, want AlreadyExists", err)
	}

	_, err = m.ImportKeyPair(ctx, driver.ImportKeyPairInput{Name: "bad", PublicKeyMaterial: []byte("not a key")})
	assertError(t, err, true)
	if !cerrors.IsInvalidArgument(err) {
		t.Fatalf("ImportKeyPair(bad material) err = %v, want InvalidArgument", err)
	}
}

// TestImportKeyPairEd25519Fingerprint pins that an imported ed25519 key is
// fingerprinted as the base64-encoded SHA-256 digest of the DER public key (real
// EC2's rule for ed25519), not the MD5-of-DER colon-hex used for RSA.
func TestImportKeyPairEd25519Fingerprint(t *testing.T) {
	m := newTestMock()
	ctx := context.Background()

	pub, _, err := ed25519.GenerateKey(rand.Reader)
	requireNoError(t, err)
	sshPub, err := ssh.NewPublicKey(pub)
	requireNoError(t, err)
	authKey := ssh.MarshalAuthorizedKey(sshPub)

	kp, err := m.ImportKeyPair(ctx, driver.ImportKeyPairInput{Name: "ed", PublicKeyMaterial: authKey})
	requireNoError(t, err)

	if strings.Contains(kp.Fingerprint, ":") {
		t.Fatalf("ed25519 fingerprint = %q, want base64 SHA-256 (no colon-hex MD5)", kp.Fingerprint)
	}

	raw, derr := base64.StdEncoding.DecodeString(kp.Fingerprint)
	if derr != nil || len(raw) != sha256.Size {
		t.Fatalf("ed25519 fingerprint = %q, want a base64-encoded 32-byte SHA-256 digest", kp.Fingerprint)
	}
}

// TestCreateVolumePerformanceDefaults pins the IOPS/throughput real AWS reports
// for a volume created without explicit provisioning: gp3 baselines at 3000 IOPS
// / 125 MiB/s, gp2 derives IOPS from size (3/GiB, clamped) and has no throughput,
// and explicitly provisioned values override the defaults. SDK/terraform read
// these back, so a missing default shows up as spurious drift.
func TestCreateVolumePerformanceDefaults(t *testing.T) {
	m := newTestMock()
	ctx := context.Background()

	cases := []struct {
		name           string
		cfg            driver.VolumeConfig
		wantIOPS       int
		wantThroughput int
	}{
		{"gp3 defaults", driver.VolumeConfig{Size: 10, VolumeType: "gp3"}, 3000, 125},
		{"gp3 explicit", driver.VolumeConfig{Size: 10, VolumeType: "gp3", IOPS: 5000, Throughput: 250}, 5000, 250},
		{"empty type defaults to gp3", driver.VolumeConfig{Size: 10}, 3000, 125},
		{"gp2 derives from size", driver.VolumeConfig{Size: 100, VolumeType: "gp2"}, 300, 0},
		{"gp2 floors at 100", driver.VolumeConfig{Size: 10, VolumeType: "gp2"}, 100, 0},
		{"gp2 caps at 16000", driver.VolumeConfig{Size: 16384, VolumeType: "gp2"}, 16000, 0},
		{"io1 passes through", driver.VolumeConfig{Size: 100, VolumeType: "io1", IOPS: 2000}, 2000, 0},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			vol, err := m.CreateVolume(ctx, tc.cfg)
			requireNoError(t, err)
			assertEqual(t, tc.wantIOPS, vol.IOPS)
			assertEqual(t, tc.wantThroughput, vol.Throughput)
		})
	}
}

// TestLaunchRootVolumePerformanceDefaults pins that the root EBS volume
// materialized at launch also carries the gp3 performance defaults, so
// DescribeVolumes / an instance's root_block_device report them.
func TestLaunchRootVolumePerformanceDefaults(t *testing.T) {
	m := newTestMock()
	ctx := context.Background()

	insts, err := m.RunInstances(ctx, driver.InstanceConfig{
		ImageID:      "ami-123",
		InstanceType: "t3.micro",
		BlockDeviceMappings: []driver.BlockDeviceMapping{
			{DeviceName: defaultRootDeviceName, Boot: true, AutoDelete: true},
		},
	}, 1)
	requireNoError(t, err)

	vols, err := m.DescribeVolumes(ctx, nil)
	requireNoError(t, err)

	var root *driver.VolumeInfo

	for i := range vols {
		if vols[i].AttachedTo == insts[0].ID {
			root = &vols[i]
		}
	}

	if root == nil {
		t.Fatalf("no root volume attached to %s", insts[0].ID)
	}

	assertEqual(t, "gp3", root.VolumeType)
	assertEqual(t, 3000, root.IOPS)
	assertEqual(t, 125, root.Throughput)
}

// TestModifyVolumeGrowsAndValidates pins that ModifyVolume captures originals,
// mutates the stored volume, rejects shrink, and reports NotFound for a missing
// volume.
func TestModifyVolumeGrowsAndValidates(t *testing.T) {
	m := newTestMock()
	ctx := context.Background()

	vol, err := m.CreateVolume(ctx, driver.VolumeConfig{Size: 20, VolumeType: "gp3", IOPS: 3000})
	requireNoError(t, err)

	mod, err := m.ModifyVolume(ctx, driver.ModifyVolumeInput{
		VolumeID:   vol.ID,
		Size:       50,
		IOPS:       6000,
		VolumeType: "io2",
	})
	requireNoError(t, err)
	assertEqual(t, "modifying", mod.ModificationState)
	assertEqual(t, 20, mod.OriginalSize)
	assertEqual(t, 50, mod.TargetSize)
	assertEqual(t, 3000, mod.OriginalIOPS)
	assertEqual(t, 6000, mod.TargetIOPS)
	assertEqual(t, "gp3", mod.OriginalVolumeType)
	assertEqual(t, "io2", mod.TargetVolumeType)

	vols, err := m.DescribeVolumes(ctx, []string{vol.ID})
	requireNoError(t, err)
	assertEqual(t, 50, vols[0].Size)
	assertEqual(t, 6000, vols[0].IOPS)
	assertEqual(t, "io2", vols[0].VolumeType)

	_, err = m.ModifyVolume(ctx, driver.ModifyVolumeInput{VolumeID: vol.ID, Size: 10})
	assertError(t, err, true)
	if !cerrors.IsInvalidArgument(err) {
		t.Fatalf("ModifyVolume(shrink) err = %v, want InvalidArgument", err)
	}

	_, err = m.ModifyVolume(ctx, driver.ModifyVolumeInput{VolumeID: "vol-missing", Size: 100})
	assertError(t, err, true)
	if !cerrors.IsNotFound(err) {
		t.Fatalf("ModifyVolume(missing) err = %v, want NotFound", err)
	}
}

func requireNoError(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
}

func assertError(t *testing.T, err error, expectErr bool) {
	t.Helper()
	switch {
	case expectErr && err == nil:
		t.Fatal("expected error but got nil")
	case !expectErr && err != nil:
		t.Fatalf("unexpected error: %v", err)
	}
}

func assertEqual(t *testing.T, expected, actual any) {
	t.Helper()
	if expected != actual {
		t.Errorf("expected %v, got %v", expected, actual)
	}
}

func assertNotEmpty(t *testing.T, s string) {
	t.Helper()
	if s == "" {
		t.Error("expected non-empty string")
	}
}

func assertTrue(t *testing.T, val bool, msg string) {
	t.Helper()
	if !val {
		t.Errorf("expected true: %s", msg)
	}
}

// Auto-Scaling Group Tests
func TestCreateAutoScalingGroup(t *testing.T) {
	tests := []struct {
		name      string
		cfg       driver.AutoScalingGroupConfig
		expectErr bool
	}{
		{
			name: "success",
			cfg: driver.AutoScalingGroupConfig{
				Name:              "my-asg",
				MinSize:           1,
				MaxSize:           5,
				DesiredCapacity:   2,
				InstanceConfig:    defaultConfig(),
				HealthCheckType:   "EC2",
				Tags:              map[string]string{"env": "test"},
				AvailabilityZones: []string{"us-east-1a", "us-east-1b"},
			},
		},
		{
			name: "empty name",
			cfg: driver.AutoScalingGroupConfig{
				MinSize:         1,
				MaxSize:         5,
				DesiredCapacity: 2,
				InstanceConfig:  defaultConfig(),
			},
			expectErr: true,
		},
		{
			name: "desired below min",
			cfg: driver.AutoScalingGroupConfig{
				Name:            "bad-desired",
				MinSize:         3,
				MaxSize:         5,
				DesiredCapacity: 1,
				InstanceConfig:  defaultConfig(),
			},
			expectErr: true,
		},
		{
			name: "desired above max",
			cfg: driver.AutoScalingGroupConfig{
				Name:            "bad-desired-high",
				MinSize:         1,
				MaxSize:         3,
				DesiredCapacity: 5,
				InstanceConfig:  defaultConfig(),
			},
			expectErr: true,
		},
		{
			name: "max less than min",
			cfg: driver.AutoScalingGroupConfig{
				Name:            "bad-bounds",
				MinSize:         5,
				MaxSize:         3,
				DesiredCapacity: 4,
				InstanceConfig:  defaultConfig(),
			},
			expectErr: true,
		},
		{
			name: "negative min",
			cfg: driver.AutoScalingGroupConfig{
				Name:            "neg-min",
				MinSize:         -1,
				MaxSize:         3,
				DesiredCapacity: 1,
				InstanceConfig:  defaultConfig(),
			},
			expectErr: true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			m := newTestMock()
			ctx := context.Background()
			asg, err := m.CreateAutoScalingGroup(ctx, tc.cfg)
			assertError(t, err, tc.expectErr)

			if tc.expectErr {
				return
			}

			assertEqual(t, tc.cfg.Name, asg.Name)
			assertEqual(t, tc.cfg.MinSize, asg.MinSize)
			assertEqual(t, tc.cfg.MaxSize, asg.MaxSize)
			assertEqual(t, tc.cfg.DesiredCapacity, asg.DesiredCapacity)
			assertEqual(t, tc.cfg.DesiredCapacity, asg.CurrentSize)
			assertEqual(t, tc.cfg.DesiredCapacity, len(asg.InstanceIDs))
			assertEqual(t, "active", asg.Status)
			assertEqual(t, tc.cfg.HealthCheckType, asg.HealthCheckType)
			assertNotEmpty(t, asg.CreatedAt)
			assertEqual(t, "test", asg.Tags["env"])
			assertEqual(t, 2, len(asg.AvailabilityZones))
		})
	}
}

func TestCreateAutoScalingGroupDuplicate(t *testing.T) {
	m := newTestMock()
	ctx := context.Background()

	cfg := driver.AutoScalingGroupConfig{
		Name:            "dup-asg",
		MinSize:         0,
		MaxSize:         2,
		DesiredCapacity: 1,
		InstanceConfig:  defaultConfig(),
	}

	_, err := m.CreateAutoScalingGroup(ctx, cfg)
	requireNoError(t, err)

	_, err = m.CreateAutoScalingGroup(ctx, cfg)
	assertError(t, err, true)
}

func TestDeleteAutoScalingGroup(t *testing.T) {
	t.Run("force delete with instances", func(t *testing.T) {
		m := newTestMock()
		ctx := context.Background()

		cfg := driver.AutoScalingGroupConfig{
			Name:            "del-force",
			MinSize:         1,
			MaxSize:         3,
			DesiredCapacity: 2,
			InstanceConfig:  defaultConfig(),
		}
		asg, err := m.CreateAutoScalingGroup(ctx, cfg)
		requireNoError(t, err)
		assertEqual(t, 2, len(asg.InstanceIDs))

		err = m.DeleteAutoScalingGroup(ctx, "del-force", true)
		requireNoError(t, err)

		// ASG should be gone
		_, err = m.GetAutoScalingGroup(ctx, "del-force")
		assertError(t, err, true)
	})

	t.Run("no force with instances fails", func(t *testing.T) {
		m := newTestMock()
		ctx := context.Background()

		cfg := driver.AutoScalingGroupConfig{
			Name:            "del-noforce",
			MinSize:         1,
			MaxSize:         3,
			DesiredCapacity: 2,
			InstanceConfig:  defaultConfig(),
		}
		_, err := m.CreateAutoScalingGroup(ctx, cfg)
		requireNoError(t, err)

		err = m.DeleteAutoScalingGroup(ctx, "del-noforce", false)
		assertError(t, err, true)
	})

	t.Run("no force with zero instances succeeds", func(t *testing.T) {
		m := newTestMock()
		ctx := context.Background()

		// Create with 1 instance, then scale down to 0 via update
		cfg := driver.AutoScalingGroupConfig{
			Name:            "del-empty",
			MinSize:         0,
			MaxSize:         3,
			DesiredCapacity: 1,
			InstanceConfig:  defaultConfig(),
		}
		_, err := m.CreateAutoScalingGroup(ctx, cfg)
		requireNoError(t, err)

		// Scale down to 0
		err = m.UpdateAutoScalingGroup(ctx, "del-empty", 0, 0, 3)
		requireNoError(t, err)

		err = m.DeleteAutoScalingGroup(ctx, "del-empty", false)
		requireNoError(t, err)
	})

	t.Run("not found", func(t *testing.T) {
		m := newTestMock()
		ctx := context.Background()

		err := m.DeleteAutoScalingGroup(ctx, "nonexistent", true)
		assertError(t, err, true)
	})
}

func TestGetAutoScalingGroup(t *testing.T) {
	t.Run("success", func(t *testing.T) {
		m := newTestMock()
		ctx := context.Background()

		cfg := driver.AutoScalingGroupConfig{
			Name:            "get-asg",
			MinSize:         1,
			MaxSize:         5,
			DesiredCapacity: 2,
			InstanceConfig:  defaultConfig(),
		}
		_, err := m.CreateAutoScalingGroup(ctx, cfg)
		requireNoError(t, err)

		asg, err := m.GetAutoScalingGroup(ctx, "get-asg")
		requireNoError(t, err)
		assertEqual(t, "get-asg", asg.Name)
		assertEqual(t, 2, asg.DesiredCapacity)
		assertEqual(t, 2, asg.CurrentSize)
	})

	t.Run("not found", func(t *testing.T) {
		m := newTestMock()
		ctx := context.Background()

		_, err := m.GetAutoScalingGroup(ctx, "missing")
		assertError(t, err, true)
	})
}

func TestListAutoScalingGroups(t *testing.T) {
	t.Run("empty", func(t *testing.T) {
		m := newTestMock()
		ctx := context.Background()

		asgs, err := m.ListAutoScalingGroups(ctx)
		requireNoError(t, err)
		assertEqual(t, 0, len(asgs))
	})

	t.Run("multiple", func(t *testing.T) {
		m := newTestMock()
		ctx := context.Background()

		for _, name := range []string{"asg-a", "asg-b", "asg-c"} {
			_, err := m.CreateAutoScalingGroup(ctx, driver.AutoScalingGroupConfig{
				Name:            name,
				MinSize:         1,
				MaxSize:         2,
				DesiredCapacity: 1,
				InstanceConfig:  defaultConfig(),
			})
			requireNoError(t, err)
		}

		asgs, err := m.ListAutoScalingGroups(ctx)
		requireNoError(t, err)
		assertEqual(t, 3, len(asgs))
	})
}

func TestUpdateAutoScalingGroup(t *testing.T) {
	t.Run("scale up", func(t *testing.T) {
		m := newTestMock()
		ctx := context.Background()

		_, err := m.CreateAutoScalingGroup(ctx, driver.AutoScalingGroupConfig{
			Name:            "update-up",
			MinSize:         1,
			MaxSize:         10,
			DesiredCapacity: 2,
			InstanceConfig:  defaultConfig(),
		})
		requireNoError(t, err)

		err = m.UpdateAutoScalingGroup(ctx, "update-up", 5, 1, 10)
		requireNoError(t, err)

		asg, err := m.GetAutoScalingGroup(ctx, "update-up")
		requireNoError(t, err)
		assertEqual(t, 5, asg.CurrentSize)
		assertEqual(t, 5, asg.DesiredCapacity)
		assertEqual(t, 5, len(asg.InstanceIDs))
	})

	t.Run("scale down", func(t *testing.T) {
		m := newTestMock()
		ctx := context.Background()

		_, err := m.CreateAutoScalingGroup(ctx, driver.AutoScalingGroupConfig{
			Name:            "update-down",
			MinSize:         1,
			MaxSize:         10,
			DesiredCapacity: 5,
			InstanceConfig:  defaultConfig(),
		})
		requireNoError(t, err)

		err = m.UpdateAutoScalingGroup(ctx, "update-down", 2, 1, 10)
		requireNoError(t, err)

		asg, err := m.GetAutoScalingGroup(ctx, "update-down")
		requireNoError(t, err)
		assertEqual(t, 2, asg.CurrentSize)
		assertEqual(t, 2, asg.DesiredCapacity)
		assertEqual(t, 2, len(asg.InstanceIDs))
	})

	t.Run("no change", func(t *testing.T) {
		m := newTestMock()
		ctx := context.Background()

		_, err := m.CreateAutoScalingGroup(ctx, driver.AutoScalingGroupConfig{
			Name:            "update-same",
			MinSize:         1,
			MaxSize:         10,
			DesiredCapacity: 3,
			InstanceConfig:  defaultConfig(),
		})
		requireNoError(t, err)

		err = m.UpdateAutoScalingGroup(ctx, "update-same", 3, 1, 10)
		requireNoError(t, err)

		asg, err := m.GetAutoScalingGroup(ctx, "update-same")
		requireNoError(t, err)
		assertEqual(t, 3, asg.CurrentSize)
	})

	t.Run("not found", func(t *testing.T) {
		m := newTestMock()
		ctx := context.Background()

		err := m.UpdateAutoScalingGroup(ctx, "missing", 2, 1, 5)
		assertError(t, err, true)
	})

	t.Run("invalid bounds", func(t *testing.T) {
		m := newTestMock()
		ctx := context.Background()

		_, err := m.CreateAutoScalingGroup(ctx, driver.AutoScalingGroupConfig{
			Name:            "update-bad",
			MinSize:         1,
			MaxSize:         10,
			DesiredCapacity: 2,
			InstanceConfig:  defaultConfig(),
		})
		requireNoError(t, err)

		// desired outside new bounds
		err = m.UpdateAutoScalingGroup(ctx, "update-bad", 20, 1, 10)
		assertError(t, err, true)
	})
}

func TestSetDesiredCapacity(t *testing.T) {
	t.Run("scale up", func(t *testing.T) {
		m := newTestMock()
		ctx := context.Background()

		_, err := m.CreateAutoScalingGroup(ctx, driver.AutoScalingGroupConfig{
			Name:            "setcap-up",
			MinSize:         1,
			MaxSize:         10,
			DesiredCapacity: 2,
			InstanceConfig:  defaultConfig(),
		})
		requireNoError(t, err)

		err = m.SetDesiredCapacity(ctx, "setcap-up", 5)
		requireNoError(t, err)

		asg, err := m.GetAutoScalingGroup(ctx, "setcap-up")
		requireNoError(t, err)
		assertEqual(t, 5, asg.CurrentSize)
		assertEqual(t, 5, asg.DesiredCapacity)
	})

	t.Run("scale down terminates newest", func(t *testing.T) {
		m := newTestMock()
		ctx := context.Background()

		created, err := m.CreateAutoScalingGroup(ctx, driver.AutoScalingGroupConfig{
			Name:            "setcap-down",
			MinSize:         1,
			MaxSize:         10,
			DesiredCapacity: 4,
			InstanceConfig:  defaultConfig(),
		})
		requireNoError(t, err)
		assertEqual(t, 4, len(created.InstanceIDs))

		// Keep the first two instance IDs - they should survive
		firstTwo := created.InstanceIDs[:2]

		err = m.SetDesiredCapacity(ctx, "setcap-down", 2)
		requireNoError(t, err)

		asg, err := m.GetAutoScalingGroup(ctx, "setcap-down")
		requireNoError(t, err)
		assertEqual(t, 2, asg.CurrentSize)
		assertEqual(t, 2, len(asg.InstanceIDs))
		// The oldest instances should remain
		assertEqual(t, firstTwo[0], asg.InstanceIDs[0])
		assertEqual(t, firstTwo[1], asg.InstanceIDs[1])
	})

	t.Run("not found", func(t *testing.T) {
		m := newTestMock()
		ctx := context.Background()

		err := m.SetDesiredCapacity(ctx, "missing", 3)
		assertError(t, err, true)
	})

	t.Run("desired below min", func(t *testing.T) {
		m := newTestMock()
		ctx := context.Background()

		_, err := m.CreateAutoScalingGroup(ctx, driver.AutoScalingGroupConfig{
			Name:            "setcap-low",
			MinSize:         2,
			MaxSize:         10,
			DesiredCapacity: 3,
			InstanceConfig:  defaultConfig(),
		})
		requireNoError(t, err)

		err = m.SetDesiredCapacity(ctx, "setcap-low", 1)
		assertError(t, err, true)
	})

	t.Run("desired above max", func(t *testing.T) {
		m := newTestMock()
		ctx := context.Background()

		_, err := m.CreateAutoScalingGroup(ctx, driver.AutoScalingGroupConfig{
			Name:            "setcap-high",
			MinSize:         1,
			MaxSize:         5,
			DesiredCapacity: 3,
			InstanceConfig:  defaultConfig(),
		})
		requireNoError(t, err)

		err = m.SetDesiredCapacity(ctx, "setcap-high", 10)
		assertError(t, err, true)
	})
}

// Scaling Policy Tests
func TestPutScalingPolicy(t *testing.T) {
	t.Run("create new policy", func(t *testing.T) {
		m := newTestMock()
		ctx := context.Background()

		_, err := m.CreateAutoScalingGroup(ctx, driver.AutoScalingGroupConfig{
			Name:            "policy-asg",
			MinSize:         1,
			MaxSize:         10,
			DesiredCapacity: 2,
			InstanceConfig:  defaultConfig(),
		})
		requireNoError(t, err)

		err = m.PutScalingPolicy(ctx, driver.ScalingPolicy{
			Name:              "scale-up",
			AutoScalingGroup:  "policy-asg",
			AdjustmentType:    "ChangeInCapacity",
			ScalingAdjustment: 2,
		})
		requireNoError(t, err)
	})

	t.Run("update existing policy", func(t *testing.T) {
		m := newTestMock()
		ctx := context.Background()

		_, err := m.CreateAutoScalingGroup(ctx, driver.AutoScalingGroupConfig{
			Name:            "policy-upd",
			MinSize:         1,
			MaxSize:         10,
			DesiredCapacity: 2,
			InstanceConfig:  defaultConfig(),
		})
		requireNoError(t, err)

		err = m.PutScalingPolicy(ctx, driver.ScalingPolicy{
			Name:              "my-policy",
			AutoScalingGroup:  "policy-upd",
			AdjustmentType:    "ChangeInCapacity",
			ScalingAdjustment: 1,
		})
		requireNoError(t, err)

		// Overwrite with new adjustment
		err = m.PutScalingPolicy(ctx, driver.ScalingPolicy{
			Name:              "my-policy",
			AutoScalingGroup:  "policy-upd",
			AdjustmentType:    "ExactCapacity",
			ScalingAdjustment: 5,
		})
		requireNoError(t, err)

		// Execute to verify it was updated
		err = m.ExecuteScalingPolicy(ctx, "policy-upd", "my-policy")
		requireNoError(t, err)

		asg, err := m.GetAutoScalingGroup(ctx, "policy-upd")
		requireNoError(t, err)
		assertEqual(t, 5, asg.DesiredCapacity)
	})

	t.Run("ASG not found", func(t *testing.T) {
		m := newTestMock()
		ctx := context.Background()

		err := m.PutScalingPolicy(ctx, driver.ScalingPolicy{
			Name:             "orphan",
			AutoScalingGroup: "nonexistent",
		})
		assertError(t, err, true)
	})
}

func TestDeleteScalingPolicy(t *testing.T) {
	t.Run("success", func(t *testing.T) {
		m := newTestMock()
		ctx := context.Background()

		_, err := m.CreateAutoScalingGroup(ctx, driver.AutoScalingGroupConfig{
			Name:            "delpol-asg",
			MinSize:         1,
			MaxSize:         10,
			DesiredCapacity: 2,
			InstanceConfig:  defaultConfig(),
		})
		requireNoError(t, err)

		err = m.PutScalingPolicy(ctx, driver.ScalingPolicy{
			Name:              "to-delete",
			AutoScalingGroup:  "delpol-asg",
			AdjustmentType:    "ChangeInCapacity",
			ScalingAdjustment: 1,
		})
		requireNoError(t, err)

		err = m.DeleteScalingPolicy(ctx, "delpol-asg", "to-delete")
		requireNoError(t, err)

		// Executing deleted policy should fail
		err = m.ExecuteScalingPolicy(ctx, "delpol-asg", "to-delete")
		assertError(t, err, true)
	})

	t.Run("policy not found", func(t *testing.T) {
		m := newTestMock()
		ctx := context.Background()

		_, err := m.CreateAutoScalingGroup(ctx, driver.AutoScalingGroupConfig{
			Name:            "delpol-asg2",
			MinSize:         1,
			MaxSize:         5,
			DesiredCapacity: 1,
			InstanceConfig:  defaultConfig(),
		})
		requireNoError(t, err)

		err = m.DeleteScalingPolicy(ctx, "delpol-asg2", "nonexistent")
		assertError(t, err, true)
	})

	t.Run("ASG not found", func(t *testing.T) {
		m := newTestMock()
		ctx := context.Background()

		err := m.DeleteScalingPolicy(ctx, "no-asg", "no-policy")
		assertError(t, err, true)
	})
}

func TestExecuteScalingPolicy(t *testing.T) {
	t.Run("ChangeInCapacity positive", func(t *testing.T) {
		m := newTestMock()
		ctx := context.Background()

		_, err := m.CreateAutoScalingGroup(ctx, driver.AutoScalingGroupConfig{
			Name:            "exec-change",
			MinSize:         1,
			MaxSize:         10,
			DesiredCapacity: 3,
			InstanceConfig:  defaultConfig(),
		})
		requireNoError(t, err)

		err = m.PutScalingPolicy(ctx, driver.ScalingPolicy{
			Name:              "add-two",
			AutoScalingGroup:  "exec-change",
			AdjustmentType:    "ChangeInCapacity",
			ScalingAdjustment: 2,
		})
		requireNoError(t, err)

		err = m.ExecuteScalingPolicy(ctx, "exec-change", "add-two")
		requireNoError(t, err)

		asg, err := m.GetAutoScalingGroup(ctx, "exec-change")
		requireNoError(t, err)
		assertEqual(t, 5, asg.DesiredCapacity)
	})

	t.Run("ChangeInCapacity negative (scale down)", func(t *testing.T) {
		m := newTestMock()
		ctx := context.Background()

		_, err := m.CreateAutoScalingGroup(ctx, driver.AutoScalingGroupConfig{
			Name:            "exec-neg",
			MinSize:         1,
			MaxSize:         10,
			DesiredCapacity: 5,
			InstanceConfig:  defaultConfig(),
		})
		requireNoError(t, err)

		err = m.PutScalingPolicy(ctx, driver.ScalingPolicy{
			Name:              "remove-two",
			AutoScalingGroup:  "exec-neg",
			AdjustmentType:    "ChangeInCapacity",
			ScalingAdjustment: -2,
		})
		requireNoError(t, err)

		err = m.ExecuteScalingPolicy(ctx, "exec-neg", "remove-two")
		requireNoError(t, err)

		asg, err := m.GetAutoScalingGroup(ctx, "exec-neg")
		requireNoError(t, err)
		assertEqual(t, 3, asg.DesiredCapacity)
	})

	t.Run("ExactCapacity", func(t *testing.T) {
		m := newTestMock()
		ctx := context.Background()

		_, err := m.CreateAutoScalingGroup(ctx, driver.AutoScalingGroupConfig{
			Name:            "exec-exact",
			MinSize:         1,
			MaxSize:         10,
			DesiredCapacity: 3,
			InstanceConfig:  defaultConfig(),
		})
		requireNoError(t, err)

		err = m.PutScalingPolicy(ctx, driver.ScalingPolicy{
			Name:              "set-seven",
			AutoScalingGroup:  "exec-exact",
			AdjustmentType:    "ExactCapacity",
			ScalingAdjustment: 7,
		})
		requireNoError(t, err)

		err = m.ExecuteScalingPolicy(ctx, "exec-exact", "set-seven")
		requireNoError(t, err)

		asg, err := m.GetAutoScalingGroup(ctx, "exec-exact")
		requireNoError(t, err)
		assertEqual(t, 7, asg.DesiredCapacity)
	})

	t.Run("PercentChangeInCapacity", func(t *testing.T) {
		m := newTestMock()
		ctx := context.Background()

		_, err := m.CreateAutoScalingGroup(ctx, driver.AutoScalingGroupConfig{
			Name:            "exec-pct",
			MinSize:         1,
			MaxSize:         20,
			DesiredCapacity: 10,
			InstanceConfig:  defaultConfig(),
		})
		requireNoError(t, err)

		err = m.PutScalingPolicy(ctx, driver.ScalingPolicy{
			Name:              "grow-50pct",
			AutoScalingGroup:  "exec-pct",
			AdjustmentType:    "PercentChangeInCapacity",
			ScalingAdjustment: 50,
		})
		requireNoError(t, err)

		err = m.ExecuteScalingPolicy(ctx, "exec-pct", "grow-50pct")
		requireNoError(t, err)

		asg, err := m.GetAutoScalingGroup(ctx, "exec-pct")
		requireNoError(t, err)
		// 10 + (10*50/100) = 15
		assertEqual(t, 15, asg.DesiredCapacity)
	})

	t.Run("clamped to max", func(t *testing.T) {
		m := newTestMock()
		ctx := context.Background()

		_, err := m.CreateAutoScalingGroup(ctx, driver.AutoScalingGroupConfig{
			Name:            "exec-clamp-max",
			MinSize:         1,
			MaxSize:         5,
			DesiredCapacity: 4,
			InstanceConfig:  defaultConfig(),
		})
		requireNoError(t, err)

		err = m.PutScalingPolicy(ctx, driver.ScalingPolicy{
			Name:              "add-ten",
			AutoScalingGroup:  "exec-clamp-max",
			AdjustmentType:    "ChangeInCapacity",
			ScalingAdjustment: 10,
		})
		requireNoError(t, err)

		err = m.ExecuteScalingPolicy(ctx, "exec-clamp-max", "add-ten")
		requireNoError(t, err)

		asg, err := m.GetAutoScalingGroup(ctx, "exec-clamp-max")
		requireNoError(t, err)
		assertEqual(t, 5, asg.DesiredCapacity)
	})

	t.Run("clamped to min", func(t *testing.T) {
		m := newTestMock()
		ctx := context.Background()

		_, err := m.CreateAutoScalingGroup(ctx, driver.AutoScalingGroupConfig{
			Name:            "exec-clamp-min",
			MinSize:         2,
			MaxSize:         10,
			DesiredCapacity: 3,
			InstanceConfig:  defaultConfig(),
		})
		requireNoError(t, err)

		err = m.PutScalingPolicy(ctx, driver.ScalingPolicy{
			Name:              "remove-ten",
			AutoScalingGroup:  "exec-clamp-min",
			AdjustmentType:    "ChangeInCapacity",
			ScalingAdjustment: -10,
		})
		requireNoError(t, err)

		err = m.ExecuteScalingPolicy(ctx, "exec-clamp-min", "remove-ten")
		requireNoError(t, err)

		asg, err := m.GetAutoScalingGroup(ctx, "exec-clamp-min")
		requireNoError(t, err)
		assertEqual(t, 2, asg.DesiredCapacity)
	})

	t.Run("ASG not found", func(t *testing.T) {
		m := newTestMock()
		ctx := context.Background()

		err := m.ExecuteScalingPolicy(ctx, "missing", "policy")
		assertError(t, err, true)
	})

	t.Run("policy not found", func(t *testing.T) {
		m := newTestMock()
		ctx := context.Background()

		_, err := m.CreateAutoScalingGroup(ctx, driver.AutoScalingGroupConfig{
			Name:            "exec-nopol",
			MinSize:         1,
			MaxSize:         5,
			DesiredCapacity: 1,
			InstanceConfig:  defaultConfig(),
		})
		requireNoError(t, err)

		err = m.ExecuteScalingPolicy(ctx, "exec-nopol", "missing")
		assertError(t, err, true)
	})
}

// Spot Instance Tests
func TestRequestSpotInstances(t *testing.T) {
	t.Run("single one-time", func(t *testing.T) {
		m := newTestMock()
		ctx := context.Background()

		reqs, err := m.RequestSpotInstances(ctx, driver.SpotRequestConfig{
			InstanceConfig: defaultConfig(),
			MaxPrice:       0.05,
			Count:          1,
			Type:           "one-time",
		})
		requireNoError(t, err)
		assertEqual(t, 1, len(reqs))
		assertEqual(t, "active", reqs[0].Status)
		assertEqual(t, "one-time", reqs[0].Type)
		assertNotEmpty(t, reqs[0].ID)
		assertNotEmpty(t, reqs[0].InstanceID)
		assertNotEmpty(t, reqs[0].CreatedAt)
		assertTrue(t, reqs[0].MaxPrice == 0.05, "max price should be 0.05")
	})

	t.Run("multiple persistent", func(t *testing.T) {
		m := newTestMock()
		ctx := context.Background()

		reqs, err := m.RequestSpotInstances(ctx, driver.SpotRequestConfig{
			InstanceConfig: defaultConfig(),
			MaxPrice:       0.10,
			Count:          3,
			Type:           "persistent",
		})
		requireNoError(t, err)
		assertEqual(t, 3, len(reqs))

		for _, req := range reqs {
			assertEqual(t, "active", req.Status)
			assertEqual(t, "persistent", req.Type)
			assertNotEmpty(t, req.InstanceID)
		}
	})

	t.Run("zero count", func(t *testing.T) {
		m := newTestMock()
		ctx := context.Background()

		_, err := m.RequestSpotInstances(ctx, driver.SpotRequestConfig{
			InstanceConfig: defaultConfig(),
			MaxPrice:       0.05,
			Count:          0,
		})
		assertError(t, err, true)
	})

	t.Run("negative count", func(t *testing.T) {
		m := newTestMock()
		ctx := context.Background()

		_, err := m.RequestSpotInstances(ctx, driver.SpotRequestConfig{
			InstanceConfig: defaultConfig(),
			MaxPrice:       0.05,
			Count:          -1,
		})
		assertError(t, err, true)
	})

	t.Run("count exceeds maximum", func(t *testing.T) {
		m := newTestMock()
		ctx := context.Background()

		_, err := m.RequestSpotInstances(ctx, driver.SpotRequestConfig{
			InstanceConfig: defaultConfig(),
			MaxPrice:       0.05,
			Count:          maxSpotInstances + 1,
		})
		assertError(t, err, true)
	})

	t.Run("zero max price", func(t *testing.T) {
		m := newTestMock()
		ctx := context.Background()

		_, err := m.RequestSpotInstances(ctx, driver.SpotRequestConfig{
			InstanceConfig: defaultConfig(),
			MaxPrice:       0,
			Count:          1,
		})
		assertError(t, err, true)
	})

	t.Run("negative max price", func(t *testing.T) {
		m := newTestMock()
		ctx := context.Background()

		_, err := m.RequestSpotInstances(ctx, driver.SpotRequestConfig{
			InstanceConfig: defaultConfig(),
			MaxPrice:       -1.0,
			Count:          1,
		})
		assertError(t, err, true)
	})
}

func TestCancelSpotRequests(t *testing.T) {
	t.Run("one-time terminates instance", func(t *testing.T) {
		m := newTestMock()
		ctx := context.Background()

		reqs, err := m.RequestSpotInstances(ctx, driver.SpotRequestConfig{
			InstanceConfig: defaultConfig(),
			MaxPrice:       0.05,
			Count:          1,
			Type:           "one-time",
		})
		requireNoError(t, err)

		instanceID := reqs[0].InstanceID

		err = m.CancelSpotRequests(ctx, []string{reqs[0].ID})
		requireNoError(t, err)

		// Verify spot request is canceled
		desc, err := m.DescribeSpotRequests(ctx, []string{reqs[0].ID})
		requireNoError(t, err)
		assertEqual(t, "canceled", desc[0].Status)

		// Verify instance is terminated
		instances, err := m.DescribeInstances(ctx, []string{instanceID}, nil)
		requireNoError(t, err)
		assertEqual(t, 1, len(instances))
		assertEqual(t, "terminated", instances[0].State)
	})

	t.Run("persistent does not terminate instance", func(t *testing.T) {
		m := newTestMock()
		ctx := context.Background()

		reqs, err := m.RequestSpotInstances(ctx, driver.SpotRequestConfig{
			InstanceConfig: defaultConfig(),
			MaxPrice:       0.05,
			Count:          1,
			Type:           "persistent",
		})
		requireNoError(t, err)

		instanceID := reqs[0].InstanceID

		err = m.CancelSpotRequests(ctx, []string{reqs[0].ID})
		requireNoError(t, err)

		// Verify spot request is canceled
		desc, err := m.DescribeSpotRequests(ctx, []string{reqs[0].ID})
		requireNoError(t, err)
		assertEqual(t, "canceled", desc[0].Status)

		// Verify instance is still running
		instances, err := m.DescribeInstances(ctx, []string{instanceID}, nil)
		requireNoError(t, err)
		assertEqual(t, 1, len(instances))
		assertEqual(t, "running", instances[0].State)
	})

	t.Run("not found", func(t *testing.T) {
		m := newTestMock()
		ctx := context.Background()

		err := m.CancelSpotRequests(ctx, []string{"sir-nonexistent"})
		assertError(t, err, true)
	})
}

func TestDescribeSpotRequests(t *testing.T) {
	t.Run("all requests (empty filter)", func(t *testing.T) {
		m := newTestMock()
		ctx := context.Background()

		_, err := m.RequestSpotInstances(ctx, driver.SpotRequestConfig{
			InstanceConfig: defaultConfig(),
			MaxPrice:       0.05,
			Count:          2,
			Type:           "one-time",
		})
		requireNoError(t, err)

		_, err = m.RequestSpotInstances(ctx, driver.SpotRequestConfig{
			InstanceConfig: defaultConfig(),
			MaxPrice:       0.10,
			Count:          1,
			Type:           "persistent",
		})
		requireNoError(t, err)

		all, err := m.DescribeSpotRequests(ctx, nil)
		requireNoError(t, err)
		assertEqual(t, 3, len(all))
	})

	t.Run("empty IDs returns all", func(t *testing.T) {
		m := newTestMock()
		ctx := context.Background()

		all, err := m.DescribeSpotRequests(ctx, []string{})
		requireNoError(t, err)
		assertEqual(t, 0, len(all))
	})

	t.Run("filter by specific IDs", func(t *testing.T) {
		m := newTestMock()
		ctx := context.Background()

		reqs, err := m.RequestSpotInstances(ctx, driver.SpotRequestConfig{
			InstanceConfig: defaultConfig(),
			MaxPrice:       0.05,
			Count:          3,
			Type:           "one-time",
		})
		requireNoError(t, err)

		filtered, err := m.DescribeSpotRequests(ctx, []string{reqs[0].ID, reqs[2].ID})
		requireNoError(t, err)
		assertEqual(t, 2, len(filtered))
	})

	t.Run("ID not found", func(t *testing.T) {
		m := newTestMock()
		ctx := context.Background()

		_, err := m.DescribeSpotRequests(ctx, []string{"sir-nonexistent"})
		assertError(t, err, true)
	})
}

// Launch Template Tests
func TestCreateLaunchTemplate(t *testing.T) {
	t.Run("success", func(t *testing.T) {
		m := newTestMock()
		ctx := context.Background()

		tmpl, err := m.CreateLaunchTemplate(ctx, driver.LaunchTemplateConfig{
			Name:           "my-template",
			InstanceConfig: defaultConfig(),
		})
		requireNoError(t, err)
		assertEqual(t, "my-template", tmpl.Name)
		assertNotEmpty(t, tmpl.ID)
		assertNotEmpty(t, tmpl.CreatedAt)
		assertTrue(t, tmpl.Version > 0, "version should be positive")
		assertEqual(t, "ami-12345", tmpl.InstanceConfig.ImageID)
	})

	t.Run("empty name", func(t *testing.T) {
		m := newTestMock()
		ctx := context.Background()

		_, err := m.CreateLaunchTemplate(ctx, driver.LaunchTemplateConfig{
			InstanceConfig: defaultConfig(),
		})
		assertError(t, err, true)
	})

	t.Run("duplicate name", func(t *testing.T) {
		m := newTestMock()
		ctx := context.Background()

		_, err := m.CreateLaunchTemplate(ctx, driver.LaunchTemplateConfig{
			Name:           "dup-tmpl",
			InstanceConfig: defaultConfig(),
		})
		requireNoError(t, err)

		_, err = m.CreateLaunchTemplate(ctx, driver.LaunchTemplateConfig{
			Name:           "dup-tmpl",
			InstanceConfig: defaultConfig(),
		})
		assertError(t, err, true)
	})

	t.Run("each template starts at version 1", func(t *testing.T) {
		m := newTestMock()
		ctx := context.Background()

		tmpl1, err := m.CreateLaunchTemplate(ctx, driver.LaunchTemplateConfig{
			Name:           "tmpl-v1",
			InstanceConfig: defaultConfig(),
		})
		requireNoError(t, err)

		tmpl2, err := m.CreateLaunchTemplate(ctx, driver.LaunchTemplateConfig{
			Name:           "tmpl-v2",
			InstanceConfig: defaultConfig(),
		})
		requireNoError(t, err)

		// Real AWS numbers versions per-template: every template's first version
		// is 1 (the old package-global counter bled numbers across templates).
		assertEqual(t, 1, tmpl1.Version)
		assertEqual(t, 1, tmpl2.Version)
		assertEqual(t, 1, tmpl1.DefaultVersion)
		assertEqual(t, 1, tmpl1.LatestVersion)
	})
}

func TestDeleteLaunchTemplate(t *testing.T) {
	t.Run("success", func(t *testing.T) {
		m := newTestMock()
		ctx := context.Background()

		_, err := m.CreateLaunchTemplate(ctx, driver.LaunchTemplateConfig{
			Name:           "del-tmpl",
			InstanceConfig: defaultConfig(),
		})
		requireNoError(t, err)

		err = m.DeleteLaunchTemplate(ctx, "del-tmpl")
		requireNoError(t, err)

		// Should be gone
		_, err = m.GetLaunchTemplate(ctx, "del-tmpl")
		assertError(t, err, true)
	})

	t.Run("not found", func(t *testing.T) {
		m := newTestMock()
		ctx := context.Background()

		err := m.DeleteLaunchTemplate(ctx, "nonexistent")
		assertError(t, err, true)
	})
}

func TestGetLaunchTemplate(t *testing.T) {
	t.Run("success", func(t *testing.T) {
		m := newTestMock()
		ctx := context.Background()

		created, err := m.CreateLaunchTemplate(ctx, driver.LaunchTemplateConfig{
			Name:           "get-tmpl",
			InstanceConfig: defaultConfig(),
		})
		requireNoError(t, err)

		fetched, err := m.GetLaunchTemplate(ctx, "get-tmpl")
		requireNoError(t, err)
		assertEqual(t, created.ID, fetched.ID)
		assertEqual(t, created.Name, fetched.Name)
		assertEqual(t, created.Version, fetched.Version)
	})

	t.Run("not found", func(t *testing.T) {
		m := newTestMock()
		ctx := context.Background()

		_, err := m.GetLaunchTemplate(ctx, "missing")
		assertError(t, err, true)
	})
}

func TestListLaunchTemplates(t *testing.T) {
	t.Run("empty", func(t *testing.T) {
		m := newTestMock()
		ctx := context.Background()

		templates, err := m.ListLaunchTemplates(ctx)
		requireNoError(t, err)
		assertEqual(t, 0, len(templates))
	})

	t.Run("multiple", func(t *testing.T) {
		m := newTestMock()
		ctx := context.Background()

		for _, name := range []string{"tmpl-a", "tmpl-b", "tmpl-c"} {
			_, err := m.CreateLaunchTemplate(ctx, driver.LaunchTemplateConfig{
				Name:           name,
				InstanceConfig: defaultConfig(),
			})
			requireNoError(t, err)
		}

		templates, err := m.ListLaunchTemplates(ctx)
		requireNoError(t, err)
		assertEqual(t, 3, len(templates))
	})
}

func TestSetInstanceVPC(t *testing.T) {
	m := newTestMock()
	ctx := context.Background()

	t.Run("success", func(t *testing.T) {
		instances, err := m.RunInstances(ctx, defaultConfig(), 1)
		requireNoError(t, err)

		err = m.SetInstanceVPC(instances[0].ID, "vpc-123")
		requireNoError(t, err)

		desc, err := m.DescribeInstances(ctx, []string{instances[0].ID}, nil)
		requireNoError(t, err)
		assertEqual(t, 1, len(desc))
		assertEqual(t, "vpc-123", desc[0].VPCID)
	})

	t.Run("instance not found", func(t *testing.T) {
		err := m.SetInstanceVPC("i-nonexistent", "vpc-123")
		assertError(t, err, true)
	})
}

// hasInstanceID reports whether the described set contains the given id.
func hasInstanceID(insts []driver.Instance, id string) bool {
	for i := range insts {
		if insts[i].ID == id {
			return true
		}
	}

	return false
}

func TestManagedResourceVisibility(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()

	// One managed instance (carrying the system launch tag) and one ordinary
	// instance.
	managed, err := m.RunInstances(ctx, driver.InstanceConfig{
		ImageID:      "ami-managed",
		InstanceType: "t2.micro",
		Managed:      true,
		Principal:    "eks.amazonaws.com",
		Tags:         map[string]string{"aws:ec2:managed-launch": "eks"},
	}, 1)
	if err != nil {
		t.Fatalf("run managed: %v", err)
	}

	plain, err := m.RunInstances(ctx, defaultConfig(), 1)
	if err != nil {
		t.Fatalf("run plain: %v", err)
	}

	managedID := managed[0].ID
	plainID := plain[0].ID

	// Default visibility is "visible": both instances are returned, and the
	// managed one carries Operator metadata plus the system tag.
	all, err := m.DescribeInstances(ctx, nil, nil)
	if err != nil {
		t.Fatalf("describe: %v", err)
	}

	if !hasInstanceID(all, managedID) || !hasInstanceID(all, plainID) {
		t.Fatalf("visible: expected both instances, got %d", len(all))
	}

	for i := range all {
		if all[i].ID != managedID {
			continue
		}

		if all[i].Operator == nil || !all[i].Operator.Managed {
			t.Fatalf("managed instance missing Operator.Managed")
		}

		if all[i].Operator.Principal != "eks.amazonaws.com" {
			t.Fatalf("principal = %q", all[i].Operator.Principal)
		}

		if all[i].Tags["aws:ec2:managed-launch"] != "eks" {
			t.Fatalf("system tag missing")
		}
	}

	// Hide managed resources. Without the opt-in flag the managed instance is
	// gone from list results but the ordinary one remains.
	if err = m.SetManagedResourceVisibility("hidden"); err != nil {
		t.Fatalf("set visibility hidden: %v", err)
	}

	hidden, err := m.DescribeInstances(ctx, nil, nil)
	if err != nil {
		t.Fatalf("describe hidden: %v", err)
	}

	if hasInstanceID(hidden, managedID) {
		t.Fatalf("hidden: managed instance should be absent")
	}

	if !hasInstanceID(hidden, plainID) {
		t.Fatalf("hidden: plain instance should be present")
	}

	// Opt in reveals the managed instance, and HiddenByDefault is reported.
	revealed, err := m.DescribeInstances(ctx, nil, nil,
		driver.DescribeInstancesOptions{IncludeManagedResources: true})
	if err != nil {
		t.Fatalf("describe revealed: %v", err)
	}

	if !hasInstanceID(revealed, managedID) {
		t.Fatalf("revealed: managed instance should be present")
	}

	for i := range revealed {
		if revealed[i].ID == managedID && !revealed[i].Operator.HiddenByDefault {
			t.Fatalf("revealed: HiddenByDefault should be true when hidden")
		}
	}

	// Explicit-InstanceIds path: naming a hidden managed instance without the
	// flag returns InvalidInstanceID.NotFound (NotFound), matching real EC2,
	// rather than silently dropping it to an empty result.
	byID, err := m.DescribeInstances(ctx, []string{managedID}, nil)
	if !cerrors.IsNotFound(err) {
		t.Fatalf("explicit-id hidden managed: want NotFound, got err=%v result=%v", err, byID)
	}

	if hasInstanceID(byID, managedID) {
		t.Fatalf("explicit-id: managed instance should not be returned")
	}

	// ...but is returned by explicit id when the flag is set.
	byIDOpt, err := m.DescribeInstances(ctx, []string{managedID}, nil,
		driver.DescribeInstancesOptions{IncludeManagedResources: true})
	if err != nil {
		t.Fatalf("describe by id opt: %v", err)
	}

	if !hasInstanceID(byIDOpt, managedID) {
		t.Fatalf("explicit-id opt: managed instance should be present")
	}

	// Back to visible: managed instance returns without any opt-in.
	if err = m.SetManagedResourceVisibility("visible"); err != nil {
		t.Fatalf("set visibility visible: %v", err)
	}

	visibleAgain, err := m.DescribeInstances(ctx, nil, nil)
	if err != nil {
		t.Fatalf("describe visible again: %v", err)
	}

	if !hasInstanceID(visibleAgain, managedID) {
		t.Fatalf("visible again: managed instance should be present")
	}
}

func TestSetManagedResourceVisibilityInvalid(t *testing.T) {
	m := newTestMock()

	// Valid values are accepted.
	if err := m.SetManagedResourceVisibility("hidden"); err != nil {
		t.Fatalf("hidden should be accepted: %v", err)
	}

	if err := m.SetManagedResourceVisibility("visible"); err != nil {
		t.Fatalf("visible should be accepted: %v", err)
	}

	// A typo must be rejected rather than silently treated as "visible".
	for _, bad := range []string{"hiden", "Hidden", "", "true", "invisible"} {
		err := m.SetManagedResourceVisibility(bad)
		if !cerrors.IsInvalidArgument(err) {
			t.Fatalf("SetManagedResourceVisibility(%q): want InvalidArgument, got %v", bad, err)
		}
	}

	// The last (rejected) call must not have mutated the setting away from the
	// last valid value ("visible").
	insts, err := m.RunInstances(context.Background(), driver.InstanceConfig{
		ImageID: "ami-x", InstanceType: "t2.micro", Managed: true, Principal: "eks.amazonaws.com",
	}, 1)
	if err != nil {
		t.Fatalf("run: %v", err)
	}

	got, err := m.DescribeInstances(context.Background(), nil, nil)
	if err != nil {
		t.Fatalf("describe: %v", err)
	}

	if !hasInstanceID(got, insts[0].ID) {
		t.Fatalf("rejected value must not have changed visibility to hidden")
	}
}

// TestManagedResourceVisibilityRace toggles the account visibility setting
// concurrently with DescribeInstances (including the managed-hiding path) to
// prove the scalar visibility state is race-free under `go test -race`. The
// instance set is seeded up front and never mutated during the run, so this
// isolates the visibility scalar (the subject of the lock fix).
func TestManagedResourceVisibilityRace(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()

	if _, err := m.RunInstances(ctx, defaultConfig(), 2); err != nil {
		t.Fatalf("run plain: %v", err)
	}

	managed, err := m.RunInstances(ctx, driver.InstanceConfig{
		ImageID: "ami-managed", InstanceType: "t2.micro", Managed: true, Principal: "eks.amazonaws.com",
	}, 1)
	if err != nil {
		t.Fatalf("run managed: %v", err)
	}

	managedID := managed[0].ID

	const (
		iterations = 300
		readers    = 4
	)

	var wg sync.WaitGroup

	wg.Add(1)

	go func() {
		defer wg.Done()

		for i := 0; i < iterations; i++ {
			vis := "visible"
			if i%2 == 0 {
				vis = "hidden"
			}

			_ = m.SetManagedResourceVisibility(vis)
		}
	}()

	for r := 0; r < readers; r++ {
		wg.Add(1)

		go func() {
			defer wg.Done()

			for i := 0; i < iterations; i++ {
				// List path (may hide the managed instance depending on the
				// concurrent toggle) and an explicit-ID + opt-in path.
				_, _ = m.DescribeInstances(ctx, nil, nil)
				_, _ = m.DescribeInstances(ctx, []string{managedID}, nil,
					driver.DescribeInstancesOptions{IncludeManagedResources: true})
			}
		}()
	}

	wg.Wait()
}

// captureMonitoring is a minimal Monitoring backend that records the metric
// datums passed to PutMetricData so tests can assert which instances emit
// metrics. All other methods are inert stubs.
type captureMonitoring struct {
	mu   sync.Mutex
	data []mondriver.MetricDatum
}

func (c *captureMonitoring) PutMetricData(_ context.Context, data []mondriver.MetricDatum) error {
	c.mu.Lock()
	defer c.mu.Unlock()

	c.data = append(c.data, data...)

	return nil
}

func (c *captureMonitoring) instanceIDs() map[string]bool {
	c.mu.Lock()
	defer c.mu.Unlock()

	out := make(map[string]bool)

	for i := range c.data {
		if id := c.data[i].Dimensions["InstanceId"]; id != "" {
			out[id] = true
		}
	}

	return out
}

func (c *captureMonitoring) GetMetricData(context.Context, mondriver.GetMetricInput) (*mondriver.MetricDataResult, error) {
	return &mondriver.MetricDataResult{}, nil
}
func (c *captureMonitoring) ListMetrics(context.Context, string) ([]string, error)    { return nil, nil }
func (c *captureMonitoring) CreateAlarm(context.Context, mondriver.AlarmConfig) error { return nil }
func (c *captureMonitoring) DeleteAlarm(context.Context, string) error                { return nil }
func (c *captureMonitoring) DescribeAlarms(context.Context, []string) ([]mondriver.AlarmInfo, error) {
	return nil, nil
}
func (c *captureMonitoring) SetAlarmState(context.Context, string, string, string) error { return nil }
func (c *captureMonitoring) CreateNotificationChannel(
	context.Context, mondriver.NotificationChannelConfig,
) (*mondriver.NotificationChannelInfo, error) {
	return nil, nil
}
func (c *captureMonitoring) DeleteNotificationChannel(context.Context, string) error { return nil }
func (c *captureMonitoring) GetNotificationChannel(
	context.Context, string,
) (*mondriver.NotificationChannelInfo, error) {
	return nil, nil
}
func (c *captureMonitoring) ListNotificationChannels(
	context.Context,
) ([]mondriver.NotificationChannelInfo, error) {
	return nil, nil
}
func (c *captureMonitoring) GetAlarmHistory(
	context.Context, string, int,
) ([]mondriver.AlarmHistoryEntry, error) {
	return nil, nil
}

// TestManagedInstanceMetricsSuppressed verifies a managed (service-owned)
// instance never emits instance-dimensioned CloudWatch metrics, so it can't
// leak via metrics while being hidden from Describe. A plain instance still
// emits metrics.
func TestManagedInstanceMetricsSuppressed(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()

	mon := &captureMonitoring{}
	m.SetMonitoring(mon)

	managed, err := m.RunInstances(ctx, driver.InstanceConfig{
		ImageID: "ami-managed", InstanceType: "t2.micro", Managed: true, Principal: "eks.amazonaws.com",
	}, 1)
	if err != nil {
		t.Fatalf("run managed: %v", err)
	}

	managedID := managed[0].ID

	plain, err := m.RunInstances(ctx, defaultConfig(), 1)
	if err != nil {
		t.Fatalf("run plain: %v", err)
	}

	plainID := plain[0].ID

	// Drive lifecycle metrics too: stop both.
	if err := m.StopInstances(ctx, []string{managedID, plainID}); err != nil {
		t.Fatalf("stop: %v", err)
	}

	ids := mon.instanceIDs()
	if ids[managedID] {
		t.Fatalf("managed instance %q must not emit instance-dimensioned metrics", managedID)
	}

	if !ids[plainID] {
		t.Fatalf("plain instance %q should still emit metrics", plainID)
	}
}
