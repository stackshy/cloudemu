package sfn

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"strings"
	"sync"
	"time"

	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/providers/aws/sfn/asl"
)

const (
	// callbackIDPrefix marks a task token this mock minted. A token without it is
	// malformed (InvalidToken); a well-formed one that is unknown is
	// TaskDoesNotExist.
	callbackIDPrefix = "AQCEAAAAKgAAAAMAAAAAAAAAAe"
	// tokenRandBytes is the entropy appended to the prefix.
	tokenRandBytes = 48
	// defaultActivityPoll is how long GetActivityTask holds a poll when no task
	// is queued. Real Step Functions holds up to 60s; clients simply re-poll.
	defaultActivityPoll = 5 * time.Second
	// heartbeatCause and timeoutCause describe the two States.Timeout variants.
	heartbeatCause = "Task failed to send a heartbeat within HeartbeatSeconds"
	timeoutCause   = "Task timed out"
)

// pendingTask is a parked callback or activity task. Its token is live until the
// task is answered, times out or its execution stops; afterwards the token is
// remembered as closed so a late SendTask* gets TaskTimedOut.
type pendingTask struct {
	m           *Mock
	token       string
	execArn     string
	activityArn string
	input       string

	mu      sync.Mutex
	started bool
	// pickedUp closes when an activity worker takes the task, which is when the
	// HeartbeatSeconds clock starts.
	pickedUp chan struct{}
	closed   bool
	done     chan asl.TaskOutcome
	beat     chan struct{}
}

func (t *pendingTask) Token() string { return t.token }

func (t *pendingTask) Started() bool {
	t.mu.Lock()
	defer t.mu.Unlock()

	return t.started
}

// deliver hands an outcome to the waiting interpreter; false when the task is
// already closed.
func (t *pendingTask) deliver(out asl.TaskOutcome) bool {
	t.mu.Lock()
	defer t.mu.Unlock()

	if t.closed {
		return false
	}

	t.closed = true
	t.done <- out

	return true
}

// waitTimers are the TimeoutSeconds and HeartbeatSeconds timers of one Wait.
type waitTimers struct {
	timeout   *time.Timer
	hb        *time.Timer
	heartbeat time.Duration
}

func (w *waitTimers) timeoutC() <-chan time.Time {
	if w.timeout == nil {
		return nil
	}

	return w.timeout.C
}

func (w *waitTimers) beatC() <-chan time.Time {
	if w.hb == nil {
		return nil
	}

	return w.hb.C
}

func (w *waitTimers) armTimeout(d time.Duration) {
	if d > 0 {
		w.timeout = time.NewTimer(d)
	}
}

// startHeartbeat arms (or re-arms) the heartbeat window.
func (w *waitTimers) startHeartbeat() {
	if w.heartbeat <= 0 {
		return
	}

	if w.hb == nil {
		w.hb = time.NewTimer(w.heartbeat)
		return
	}

	w.hb.Reset(w.heartbeat)
}

// renew restarts a running heartbeat window on SendTaskHeartbeat.
func (w *waitTimers) renew() {
	if w.hb != nil {
		w.startHeartbeat()
	}
}

func (w *waitTimers) stop() {
	if w.timeout != nil {
		w.timeout.Stop()
	}

	if w.hb != nil {
		w.hb.Stop()
	}
}

// Wait blocks until the task is answered, timeout elapses, heartbeats stop for
// heartbeat, or ctx is canceled (the execution was stopped). A callback task's
// heartbeat clock starts at once; an activity task's starts when a worker picks
// it up (TimeoutSeconds, by contrast, runs from scheduling). The write scope of
// ctx is parked until then.
func (t *pendingTask) Wait(ctx context.Context, timeout, heartbeat time.Duration) asl.TaskOutcome {
	w := &waitTimers{heartbeat: heartbeat}
	defer w.stop()

	w.armTimeout(timeout)

	pickedUp := t.pickedUp
	if t.activityArn == "" {
		pickedUp = nil

		w.startHeartbeat()
	}

	resume := snapshot.Park(ctx)
	defer resume()

	for {
		select {
		case out := <-t.done:
			resume()
			t.m.closeToken(t.token, t.execArn)

			return out
		case <-pickedUp:
			pickedUp = nil

			w.startHeartbeat()
		case <-t.beat:
			w.renew()
		case <-w.timeoutC():
			resume()
			return t.expire(timeoutCause)
		case <-w.beatC():
			resume()
			return t.expire(heartbeatCause)
		case <-ctx.Done():
			resume()
			return t.expire("")
		}
	}
}

