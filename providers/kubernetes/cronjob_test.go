package kubernetes

import (
	"testing"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/types"

	"github.com/stackshy/cloudemu/v2/config"
)

// cronBase is an off-boundary reference time (00:00:30) so a freshly created
// CronJob is never immediately "due" at its own creation timestamp.
func cronBase() time.Time {
	return time.Date(2026, time.January, 1, 0, 0, 30, 0, time.UTC)
}

// newCronFixture returns a cluster whose data-plane clock is the returned
// FakeClock, so tests can advance time deterministically between ticks.
func newCronFixture(t *testing.T) (*ClusterState, *config.FakeClock) {
	t.Helper()

	api := NewAPIServer()
	clock := config.NewFakeClock(cronBase())
	api.SetClock(clock)
	// CronJob firing is opt-in time-driven behavior (TickCronJobs self-gates on
	// progression), so enable it before registering the cluster under test.
	api.SetLifecycleProgression(true)

	_, state := api.RegisterCluster()

	return state, clock
}

// putCronJob inserts a CronJob straight into the store (creationTimestamp from
// the fake clock), returning it so tests can reference its UID.
func putCronJob(t *testing.T, s *ClusterState, name, schedule, policy string, deadlineSecs int64) *unstructured.Unstructured {
	t.Helper()

	s.mu.Lock()
	defer s.mu.Unlock()

	store := s.reg.getStore(apiGroupBatch, "v1", "cronjobs")

	cj := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "batch/v1",
		"kind":       "CronJob",
		"metadata":   map[string]any{"name": name, "namespace": "default"},
		"spec": map[string]any{
			"schedule": schedule,
			"jobTemplate": map[string]any{"spec": map[string]any{
				"template": map[string]any{"spec": map[string]any{
					"containers": []any{map[string]any{"name": "c", "image": "busybox"}},
				}},
			}},
		},
	}}

	if policy != "" {
		_ = unstructured.SetNestedField(cj.Object, policy, "spec", "concurrencyPolicy")
	}

	if deadlineSecs > 0 {
		_ = unstructured.SetNestedField(cj.Object, deadlineSecs, "spec", "startingDeadlineSeconds")
	}

	cj.SetUID(types.UID(newUID()))
	cj.SetCreationTimestamp(s.now())
	s.stampRegistryRVLocked(cj)
	store.items[objKey("default", name)] = cj

	return cj
}

// putActiveJob injects a non-terminal Job owned by cj (no Complete/Failed
// condition), simulating a prior run still in flight.
func putActiveJob(t *testing.T, s *ClusterState, cj *unstructured.Unstructured, name string) {
	t.Helper()

	s.mu.Lock()
	defer s.mu.Unlock()

	store := s.reg.getStore(apiGroupBatch, "v1", "jobs")

	job := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "batch/v1",
		"kind":       "Job",
		"metadata":   map[string]any{"name": name, "namespace": "default"},
		"status":     map[string]any{"active": int64(1)},
	}}
	job.SetUID(types.UID(newUID()))
	job.SetOwnerReferences([]metav1.OwnerReference{ownerRefOf(cj)})
	s.stampRegistryRVLocked(job)
	store.items[objKey("default", name)] = job
}

func TestTickCronJobs_FiresOnceAtBoundary(t *testing.T) {
	state, clock := newCronFixture(t)
	putCronJob(t, state, "backup", "*/5 * * * *", "", 0)

	// Not due yet: only 30s past creation, next slot is 00:05:00.
	state.TickCronJobs()

	if got := countJobs(state); got != 0 {
		t.Fatalf("before boundary: %d jobs, want 0", got)
	}

	// Advance to the 00:05:00 boundary and fire.
	clock.Advance(4*time.Minute + 30*time.Second)
	state.TickCronJobs()

	if got := countJobs(state); got != 1 {
		t.Fatalf("at boundary: %d jobs, want 1", got)
	}

	// Ticking again at the SAME wall-clock time must not double-create.
	state.TickCronJobs()

	if got := countJobs(state); got != 1 {
		t.Fatalf("re-tick same time: %d jobs, want 1 (double-create regression)", got)
	}
}

