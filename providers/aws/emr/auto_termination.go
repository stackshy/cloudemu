package emr

import (
	"context"

	"github.com/stackshy/cloudemu/v2/services/emr/driver"
)

// IdleTimeout limits in seconds, from the AutoTerminationPolicy API reference.
const (
	minIdleTimeout = 60
	maxIdleTimeout = 604800
)

// validateAutoTermination checks the idle timeout range. A nil policy or a
// nil timeout is allowed.
func validateAutoTermination(p *driver.AutoTerminationPolicy) error {
	if p == nil || p.IdleTimeout == nil {
		return nil
	}

	if t := *p.IdleTimeout; t < minIdleTimeout || t > maxIdleTimeout {
		return validationErrorf("IdleTimeout must be between %d and %d seconds, got %d.",
			minIdleTimeout, maxIdleTimeout, t)
	}

	return nil
}

// idleTimeout returns a copy of the policy's idle timeout, nil when it has none.
func idleTimeout(p *driver.AutoTerminationPolicy) *int64 {
	if p == nil {
		return nil
	}

	return copyPointer(p.IdleTimeout)
}

// PutAutoTerminationPolicy stores a cluster's auto-termination policy.
func (s *Mock) PutAutoTerminationPolicy(ctx context.Context, clusterID string, p *driver.AutoTerminationPolicy) error {
	if p == nil {
		return nullMember("autoTerminationPolicy")
	}

	if err := validateAutoTermination(p); err != nil {
		return err
	}

	_, _, done := s.begin(ctx)
	defer done()

	c, ok := s.clusterCopy(clusterID)
	if !ok {
		return notFound(clusterID)
	}
	defer s.saveCluster(c)

	c.IdleTimeout = idleTimeout(p)

	return nil
}

// RemoveAutoTerminationPolicy removes a cluster's auto-termination policy.
func (s *Mock) RemoveAutoTerminationPolicy(ctx context.Context, clusterID string) error {
	_, _, done := s.begin(ctx)
	defer done()

	c, ok := s.clusterCopy(clusterID)
	if !ok {
		return notFound(clusterID)
	}
	defer s.saveCluster(c)

	c.IdleTimeout = nil

	return nil
}

// GetAutoTerminationPolicy returns a cluster's policy. IdleTimeout is nil when
// the cluster has none.
func (s *Mock) GetAutoTerminationPolicy(ctx context.Context, clusterID string) (driver.AutoTerminationPolicy, error) {
	_, _, done := s.begin(ctx)
	defer done()

	c, ok := s.clusters.Get(clusterID)
	if !ok {
		return driver.AutoTerminationPolicy{}, notFound(clusterID)
	}

	if c.IdleTimeout == nil {
		return driver.AutoTerminationPolicy{}, nil
	}

	t := *c.IdleTimeout

	return driver.AutoTerminationPolicy{IdleTimeout: &t}, nil
}
