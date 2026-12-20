package emr

import "github.com/stackshy/cloudemu/v2/services/emr/driver"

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

// SetAutoTermination stores (or with nil, removes) a driver.Cluster's policy.
func (s *Mock) SetAutoTermination(clusterID string, p *driver.AutoTerminationPolicy) error {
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

	if p != nil && p.IdleTimeout != nil {
		t := *p.IdleTimeout
		c.IdleTimeout = &t
	}

	return nil
}

// GetAutoTermination returns a driver.Cluster's policy. IdleTimeout is nil when the
// driver.Cluster has none.
func (s *Mock) GetAutoTermination(clusterID string) (driver.AutoTerminationPolicy, error) {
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