// TestTickCronJobs_FollowsUTC ticks on a machine in another time zone. The run is
// counted from the creation time first, then from a lastScheduleTime that was
// written with an offset.
func TestTickCronJobs_FollowsUTC(t *testing.T) {
	local := time.Local
	time.Local = time.FixedZone("UTC+05:30", 5*60*60+30*60)

	t.Cleanup(func() { time.Local = local })

	for name, last := range map[string]string{
		"from the creation time":    "",
		"from the lastScheduleTime": "2026-01-01T05:31:00+05:30",
	} {
		t.Run(name, func(t *testing.T) {
			state, clock := newCronFixture(t)
			cj := putCronJob(t, state, "daily", "0 9 * * *", "", 0)

			if last != "" {
				_ = unstructured.SetNestedField(cj.Object, last, "status", "lastScheduleTime")
			}

			clock.Advance(10 * time.Hour)
			state.TickCronJobs()

			got, _, _ := unstructured.NestedString(cj.Object, "status", "lastScheduleTime")
			if want := "2026-01-01T09:00:00Z"; got != want {
				t.Fatalf("ran for %s, want %s", got, want)
			}
		})
	}
}

func TestTickCronJobs_NotDue(t *testing.T) {
	state, _ := newCronFixture(t)
	putCronJob(t, state, "nightly", "0 0 * * *", "", 0)

	// Midnight-only schedule; the clock sits at 00:00:30, so the next due slot is
	// tomorrow: nothing should fire.
	state.TickCronJobs()

	if got := countJobs(state); got != 0 {
		t.Fatalf("not-due schedule: %d jobs, want 0", got)
	}
}

func TestTickCronJobs_ForbidSkipsWhilePriorActive(t *testing.T) {
	state, clock := newCronFixture(t)
	cj := putCronJob(t, state, "report", "*/5 * * * *", concurrencyForbid, 0)
	putActiveJob(t, state, cj, "report-prior")

	clock.Advance(4*time.Minute + 30*time.Second) // reach 00:05:00
	state.TickCronJobs()

	// The prior Job is still active, so Forbid blocks a second Job.
	if got := countJobs(state); got != 1 {
		t.Fatalf("forbid with active job: %d jobs, want 1", got)
	}
}

func TestTickCronJobs_ReplaceDeletesActive(t *testing.T) {
	state, clock := newCronFixture(t)
	cj := putCronJob(t, state, "sync", "*/5 * * * *", concurrencyReplace, 0)
	putActiveJob(t, state, cj, "sync-prior")

	clock.Advance(4*time.Minute + 30*time.Second)
	state.TickCronJobs()

	// Replace deletes the active prior Job and creates the new one: net one Job.
	if got := countJobs(state); got != 1 {
		t.Fatalf("replace: %d jobs, want 1", got)
	}

	if jobExists(state, "sync-prior") {
		t.Fatalf("replace: prior job should have been deleted")
	}
}

func TestTickCronJobs_StartingDeadlineSkipsStaleRun(t *testing.T) {
	state, clock := newCronFixture(t)
	putCronJob(t, state, "ingest", "*/5 * * * *", "", 60) // 60s deadline

	// Jump to 00:22:00: the most recent slot (00:20:00) is 120s stale, past the
	// 60s deadline, so the missed run is skipped.
	clock.Advance(21*time.Minute + 30*time.Second)
	state.TickCronJobs()

	if got := countJobs(state); got != 0 {
		t.Fatalf("stale run past deadline: %d jobs, want 0", got)
	}

	// A subsequent on-time boundary still fires (deadline only skips stale slots).
	clock.Advance(3 * time.Minute) // 00:25:00
	state.TickCronJobs()

	if got := countJobs(state); got != 1 {
		t.Fatalf("on-time run within deadline: %d jobs, want 1", got)
	}
}

