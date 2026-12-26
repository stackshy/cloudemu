package secretmanager

import (
	"context"
	"testing"
	"time"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/secrets/driver"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestPurgeKeepsRecreatedSecret(t *testing.T) {
	m, clock := newClockMock()
	ctx := context.Background()
	_, err := m.CreateSecret(ctx, driver.SecretConfig{Name: "s", TTL: "60s"}, nil)
	require.NoError(t, err)

	clock.Advance(time.Hour)

	_, err = m.CreateSecret(ctx, driver.SecretConfig{Name: "s"}, nil)
	require.NoError(t, err)

	// A late settle by a reader that saw the old secret leaves the new one.
	_, ok := m.settle(m.key(ctx, "s"))
	assert.True(t, ok)

	_, err = m.GetSecret(ctx, "s")
	require.NoError(t, err)

	err = m.DeleteSecretWithEtag(ctx, "s", "stale")
	var pre *driver.GCPSecretPreconditionError
	require.ErrorAs(t, err, &pre)
	require.NoError(t, m.DeleteSecret(ctx, "s"))
	assert.True(t, cerrors.IsNotFound(m.DeleteSecret(ctx, "s")))
}

func TestDestroyTimeIsTheScheduledTime(t *testing.T) {
	m, clock := newClockMock()
	ctx := context.Background()
	_, err := m.CreateSecret(ctx, driver.SecretConfig{Name: "s", VersionDestroyTTL: "86400s"}, []byte("v"))
	require.NoError(t, err)

	v, err := m.DestroySecretVersion(ctx, "s", "1", "")
	require.NoError(t, err)

	clock.Advance(100 * time.Hour)

	got, err := m.GetSecretVersion(ctx, "s", "1")
	require.NoError(t, err)
	assert.Equal(t, v.ScheduledDestroyTime, got.DestroyTime)
}

func TestRotationAdvancesWithClock(t *testing.T) {
	m, clock := newClockMock()
	ctx := context.Background()
	_, err := m.CreateSecret(ctx, driver.SecretConfig{
		Name:     "s",
		Topics:   []string{"projects/p/topics/t"},
		Rotation: &driver.GCPRotation{RotationPeriod: "3600s", NextRotationTime: "2026-01-01T01:00:00Z"},
	}, nil)
	require.NoError(t, err)

	// 2h59m: one minute short of the next rotation.
	clock.Advance(179 * time.Minute)

	got, err := m.GetSecret(ctx, "s")
	require.NoError(t, err)
	assert.Equal(t, "2026-01-01T03:00:00Z", got.Rotation.NextRotationTime)

	got, err = m.PatchSecret(ctx, "s", driver.GCPSecretPatch{
		SetRotationPeriod: true, Rotation: &driver.GCPRotation{RotationPeriod: "7200s"},
	})
	require.NoError(t, err)
	assert.Equal(t, "7200s", got.Rotation.RotationPeriod)
	assert.Equal(t, "2026-01-01T03:00:00Z", got.Rotation.NextRotationTime)
}