// expire closes the task as timed out (or canceled when cause is empty) unless
// an answer raced in first.
func (t *pendingTask) expire(cause string) asl.TaskOutcome {
	t.mu.Lock()

	if t.closed {
		t.mu.Unlock()

		out := <-t.done
		t.m.closeToken(t.token, t.execArn)

		return out
	}

	t.closed = true
	t.mu.Unlock()
	t.m.closeToken(t.token, t.execArn)

	if cause == "" {
		return asl.TaskOutcome{Kind: asl.OutcomeCanceled}
	}

	return asl.TaskOutcome{Kind: asl.OutcomeTimeout, Cause: cause}
}

// NewCallback parks a task and, for an activity, queues it for GetActivityTask.
func (m *Mock) NewCallback(spec asl.CallbackSpec) asl.PendingTask {
	return m.newPending(spec)
}

func (m *Mock) newPending(spec asl.CallbackSpec) *pendingTask {
	var b [tokenRandBytes]byte

	_, _ = rand.Read(b[:])

	t := &pendingTask{
		m: m, token: callbackIDPrefix + base64.RawURLEncoding.EncodeToString(b[:]),
		execArn: spec.ExecArn, activityArn: spec.ActivityArn, input: spec.Input,
		done: make(chan asl.TaskOutcome, 1), beat: make(chan struct{}, 1), pickedUp: make(chan struct{}),
	}

	m.tasksMu.Lock()
	m.runs.tasks.pending[t.token] = t

	if t.activityArn != "" {
		m.runs.tasks.queued[t.activityArn] = append(m.runs.tasks.queued[t.activityArn], t)
		close(m.wake)
		m.wake = make(chan struct{})
	}
	m.tasksMu.Unlock()

	return t
}

// closedToken remembers a retired token so a late answer is TaskTimedOut.
type closedToken struct {
	Execution string    `json:"execution"`
	ClosedAt  time.Time `json:"closedAt"`
}

// UnmarshalJSON also accepts the earlier ledger shape, a plain execution ARN
// string; such an entry has no close time and is the first to be pruned.
func (c *closedToken) UnmarshalJSON(b []byte) error {
	var legacy string
	if json.Unmarshal(b, &legacy) == nil {
		*c = closedToken{Execution: legacy}
		return nil
	}

	type plain closedToken

	var p plain
	if err := json.Unmarshal(b, &p); err != nil {
		return err
	}

	*c = closedToken(p)

	return nil
}

const (
	// closedTokenTTL is how long a retired token is remembered.
	closedTokenTTL = 24 * time.Hour
	// maxClosedTokens caps the ledger; beyond it the oldest entries are dropped.
	maxClosedTokens = 10000
)

// closeToken retires a live token, remembering it (bounded by age and count) so
// a late answer is TaskTimedOut rather than unknown, and drops its still-queued
// activity task so a timed-out or stopped task is never handed to a worker.
func (m *Mock) closeToken(token, execArn string) {
	m.tasksMu.Lock()
	defer m.tasksMu.Unlock()

	if t, ok := m.runs.tasks.pending[token]; ok && t.activityArn != "" {
		m.dequeueActivityLocked(t)
	}

	delete(m.runs.tasks.pending, token)

	now := m.now()
	m.closedTokens[token] = closedToken{Execution: execArn, ClosedAt: now}

	if len(m.closedTokens) > maxClosedTokens {
		m.pruneClosedLocked(now)
	}
}

// dequeueActivityLocked removes t from its activity's poll queue.
func (m *Mock) dequeueActivityLocked(t *pendingTask) {
	q := m.runs.tasks.queued[t.activityArn]

	for i, e := range q {
		if e == t {
			q = append(q[:i:i], q[i+1:]...)
			break
		}
	}

	if len(q) == 0 {
		delete(m.runs.tasks.queued, t.activityArn)
		return
	}

	m.runs.tasks.queued[t.activityArn] = q
}