func TestTickCronJobs_SuspendedNeverFires(t *testing.T) {
	state, clock := newCronFixture(t)
	cj := putCronJob(t, state, "paused", "*/5 * * * *", "", 0)

	state.mu.Lock()
	_ = unstructured.SetNestedField(cj.Object, true, "spec", "suspend")
	state.mu.Unlock()

	clock.Advance(10 * time.Minute)
	state.TickCronJobs()

	if got := countJobs(state); got != 0 {
		t.Fatalf("suspended cronjob: %d jobs, want 0", got)
	}
}

func jobExists(state *ClusterState, name string) bool {
	state.mu.RLock()
	defer state.mu.RUnlock()

	st := state.reg.getStore(apiGroupBatch, "v1", "jobs")
	_, ok := st.items[objKey("default", name)]

	return ok
}

// TestTickCronJobs_NoOpWithoutProgression asserts the self-gate: with the opt-in
// progression flag off, a due CronJob never fires (defense-in-depth mirroring
// Tick, so a caller other than the gated serve ticker still can't fire it).
func TestTickCronJobs_NoOpWithoutProgression(t *testing.T) {
	api := NewAPIServer()
	clock := config.NewFakeClock(cronBase())
	api.SetClock(clock)
	// Progression deliberately NOT enabled.
	_, state := api.RegisterCluster()

	putCronJob(t, state, "backup", "*/5 * * * *", "", 0)

	clock.Advance(10 * time.Minute) // well past a due boundary
	state.TickCronJobs()

	if got := countJobs(state); got != 0 {
		t.Fatalf("without progression: %d jobs, want 0 (self-gate)", got)
	}
}

// TestCronJob_SuccessfulHistoryPruned fires a CronJob repeatedly and asserts the
// finished (successful) Jobs self-trim to successfulJobsHistoryLimit (default 3).
func TestCronJob_SuccessfulHistoryPruned(t *testing.T) {
	state, clock := newCronFixture(t)
	putCronJob(t, state, "backup", "*/1 * * * *", "", 0)

	// Fire five successive one-minute slots; each fired Job runs to Complete.
	for range 5 {
		clock.Advance(time.Minute)
		state.TickCronJobs()
	}

	if got := countJobsByCondition(state, "Complete"); got != 3 {
		t.Fatalf("successful history: got %d Complete jobs, want 3 (pruned)", got)
	}

	if got := countJobs(state); got != 3 {
		t.Fatalf("total jobs after prune: got %d, want 3", got)
	}
}

// TestCronJob_FailedHistoryPruned injects several failed Jobs, then fires the
// CronJob once so the post-fire sweep trims them to failedJobsHistoryLimit
// (default 1).
func TestCronJob_FailedHistoryPruned(t *testing.T) {
	state, clock := newCronFixture(t)
	cj := putCronJob(t, state, "report", "*/5 * * * *", "", 0)

	for _, name := range []string{"report-f1", "report-f2", "report-f3"} {
		putFinishedJob(t, state, cj, name, "Failed")
	}

	clock.Advance(4*time.Minute + 30*time.Second) // reach 00:05:00 and fire
	state.TickCronJobs()

	if got := countJobsByCondition(state, "Failed"); got != 1 {
		t.Fatalf("failed history: got %d Failed jobs, want 1 (pruned)", got)
	}
}

// putFinishedJob injects a terminal (Complete/Failed) Job owned by cj.
func putFinishedJob(t *testing.T, s *ClusterState, cj *unstructured.Unstructured, name, condType string) {
	t.Helper()

	s.mu.Lock()
	defer s.mu.Unlock()

	store := s.reg.getStore(apiGroupBatch, "v1", "jobs")

	job := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "batch/v1",
		"kind":       "Job",
		"metadata":   map[string]any{"name": name, "namespace": "default"},
		"status": map[string]any{
			"conditions": []any{map[string]any{"type": condType, "status": "True"}},
		},
	}}
	job.SetUID(types.UID(newUID()))
	job.SetCreationTimestamp(s.now())
	job.SetOwnerReferences([]metav1.OwnerReference{ownerRefOf(cj)})
	s.stampRegistryRVLocked(job)
	store.items[objKey("default", name)] = job
}

