package redshift

import (
	"context"
	"testing"
	"time"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	rdbdriver "github.com/stackshy/cloudemu/v2/services/relationaldb/driver"
)

// TestClusterCredentialsExpirationUsesClock: credentials expire the clamped
// DurationSeconds after now on the provider clock.
func TestClusterCredentialsExpirationUsesClock(t *testing.T) {
	m := newTestMock()
	ctx := context.Background()
	now := time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC)

	_, err := m.CreateCluster(ctx, rdbdriver.ClusterConfig{ID: "warehouse"})
	requireNoError(t, err)

	cases := []struct {
		duration int
		want     time.Duration
	}{
		{0, 900 * time.Second},
		{60, 900 * time.Second},
		{1800, 1800 * time.Second},
		{7200, 3600 * time.Second},
	}

	for _, c := range cases {
		creds, cerr := m.GetClusterCredentials(ctx, rdbdriver.ClusterCredentialsInput{
			ClusterID: "warehouse", DBUser: "alice", DurationSeconds: c.duration,
		})
		requireNoError(t, cerr)

		if creds.DBUser != "IAM:alice" || !creds.Expiration.Equal(now.Add(c.want)) {
			t.Fatalf("duration %d: user %q expires %v, want IAM:alice at %v", c.duration, creds.DBUser, creds.Expiration, now.Add(c.want))
		}
	}

	if _, err := m.GetClusterCredentials(ctx, rdbdriver.ClusterCredentialsInput{ClusterID: "ghost"}); !cerrors.IsNotFound(err) {
		t.Fatalf("unknown cluster err = %v, want NotFound", err)
	}
}
