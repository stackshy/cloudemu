package redshift

import (
	"context"
	"time"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	rdbdriver "github.com/stackshy/cloudemu/v2/services/relationaldb/driver"
)

// GetClusterCredentials defaults. DurationSeconds is clamped to [900, 3600]
// with a 900-second default, matching the real Redshift API.
const (
	defaultCredentialDurationSecs = 900
	minCredentialDurationSecs     = 900
	maxCredentialDurationSecs     = 3600
	iamDBUserPrefix               = "IAM:"
	synthesizedDBPassword         = "cloudemu-temporary-credential" //nolint:gosec // not a real secret; auth is not enforced
)

// GetClusterCredentials issues temporary database credentials for an existing
// cluster. They expire DurationSeconds after now on the provider clock.
func (m *Mock) GetClusterCredentials(
	_ context.Context, in rdbdriver.ClusterCredentialsInput,
) (*rdbdriver.ClusterCredentials, error) {
	m.mu.RLock()
	_, ok := m.clusters.Get(in.ClusterID)
	m.mu.RUnlock()

	if !ok {
		return nil, cerrors.Newf(cerrors.NotFound, "Redshift cluster %q not found", in.ClusterID)
	}

	duration := in.DurationSeconds
	if duration == 0 {
		duration = defaultCredentialDurationSecs
	}

	duration = min(max(duration, minCredentialDurationSecs), maxCredentialDurationSecs)

	return &rdbdriver.ClusterCredentials{
		DBUser:     iamDBUserPrefix + in.DBUser,
		DBPassword: synthesizedDBPassword,
		Expiration: m.opts.Clock.Now().UTC().Add(time.Duration(duration) * time.Second),
	}, nil
}
