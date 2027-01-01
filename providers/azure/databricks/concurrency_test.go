package databricks

import (
	"context"
	"fmt"
	"strconv"
	"sync"
	"testing"

	"github.com/stackshy/cloudemu/v2/services/databricks/driver"
)

const (
	editRounds  = 20
	editWriters = 16
)

// inParallel runs fn once for each of n writers and lets them all start
// together.
func inParallel(n int, fn func(i int)) {
	start := make(chan struct{})

	var wg sync.WaitGroup

	for i := range n {
		wg.Go(func() {
			<-start
			fn(i)
		})
	}

	close(start)
	wg.Wait()
}

func TestConcurrentLibraryInstalls(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()

	for range editRounds {
		c, err := m.CreateCluster(ctx, "", driver.ClusterConfig{SparkVersion: "13.3", NodeTypeID: "nt"})
		requireNoError(t, err)

		inParallel(editWriters, func(i int) {
			lib := driver.LibrarySpec{PypiPackage: fmt.Sprintf("pkg-%d", i)}
			if err := m.InstallLibraries(ctx, "", c.ID, []driver.LibrarySpec{lib}); err != nil {
				t.Errorf("install %d: %v", i, err)
			}
		})

		got, err := m.ClusterLibraryStatuses(ctx, "", c.ID)
		requireNoError(t, err)
		assertEqual(t, editWriters, len(got))
	}
}

func TestConcurrentPermissionUpdates(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()

	for round := range editRounds {
		id := strconv.Itoa(round)

		inParallel(editWriters, func(i int) {
			acl := []driver.AccessControl{{UserName: fmt.Sprintf("user-%d", i), PermissionLevel: "CAN_VIEW"}}
			if _, err := m.UpdatePermissions(ctx, "", "jobs", id, acl); err != nil {
				t.Errorf("update %d: %v", i, err)
			}
		})

		got, err := m.GetPermissions(ctx, "", "jobs", id)
		requireNoError(t, err)
		assertEqual(t, editWriters, len(got.AccessControlList))
	}
}

// TestConcurrentJobUpdates has one writer for the name of a job and one for its
// settings: each must read back what it wrote last.
func TestConcurrentJobUpdates(t *testing.T) {
	const writes = 5000

	ctx := context.Background()
	m := newTestMock()

	id, err := m.CreateJob(ctx, "", driver.JobConfig{Name: "0", SettingsJSON: []byte("0")})
	requireNoError(t, err)

	config := func(i int, v string) driver.JobConfig {
		if i == 0 {
			return driver.JobConfig{Name: v}
		}

		return driver.JobConfig{SettingsJSON: []byte(v)}
	}

	inParallel(2, func(i int) {
		for n := range writes {
			want := strconv.Itoa(n)
			if err := m.UpdateJob(ctx, "", id, config(i, want)); err != nil {
				t.Errorf("update: %v", err)
				return
			}

			job, err := m.GetJob(ctx, "", id)
			if err != nil {
				t.Errorf("get: %v", err)
				return
			}

			if got := []string{job.Name, string(job.SettingsJSON)}[i]; got != want {
				t.Errorf("writer %d wrote %s and read %s", i, want, got)
				return
			}
		}
	})
}