// pruneClosedLocked drops expired tokens, then the oldest ones past the cap.
func (m *Mock) pruneClosedLocked(now time.Time) {
	for tok, c := range m.closedTokens {
		if now.Sub(c.ClosedAt) > closedTokenTTL {
			delete(m.closedTokens, tok)
		}
	}

	for len(m.closedTokens) > maxClosedTokens {
		var oldest string

		var oldestAt time.Time

		for tok, c := range m.closedTokens {
			if oldest == "" || c.ClosedAt.Before(oldestAt) {
				oldest, oldestAt = tok, c.ClosedAt
			}
		}

		delete(m.closedTokens, oldest)
	}
}

// GetActivityTask long-polls the activity's queue, returning the next scheduled
// task's token and input, or an empty token when none arrives in time.
func (m *Mock) GetActivityTask(ctx context.Context, activityArn, _ string) (taskToken, input string, err error) {
	if _, err := m.getActivity(activityArn); err != nil {
		return "", "", err
	}

	deadline := time.NewTimer(m.activityPoll)
	defer deadline.Stop()

	for {
		m.tasksMu.Lock()
		t := m.popActivityLocked(activityArn)
		wake := m.wake
		m.tasksMu.Unlock()

		if t != nil {
			t.mu.Lock()
			if !t.started {
				t.started = true
				close(t.pickedUp)
			}
			t.mu.Unlock()

			return t.token, t.input, nil
		}

		if !awaitActivity(ctx, wake, deadline.C) {
			return "", "", nil
		}
	}
}

// awaitActivity waits for a task to be scheduled with the caller's write
// scope parked, so a long poll never holds up a snapshot. It reports false
// when ctx ends or the poll times out.
func awaitActivity(ctx context.Context, wake <-chan struct{}, deadline <-chan time.Time) bool {
	resume := snapshot.Park(ctx)
	defer resume()

	select {
	case <-wake:
		return true
	case <-ctx.Done():
		return false
	case <-deadline:
		return false
	}
}

// popActivityLocked dequeues the oldest still-open task for the activity.
func (m *Mock) popActivityLocked(activityArn string) *pendingTask {
	q := m.runs.tasks.queued[activityArn]

	for len(q) > 0 {
		t := q[0]
		q = q[1:]

		t.mu.Lock()
		open := !t.closed
		t.mu.Unlock()

		if open {
			m.runs.tasks.queued[activityArn] = q
			return t
		}
	}

	delete(m.runs.tasks.queued, activityArn)

	return nil
}

// SendTaskSuccess completes the task the token addresses with output.
func (m *Mock) SendTaskSuccess(_ context.Context, taskToken, output string) error {
	if output == "" || !json.Valid([]byte(output)) {
		return invalidOutput("The provided JSON output data is not valid.")
	}

	return m.answer(taskToken, asl.TaskOutcome{Kind: asl.OutcomeSuccess, Output: output})
}

// SendTaskFailure fails the task the token addresses.
func (m *Mock) SendTaskFailure(_ context.Context, taskToken, errCode, cause string) error {
	return m.answer(taskToken, asl.TaskOutcome{Kind: asl.OutcomeFailure, Error: errCode, Cause: cause})
}

// SendTaskHeartbeat renews the task's heartbeat clock.
func (m *Mock) SendTaskHeartbeat(_ context.Context, taskToken string) error {
	t, err := m.lookupToken(taskToken)
	if err != nil {
		return err
	}

	select {
	case t.beat <- struct{}{}:
	default:
	}

	return nil
}

func (m *Mock) answer(token string, out asl.TaskOutcome) error {
	t, err := m.lookupToken(token)
	if err != nil {
		return err
	}

	if !t.deliver(out) {
		return taskTimedOut("The task token has either expired or the task associated with the token has already been closed.")
	}

	return nil
}

// lookupToken resolves a live token: malformed is InvalidToken, closed is
// TaskTimedOut, well-formed but unknown is TaskDoesNotExist.
func (m *Mock) lookupToken(token string) (*pendingTask, error) {
	if token == "" || !strings.HasPrefix(token, callbackIDPrefix) {
		return nil, invalidToken("task token %q is not valid", token)
	}

	m.tasksMu.RLock()
	defer m.tasksMu.RUnlock()

	if t, ok := m.runs.tasks.pending[token]; ok {
		return t, nil
	}

	if _, ok := m.closedTokens[token]; ok {
		return nil, taskTimedOut("The task token has either expired or the task associated with the token has already been closed.")
	}

	return nil, taskDoesNotExist("The task does not exist.")
}
