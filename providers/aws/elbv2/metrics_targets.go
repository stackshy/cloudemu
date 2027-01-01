package elbv2

import (
	"context"

	"github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/loadbalancer/driver"
)

// RegisterTargets adds targets to a target group (see registerTargets) and
// republishes the host counts of the load balancers that forward to it.
func (m *Mock) RegisterTargets(ctx context.Context, targetGroupARN string, targets []driver.Target) error {
	tg, ok := m.tgs.Get(targetGroupARN)
	if !ok {
		return errors.Newf(errors.NotFound, "target group %q not found", targetGroupARN)
	}

	if err := m.validateTargets(ctx, &tg, targets); err != nil {
		return err
	}

	if err := m.registerTargets(targetGroupARN, targets); err != nil {
		return err
	}

	m.emitTargetGroupLBs(ctx, targetGroupARN)

	return nil
}

// DeregisterTargets removes targets from a target group (see deregisterTargets)
// and republishes the host counts of the load balancers that forward to it.
func (m *Mock) DeregisterTargets(ctx context.Context, targetGroupARN string, targets []driver.Target) error {
	if err := m.deregisterTargets(targetGroupARN, targets); err != nil {
		return err
	}

	m.emitTargetGroupLBs(ctx, targetGroupARN)

	return nil
}

// SetTargetHealth sets a target's health state (see setTargetHealth) and
// republishes the host counts of the load balancers that forward to its group.
func (m *Mock) SetTargetHealth(ctx context.Context, targetGroupARN, targetID, state string) error {
	if err := m.setTargetHealth(targetGroupARN, targetID, state); err != nil {
		return err
	}

	m.emitTargetGroupLBs(ctx, targetGroupARN)

	return nil
}