func countJobsByCondition(state *ClusterState, condType string) int {
	state.mu.RLock()
	defer state.mu.RUnlock()

	st := state.reg.getStore(apiGroupBatch, "v1", "jobs")

	n := 0

	for _, job := range st.items {
		if jobHasCondition(job, condType) {
			n++
		}
	}

	return n
}

// --- cron parser unit tests -------------------------------------------------

func TestParseSchedule_Errors(t *testing.T) {
	for _, spec := range []string{
		"", "* * * *", "* * * * * *", "bad * * * *", "*/0 * * * *", "60 * * * *", "9-5 * * * *",
		"@reboot", "@daily * * * *", "* * * MON *", "* * * * JAN", "* * * * MONDAY", "* * * * FRI-MON", "MON * * * *",
	} {
		if _, err := parseSchedule(spec); err == nil {
			t.Errorf("parseSchedule(%q): want error, got nil", spec)
		}
	}
}

func TestParseCronField_Forms(t *testing.T) {
	tests := []struct {
		name       string
		field      string
		lo, hi     int
		wantMember []int
		wantAbsent []int
	}{
		{"star", "*", 0, 5, []int{0, 3, 5}, nil},
		{"step", "*/15", 0, 59, []int{0, 15, 30, 45}, []int{1, 14, 46}},
		{"list", "0,30", 0, 59, []int{0, 30}, []int{15, 45}},
		{"range", "9-17", 0, 23, []int{9, 13, 17}, []int{8, 18}},
		{"steppedRange", "10-20/5", 0, 59, []int{10, 15, 20}, []int{11, 25}},
		{"openStep", "50/5", 0, 59, []int{50, 55}, []int{45, 49}},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			set, err := parseCronField(tc.field, tc.lo, tc.hi, nil)
			if err != nil {
				t.Fatalf("parseCronField(%q): %v", tc.field, err)
			}

			for _, v := range tc.wantMember {
				if !set[v] {
					t.Errorf("%q: expected %d to be a member", tc.field, v)
				}
			}

			for _, v := range tc.wantAbsent {
				if set[v] {
					t.Errorf("%q: expected %d to be absent", tc.field, v)
				}
			}
		})
	}
}

// TestNextAfter_NamesAndMacros starts at 2026-01-01 00:00:30, a Thursday.
func TestNextAfter_NamesAndMacros(t *testing.T) {
	tests := map[string]string{
		"@yearly":           "2027-01-01T00:00:00Z",
		"@annually":         "2027-01-01T00:00:00Z",
		"@monthly":          "2026-02-01T00:00:00Z",
		"@weekly":           "2026-01-04T00:00:00Z",
		"@daily":            "2026-01-02T00:00:00Z",
		"@midnight":         "2026-01-02T00:00:00Z",
		"@hourly":           "2026-01-01T01:00:00Z",
		"0 9 * * MON-FRI":   "2026-01-01T09:00:00Z",
		"0 9 * * sat,Sun":   "2026-01-03T09:00:00Z",
		"0 9 * * MON-FRI/2": "2026-01-02T09:00:00Z",
		"* * * * SUN-SAT":   "2026-01-01T00:01:00Z",
		"0 0 1 FEB *":       "2026-02-01T00:00:00Z",
		"0 0 1 mar-Dec *":   "2026-03-01T00:00:00Z",
		"0 0 ? * MON":       "2026-01-05T00:00:00Z",
		"0 0 15 * ?":        "2026-01-15T00:00:00Z",
		"?/30 ? ? ? ?":      "2026-01-01T00:30:00Z",
		// A wildcard with a step of one, or in a list, leaves the day to the other field.
		"0 0 ?/1 * MON": "2026-01-05T00:00:00Z",
		"0 0 */1 * MON": "2026-01-05T00:00:00Z",
		"0 0 5,* * MON": "2026-01-05T00:00:00Z",
		"0 0 15 * ?/1":  "2026-01-15T00:00:00Z",
		"0 0 15 * */1":  "2026-01-15T00:00:00Z",
		"0 0 15 * 1,?":  "2026-01-15T00:00:00Z",
		// A larger step restricts the field, so either field picks the day.
		"0 0 ?/2 * MON": "2026-01-03T00:00:00Z",
		"0 0 15 * */2":  "2026-01-03T00:00:00Z",
	}

	for spec, want := range tests {
		t.Run(spec, func(t *testing.T) {
			sched, err := parseSchedule(spec)
			if err != nil {
				t.Fatalf("parse: %v", err)
			}

			got, err := sched.nextAfter(cronBase())
			if err != nil {
				t.Fatalf("nextAfter: %v", err)
			}

			if got.Format(time.RFC3339) != want {
				t.Fatalf("nextAfter = %s, want %s", got.Format(time.RFC3339), want)
			}
		})
	}
}

