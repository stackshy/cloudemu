package emr_test

import (
	"sync"
	"testing"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
	"github.com/stackshy/cloudemu/v2/providers/aws/emr"
	"github.com/stackshy/cloudemu/v2/services/emr/driver"
)

// listedState reads a cluster's state without DescribeCluster.
func listedState(t *testing.T, m *emr.Mock, id string) string {
	t.Helper()

	for _, c := range must(m.ListClusters(t.Context(), driver.ClusterFilter{})) {
		if c.ID == id {
			return c.State
		}
	}

	t.Fatalf("cluster %s not listed", id)

	return ""
}

func wantListed(t *testing.T, m *emr.Mock, id, want string) {
	t.Helper()

	if got := listedState(t, m, id); got != want {
		t.Errorf("listed state = %s, want %s", got, want)
	}
}

// Listing clusters or steps does not bring the end closer: another client may
// still be about to wait for the cluster. Without a describe it ends after a
// minute.
func TestTransientClusterNobodyDescribes(t *testing.T) {
	m, clock := newMock(t, false)
	c := launch(t, m, false, steps("a")...)

	for range 59 {
		clock.Advance(time.Second)
		wantListed(t, m, c.ID, "RUNNING")

		if got := stepStates(t, m, c.ID); got[0] != "COMPLETED" {
			t.Fatalf("step = %s", got[0])
		}
	}

	clock.Advance(time.Second)

	if !m.Tick(t.Context(), clock.Now()) {
		t.Error("Tick reported no change")
	}

	wantListed(t, m, c.ID, "TERMINATED")
}

// Only the first describe counts, so polling cannot keep a cluster alive, and a
// late first describe still leaves time for the next one.
func TestTransientClusterDescribeSetsTheEnd(t *testing.T) {
	m, clock := newMock(t, false)
	c := launch(t, m, false, steps("a")...)

	clock.Advance(59 * time.Second)

	for range 10 {
		if got := describe(t, m, c.ID).State; got != "RUNNING" {
			t.Fatalf("state = %s, want RUNNING", got)
		}

		clock.Advance(time.Second)
	}

	got := describe(t, m, c.ID)
	if want := testStart.Add(69 * time.Second); got.State != "TERMINATED" || !got.End.Equal(want) {
		t.Errorf("state %s end %v, want TERMINATED at %v", got.State, got.End, want)
	}
}

func TestTransientClusterAcceptsWorkBeforeItEnds(t *testing.T) {
	m, clock := newMock(t, true)
	c := launch(t, m, false, steps("a")...)

	clock.Advance(7 * time.Second) // the step is done
	wantStates(t, m, c.ID, "RUNNING", "COMPLETED")
	clock.Advance(8 * time.Second)

	if _, err := m.AddJobFlowSteps(t.Context(), c.ID, steps("b")); err != nil {
		t.Fatal(err)
	}

	clock.Advance(4 * time.Second) // past the first end time, "b" still runs
	wantStates(t, m, c.ID, "RUNNING", "COMPLETED", "RUNNING")
	clock.Advance(time.Second)
	wantStates(t, m, c.ID, "TERMINATING", "COMPLETED", "COMPLETED")
}

func TestTransientClusterKeptAliveBeforeItEnds(t *testing.T) {
	m, clock := newMock(t, false)
	c := launch(t, m, false, steps("a")...)

	if err := m.SetKeepJobFlowAliveWhenNoSteps(t.Context(), []string{c.ID}, true); err != nil {
		t.Fatal(err)
	}

	wantListed(t, m, c.ID, "WAITING")
	clock.Advance(time.Hour)
	wantListed(t, m, c.ID, "WAITING")
}

func TestTransientClusterTerminatedByUserBeforeItEnds(t *testing.T) {
	m, _ := newMock(t, false)
	c := launch(t, m, false, steps("a")...)

	if err := m.TerminateJobFlows(t.Context(), []string{c.ID}); err != nil {
		t.Fatal(err)
	}

	if got := describe(t, m, c.ID); got.State != "TERMINATED" || got.StateChangeCode != "USER_REQUEST" {
		t.Errorf("%s %s", got.State, got.StateChangeCode)
	}
}

// A snapshot taken while the cluster waits for its end keeps the end time,
// whether or not the cluster was described before.
func TestTransientClusterSnapshotBeforeItEnds(t *testing.T) {
	for name, tc := range map[string]struct {
		described bool
		left      time.Duration
	}{"described": {true, 10 * time.Second}, "not described": {false, time.Minute}} {
		t.Run(name, func(t *testing.T) {
			src, clock := newMock(t, false)
			c := launch(t, src, false, steps("a")...)

			if tc.described {
				describe(t, src, c.ID)
			}

			raw, err := snapshottest.Take(t.Context(), src, snapshot.Options{})
			if err != nil {
				t.Fatal(err)
			}

			dst := emr.New(&config.Options{Clock: clock})
			if err := dst.Restore(t.Context(), raw); err != nil {
				t.Fatal(err)
			}

			clock.Advance(tc.left - time.Second)
			wantListed(t, dst, c.ID, "RUNNING")
			clock.Advance(time.Second)
			wantListed(t, dst, c.ID, "TERMINATED")
		})
	}
}

func TestTransientClusterConcurrentReaders(t *testing.T) {
	m, clock := newMock(t, false)
	c := launch(t, m, false, steps("a")...)

	var wg sync.WaitGroup

	for range 8 {
		wg.Add(1)

		go func() {
			defer wg.Done()

			for range 20 {
				_, _ = m.DescribeCluster(t.Context(), c.ID)
				m.ListClusters(t.Context(), driver.ClusterFilter{})
				m.Tick(t.Context(), clock.Now())
				_, _ = snapshottest.Take(t.Context(), m, snapshot.Options{})
			}
		}()
	}

	wg.Wait()
	wantListed(t, m, c.ID, "RUNNING")
	clock.Advance(10 * time.Second)
	wantListed(t, m, c.ID, "TERMINATED")
}
