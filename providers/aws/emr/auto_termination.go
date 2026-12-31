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

// PutAutoTerminationPolicy stores a cluster's auto-termination policy.
func (s *Mock) PutAutoTerminationPolicy(_ context.Context, clusterID string, p *driver.AutoTerminationPolicy) error {
	if p == nil {
		return validationErrorf("1 validation error detected: Value null at 'autoTerminationPolicy' " +
			"failed to satisfy constraint: Member must not be null")
	}

	if err := validateAutoTermination(p); err != nil {
		return err
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	c, ok := s.clusterCopy(clusterID)
	if !ok {
		return notFound(clusterID)
	}
	defer s.saveCluster(c)

	c.IdleTimeout = nil

	if p.IdleTimeout != nil {
		t := *p.IdleTimeout
		c.IdleTimeout = &t
	}

	return nil
}

// RemoveAutoTerminationPolicy removes a cluster's auto-termination policy.
func (s *Mock) RemoveAutoTerminationPolicy(_ context.Context, clusterID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()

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
func (s *Mock) GetAutoTerminationPolicy(_ context.Context, clusterID string) (driver.AutoTerminationPolicy, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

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
