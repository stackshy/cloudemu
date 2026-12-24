package backup

import (
	"slices"
	"sort"
	"time"

	"github.com/stackshy/cloudemu/v2/services/backup/driver"
)

const (
	// filterAny is the wildcard of the AccountId and MessageCategory filters.
	filterAny = "*"
	// categorySuccess is the message category of a completed job.
	categorySuccess = "SUCCESS"
	// statePartial is a valid filter, but no emulated job ends in it.
	statePartial = "PARTIAL"
	// jobHistory is how far back ListBackupJobs reaches.
	jobHistory = 30 * hoursPerDay * time.Hour
)

// Job states each list accepts as a filter.
func backupJobStates() []string {
	return []string{
		driver.StateCreated, driver.StatePending, driver.StateRunning, "ABORTING", driver.StateAborted,
		driver.StateCompleted, driver.StateFailed, "EXPIRED", statePartial,
	}
}

func copyJobStates() []string {
	return []string{driver.StateCreated, driver.StateRunning, driver.StateCompleted, driver.StateFailed, statePartial}
}

func restoreJobStates() []string {
	return []string{
		driver.StatePending, driver.StateRunning, driver.StateCompleted, driver.StateAborted, driver.StateFailed,
	}
}

// jobFacts are the members of a job the list filters look at.
type jobFacts struct {
	state, resourceArn, resourceType string
	created                          time.Time
	completed                        *time.Time
}

func validateFilter(f *driver.JobFilter, states []string) error {
	if f.State != "" && !slices.Contains(states, f.State) {
		return invalidParam("Invalid job state: %s", f.State)
	}

	return nil
}

func inRange(t, after, before time.Time) bool {
	return (after.IsZero() || t.After(after)) && (before.IsZero() || t.Before(before))
}

func matches(want, got string) bool { return want == "" || want == got }

// matchJob applies the filters every job list shares. No job the emulator runs
// has a parent job or belongs to a restore testing plan.
func (m *Mock) matchJob(f *driver.JobFilter, j *jobFacts) bool {
	if f.ParentJobID != "" || f.RestoreTestingPlanArn != "" {
		return false
	}

	if f.AccountID != filterAny && !matches(f.AccountID, m.opts.AccountID) {
		return false
	}

	return matchCategory(f.MessageCategory, j.state) && matches(f.State, j.state) && matches(f.ResourceArn, j.resourceArn) &&
		matches(f.ResourceType, j.resourceType) && inRange(j.created, f.CreatedAfter, f.CreatedBefore) &&
		matchCompletion(f, j.completed)
}

// matchCategory applies the MessageCategory filter. The emulator only knows the
// category of a completed job.
func matchCategory(want, state string) bool {
	return want == "" || want == filterAny || (want == categorySuccess && state == driver.StateCompleted)
}

func matchCompletion(f *driver.JobFilter, completed *time.Time) bool {
	if f.CompleteAfter.IsZero() && f.CompleteBefore.IsZero() {
		return true
	}

	return completed != nil && inRange(*completed, f.CompleteAfter, f.CompleteBefore)
}

// newestFirst orders items by creation time, newest first, breaking ties by key
// so pages are stable.
func newestFirst[T any](items []T, key func(T) (time.Time, string)) {
	sort.Slice(items, func(i, j int) bool {
		ti, ki := key(items[i])
		tj, kj := key(items[j])

		if !ti.Equal(tj) {
			return ti.After(tj)
		}

		return ki < kj
	})
}
