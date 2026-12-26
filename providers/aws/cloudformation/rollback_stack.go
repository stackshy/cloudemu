package cloudformation

import (
	"context"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	cfn "github.com/stackshy/cloudemu/v2/services/cloudformation"
)

const msgRollbackBadStatus = "Stack:%s is in %s state and can not be rolled back."

// RollbackStack rolls a stack whose last operation failed without a
// rollback back to its last stable state. A CREATE_FAILED stack has none,
// so its resources are deleted and it ends ROLLBACK_COMPLETE. An
// UPDATE_FAILED stack goes back to the template, parameters and resources
// it had before the failed update, and ends UPDATE_ROLLBACK_COMPLETE.
func (m *Mock) RollbackStack(ctx context.Context, in *cfn.RollbackStackInput) (string, error) {
	m.settle(ctx)

	sd, err := m.activeRef(in.StackName)
	if err != nil {
		return "", err
	}

	retry, err := sd.read().checkToken(in.ClientRequestToken, actionRollbackStack)
	if err != nil || retry {
		return sd.id, err
	}

	unlock := sd.lockOp(ctx)
	defer unlock()

	op := &pendingOp{Kind: opRollbackCreate}
	next := cfn.StatusRollbackInProgress

	st := sd.read().stack.Status

	switch st {
	case cfn.StatusCreateFailed:
	case cfn.StatusUpdateFailed:
		op = &pendingOp{Kind: opRollback, Prior: sd.read().stableState()}
		next = cfn.StatusUpdateRollbackInProgress
	default:
		return "", cerrors.Newf(cerrors.InvalidArgument, msgRollbackBadStatus, sd.id, st)
	}

	unchanged := func(s string) bool { return s == st }

	if berr := m.beginOperation(sd, unchanged, next, in.ClientRequestToken, actionRollbackStack); berr != nil {
		return "", berr
	}

	sd.edit(func(cur *stackData) {
		cur.stack.RetainExceptOnCreate = in.RetainExceptOnCreate
	})

	if op.Kind == opRollback {
		op.Replaced = sd.takeAllRetained()
	}

	m.finish(ctx, sd, op)

	return sd.id, nil
}

// completeRollbackCreate deletes what a failed create made.
func (m *Mock) completeRollbackCreate(ctx context.Context, sd *stackRef) {
	if tf := m.teardown(ctx, sd, teardownOpts{rollbackOfCreate: true}); len(tf) > 0 {
		m.emitStackEvent(sd, cfn.StatusRollbackFailed, failureSummary(tf))
		return
	}

	m.emitStackEvent(sd, cfn.StatusRollbackComplete, "")
}

// stableState returns the stack's state before the first of the failed
// updates that left it UPDATE_FAILED.
func (sd *stackData) stableState() *storedPrior {
	return sd.stable
}

// keepStable records the state before the first of a run of failed updates
// that were not rolled back.
func (sd *stackRef) keepStable(p *storedPrior) {
	sd.edit(func(cur *stackData) {
		if cur.stable == nil {
			cur.stable = p
		}
	})
}

// clearStable forgets the stable state once the stack reaches a new one.
func (sd *stackRef) clearStable() {
	sd.edit(func(cur *stackData) {
		cur.stable = nil
	})
}

// takeAllRetained removes and returns every retained old resource, which a
// rollback puts back in place.
func (sd *stackRef) takeAllRetained() []retainedResource {
	var out []retainedResource

	sd.edit(func(cur *stackData) { out, cur.retained = cur.retained, nil })

	return out
}
