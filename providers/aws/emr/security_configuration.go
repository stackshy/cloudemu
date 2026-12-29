package emr

import (
	"context"
	"time"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/emr/driver"
)

// CreateSecurityConfiguration stores a new security configuration. A duplicate name or
// missing name/body is rejected with the InvalidRequestException EMR returns.
func (s *Mock) CreateSecurityConfiguration(_ context.Context, name, config string) (time.Time, error) {
	if name == "" {
		return time.Time{}, cerrors.New(cerrors.InvalidArgument, "The security configuration name is required.")
	}

	if config == "" {
		return time.Time{}, cerrors.New(cerrors.InvalidArgument, "The security configuration is required.")
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	now := s.clock.Now().UTC()
	if !s.secConfig.SetIfAbsent(name, &driver.SecurityConfig{Name: name, Config: config, Created: now}) {
		return time.Time{}, cerrors.Newf(cerrors.InvalidArgument, "Security configuration with name '%s' already exists.", name)
	}

	s.secOrder = append(s.secOrder, name)

	return now, nil
}

// DescribeSecurityConfiguration returns a security configuration by name.
func (s *Mock) DescribeSecurityConfiguration(_ context.Context, name string) (*driver.SecurityConfig, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	sc, ok := s.secConfig.Get(name)
	if !ok {
		return nil, secConfigNotFound(name)
	}

	out := *sc

	return &out, nil
}

// DeleteSecurityConfiguration removes a security configuration by name.
func (s *Mock) DeleteSecurityConfiguration(_ context.Context, name string) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	if _, ok := s.secConfig.Get(name); !ok {
		return secConfigNotFound(name)
	}

	s.secConfig.Delete(name)

	for i, n := range s.secOrder {
		if n == name {
			s.secOrder = append(s.secOrder[:i], s.secOrder[i+1:]...)

			break
		}
	}

	return nil
}

// ListSecurityConfigurations returns configuration summaries newest-first.
func (s *Mock) ListSecurityConfigurations(_ context.Context) ([]driver.SecurityConfigurationSummary, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	out := make([]driver.SecurityConfigurationSummary, 0, len(s.secOrder))

	for i := len(s.secOrder) - 1; i >= 0; i-- {
		sc, ok := s.secConfig.Get(s.secOrder[i])
		if !ok || sc == nil {
			continue
		}

		out = append(out, driver.SecurityConfigurationSummary{Name: sc.Name, Created: sc.Created})
	}

	return out, nil
}

// secConfigNotFound builds the InvalidRequestException EMR returns for an
// unknown security configuration. terraform-provider-aws matches the
// "does not exist" phrasing to treat a delete of a missing config as a no-op.
func secConfigNotFound(name string) error {
	return cerrors.Newf(cerrors.InvalidArgument,
		"Security configuration with name '%s' does not exist.", name)
}