func TestDueSchedule_EveryPicksTheLatestSlot(t *testing.T) {
	last := cronBase()

	for _, tc := range []struct {
		spec       string
		gap, after time.Duration // the clock moves by gap; the latest slot is after last
		due        bool
	}{
		{spec: "@every 1s", gap: time.Hour, after: time.Hour, due: true},
		{spec: "@every 7m", gap: 90 * 24 * time.Hour, after: 129598 * time.Minute, due: true},
		{spec: "@every 7m", gap: 7 * time.Minute, after: 7 * time.Minute, due: true},
		{spec: "@every 7m", gap: 6 * time.Minute},
	} {
		sched, err := parseSchedule(tc.spec)
		if err != nil {
			t.Fatalf("parse %q: %v", tc.spec, err)
		}

		got, due := dueSchedule(sched, last, last.Add(tc.gap))
		if due != tc.due || (due && !got.Equal(last.Add(tc.after))) {
			t.Errorf("%s after %s = %v, %t; want %v, %t", tc.spec, tc.gap, got, due, last.Add(tc.after), tc.due)
		}
	}
}

func TestNextAfter_Boundary(t *testing.T) {
	sched, err := parseSchedule("*/5 * * * *")
	if err != nil {
		t.Fatalf("parse: %v", err)
	}

	// From 00:00:30 the next slot is 00:05:00.
	got, err := sched.nextAfter(cronBase())
	if err != nil {
		t.Fatalf("nextAfter: %v", err)
	}

	want := time.Date(2026, time.January, 1, 0, 5, 0, 0, time.UTC)
	if !got.Equal(want) {
		t.Fatalf("nextAfter(%v) = %v, want %v", cronBase(), got, want)
	}

	// From exactly 00:05:00 the next slot is strictly after: 00:10:00.
	got2, _ := sched.nextAfter(want)

	want2 := time.Date(2026, time.January, 1, 0, 10, 0, 0, time.UTC)
	if !got2.Equal(want2) {
		t.Fatalf("nextAfter(%v) = %v, want %v", want, got2, want2)
	}
}

func TestDayMatches_DomOrDowSemantics(t *testing.T) {
	// Both day fields restricted: a day matches if EITHER matches (cron OR rule).
	// 2026-01-01 is a Thursday (weekday 4), day-of-month 1.
	sched, err := parseSchedule("0 0 1 * 0") // day-of-month 1 OR Sunday
	if err != nil {
		t.Fatalf("parse: %v", err)
	}

	thu1 := time.Date(2026, time.January, 1, 0, 0, 0, 0, time.UTC) // dom=1 → match
	if !sched.matches(thu1) {
		t.Errorf("expected match on day-of-month 1")
	}

	sun4 := time.Date(2026, time.January, 4, 0, 0, 0, 0, time.UTC) // Sunday → match
	if !sched.matches(sun4) {
		t.Errorf("expected match on Sunday")
	}

	fri2 := time.Date(2026, time.January, 2, 0, 0, 0, 0, time.UTC) // neither → no match
	if sched.matches(fri2) {
		t.Errorf("expected no match on a non-1, non-Sunday day")
	}
}
