package servicebus

import (
	"context"
	"slices"
	"time"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/messagequeue/driver"
)

// Compile-time check that Mock implements the optional session surface.
var _ driver.AzureSessionQueue = (*Mock)(nil)

// ReceiveSession returns up to maxMessages currently-visible messages for a
// session in FIFO order and acquires or refreshes the session lock for
// lockOwner. An empty sessionID accepts the next unlocked session that has a
// visible message; the accepted session id is returned. peekLock=false completes
// the returned messages immediately (receive-and-delete).
//
// Service Bus sessions have no real REST data plane (real SDKs drive them over
// AMQP), so this receive side is a CloudEmu REST extension; the send-side
// SessionId enforcement it pairs with is faithful to real Azure.
func (m *Mock) ReceiveSession(
	_ context.Context, queueURL, sessionID, lockOwner string, maxMessages, lockSecs int, peekLock bool,
) (string, []driver.Message, error) {
	qd, ok := m.queues.Get(queueURL)
	if !ok {
		return "", nil, cerrors.Newf(cerrors.NotFound, "queue %q not found", queueURL)
	}

	if !qd.requiresSession {
		return "", nil, cerrors.New(cerrors.InvalidArgument, "entity is not session-enabled")
	}

	if lockSecs <= 0 {
		lockSecs = qd.visibilityTimeout
	}

	var (
		sid     = sessionID
		results []driver.Message
		toDLQ   []deadLetter
	)

	now := m.opts.Clock.Now()
	dlq := m.deadLetterStore(qd)

	err := qd.rt.Mutate(func(r *queueRuntime) error {
		if sid == "" {
			if sid = r.nextAvailableSession(lockOwner, now); sid == "" {
				return nil // no session with a visible message is available
			}
		}

		if !r.acquireSessionLock(sid, lockOwner, now, lockSecs) {
			return cerrors.Newf(cerrors.FailedPrecondition, "session %q is locked by another receiver", sid)
		}

		results, toDLQ = collectVisibleMessages(qd, r, &receiveRequest{
			maxMessages: clampMaxMessages(maxMessages), visibilityTimeout: lockSecs, now: now,
			accept: func(msg *sbMessage) bool { return msg.SessionID == sid }, hasDLQ: dlq != nil,
		})

		if !peekLock {
			r.deleteMessagesByID(results)
		}

		return nil
	})
	if err != nil {
		return "", nil, err
	}

	m.moveToDLQ(dlq, toDLQ)

	return sid, results, nil
}

// GetSessionState returns the opaque state blob for a session (empty when the
// session has no stored state).
func (m *Mock) GetSessionState(_ context.Context, queueURL, sessionID string) (string, error) {
	qd, ok := m.queues.Get(queueURL)
	if !ok {
		return "", cerrors.Newf(cerrors.NotFound, "queue %q not found", queueURL)
	}

	if s := qd.rt.Load().sessions[sessionID]; s != nil {
		return s.State, nil
	}

	return "", nil
}

// SetSessionState writes a session's opaque state blob.
func (m *Mock) SetSessionState(_ context.Context, queueURL, sessionID, state string) error {
	qd, ok := m.queues.Get(queueURL)
	if !ok {
		return cerrors.Newf(cerrors.NotFound, "queue %q not found", queueURL)
	}

	if !qd.requiresSession {
		return cerrors.New(cerrors.InvalidArgument, "entity is not session-enabled")
	}

	return qd.rt.Mutate(func(r *queueRuntime) error {
		r.session(sessionID).State = state

		return nil
	})
}

// RenewSessionLock extends the session lock held by lockOwner.
func (m *Mock) RenewSessionLock(_ context.Context, queueURL, sessionID, lockOwner string, lockSecs int) error {
	qd, ok := m.queues.Get(queueURL)
	if !ok {
		return cerrors.Newf(cerrors.NotFound, "queue %q not found", queueURL)
	}

	now := m.opts.Clock.Now()

	if lockSecs <= 0 {
		lockSecs = qd.visibilityTimeout
	}

	return qd.rt.Mutate(func(r *queueRuntime) error {
		s := r.sessions[sessionID]
		if s == nil || s.LockOwner != lockOwner || !s.LockedUntil.After(now) {
			return cerrors.Newf(cerrors.FailedPrecondition, "session %q is not locked by this receiver", sessionID)
		}

		s.LockedUntil = now.Add(seconds(lockSecs))

		return nil
	})
}

// session returns the state for sid, creating an unlocked entry if absent.
func (r *queueRuntime) session(sid string) *sessionState {
	if r.sessions == nil {
		r.sessions = make(map[string]*sessionState)
	}

	s := r.sessions[sid]
	if s == nil {
		s = &sessionState{}
		r.sessions[sid] = s
	}

	return s
}

// nextAvailableSession returns the SessionId of the first message (in FIFO order)
// that is currently visible and belongs to a session that is unlocked, has an
// expired lock, or is already held by lockOwner. Empty when none is available.
func (r *queueRuntime) nextAvailableSession(lockOwner string, now time.Time) string {
	for _, msg := range r.messages {
		if msg.SessionID == "" || msg.VisibleAt.After(now) {
			continue
		}

		if s := r.sessions[msg.SessionID]; s != nil &&
			s.LockOwner != "" && s.LockOwner != lockOwner && s.LockedUntil.After(now) {
			continue // locked by another receiver
		}

		return msg.SessionID
	}

	return ""
}

// acquireSessionLock grants or refreshes the session lock for lockOwner,
// reporting false when another receiver already holds an unexpired lock.
func (r *queueRuntime) acquireSessionLock(sid, lockOwner string, now time.Time, lockSecs int) bool {
	s := r.session(sid)
	if s.LockOwner != "" && s.LockOwner != lockOwner && s.LockedUntil.After(now) {
		return false
	}

	s.LockOwner = lockOwner
	s.LockedUntil = now.Add(seconds(lockSecs))

	return true
}

// deleteMessagesByID drops the messages just returned by a receive-and-delete
// (matched by id). The caller has called ownMessages.
func (r *queueRuntime) deleteMessagesByID(msgs []driver.Message) {
	if len(msgs) == 0 {
		return
	}

	ids := make(map[string]bool, len(msgs))
	for i := range msgs {
		ids[msgs[i].MessageID] = true
	}

	r.messages = slices.DeleteFunc(r.messages, func(msg *sbMessage) bool { return ids[msg.ID] })
}
