package backup

import (
	"slices"
	"time"

	"github.com/stackshy/cloudemu/v2/services/backup/driver"
)

// How long a job spends in its first state and in RUNNING when
// config.Options.AsyncSettle is on. Without it a job is finished as soon as it
// is started.
const (
	settleCreated = 1 * time.Second
	settleRunning = 3 * time.Second
)

// timeline is the stored course of a job. Its state is derived from it on every
// read, so no timer is needed.
type timeline struct {
	// RunAt is zero for a job that never ran.
	RunAt  time.Time `json:"runAt"`
	DoneAt time.Time `json:"doneAt"`
	// Outcome is the terminal state reached at DoneAt. It is empty while the work
	// behind the job is still being carried out.
	Outcome string `json:"outcome,omitempty"`
	Message string `json:"message,omitempty"`
	// LastEmitted is the last state published as an event.
	LastEmitted string `json:"lastEmitted,omitempty"`
	// Token is the idempotency token of the request that started the job.
	Token string `json:"token,omitempty"`
}

// newTimeline schedules a job created at now.
func (m *Mock) newTimeline(now time.Time, token string) timeline {
	run := now.Add(m.opts.SettleDuration(settleCreated))

	return timeline{RunAt: run, DoneAt: run.Add(m.opts.SettleDuration(settleRunning)), Token: token}
}

// succeed settles the job's outcome as COMPLETED.
func (t *timeline) succeed() { t.Outcome = driver.StateCompleted }

// fail settles the job's outcome as FAILED.
func (t *timeline) fail(msg string) {
	t.Outcome = driver.StateFailed
	t.Message = msg
}

// abort ends the job at now.
func (t *timeline) abort(now time.Time, msg string) {
	if t.RunAt.After(now) {
		t.RunAt = time.Time{}
	}

	t.DoneAt = now
	t.Outcome = driver.StateAborted
	t.Message = msg
}

func (t *timeline) running(now time.Time) bool {
	return !t.RunAt.IsZero() && !now.Before(t.RunAt)
}

func (t *timeline) done(now time.Time) bool {
	return t.Outcome != "" && !now.Before(t.DoneAt)
}

// state returns the job's state at now; initial is the state it starts in.
func (t *timeline) state(initial string, now time.Time) string {
	switch {
	case t.done(now):
		return t.Outcome
	case t.running(now):
		return driver.StateRunning
	default:
		return initial
	}
}

// message returns the status message at now.
func (t *timeline) message(now time.Time) string {
	if t.done(now) {
		return t.Message
	}

	return ""
}

// initiated returns when the job started running, or nil.
func (t *timeline) initiated(now time.Time) *time.Time {
	if !t.running(now) {
		return nil
	}

	at := t.RunAt

	return &at
}

// completed returns when the job ended, or nil.
func (t *timeline) completed(now time.Time) *time.Time {
	if !t.done(now) {
		return nil
	}

	at := t.DoneAt

	return &at
}

// advance returns the states the job entered since the last call, in order, and
// marks them published. A job whose outcome is not settled yet is left alone.
func (t *timeline) advance(initial string, now time.Time) []string {
	if t.Outcome == "" || t.LastEmitted == t.Outcome {
		return nil
	}

	entered := []string{initial}
	if t.running(now) {
		entered = append(entered, driver.StateRunning)
	}

	if t.done(now) {
		entered = append(entered, t.Outcome)
	}

	from := slices.Index(entered, t.LastEmitted) + 1
	if from == len(entered) {
		return nil
	}

	t.LastEmitted = entered[len(entered)-1]

	return entered[from:]
}

// byToken finds the job that an idempotency token already started.
func byToken[T any](jobs []T, token string, tokenOf func(*T) string) (job T, found bool) {
	if token == "" {
		return job, false
	}

	for i := range jobs {
		if tokenOf(&jobs[i]) == token {
			return jobs[i], true
		}
	}

	return job, false
}
