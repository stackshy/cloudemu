package acr

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
	"github.com/stackshy/cloudemu/v2/services/containerregistry/driver"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRegistryTokens(t *testing.T) {
	ctx := context.Background()
	clock := config.NewFakeClock(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
	m := New(config.NewOptions(config.WithClock(clock)))
	holder := driver.AzureTokenHolder{ObjectID: "oid", AppID: "app", TenantID: "tenant"}

	refresh, err := m.IssueRefreshToken(ctx, holder)
	require.NoError(t, err)
	access, err := m.IssueAccessToken(ctx, holder)
	require.NoError(t, err)

	got, err := m.VerifyRefreshToken(ctx, refresh)
	require.NoError(t, err)
	assert.Equal(t, holder, got)

	got, err = m.VerifyAccessToken(ctx, access)
	require.NoError(t, err)
	assert.Equal(t, holder, got)

	for name, bad := range map[string]string{
		"empty": "", "no parts": "abc", "a refresh token": refresh, "tampered": strings.Replace(access, ".", ".e", 1),
	} {
		_, err := m.VerifyAccessToken(ctx, bad)
		assert.Error(t, err, name)
	}

	// Another registry signs with another key.
	other := New(config.NewOptions(config.WithClock(clock)))
	_, err = other.VerifyAccessToken(ctx, access)
	require.Error(t, err)
	_, err = other.IssueAccessToken(ctx, holder)
	require.NoError(t, err)
	_, err = other.VerifyAccessToken(ctx, access)
	require.Error(t, err)

	clock.Advance(accessTokenTTL)

	_, err = m.VerifyAccessToken(ctx, access)
	require.Error(t, err, "an access token lives 75 minutes")
	_, err = m.VerifyRefreshToken(ctx, refresh)
	require.NoError(t, err)

	clock.Advance(refreshTokenTTL)

	_, err = m.VerifyRefreshToken(ctx, refresh)
	require.Error(t, err)
}

func TestRegistryTokenSurvivesSnapshot(t *testing.T) {
	ctx := context.Background()
	m := New(config.NewOptions())

	token, err := m.IssueRefreshToken(ctx, driver.AzureTokenHolder{ObjectID: "oid"})
	require.NoError(t, err)

	raw, err := snapshottest.Take(ctx, m, snapshot.Options{})
	require.NoError(t, err)

	restored := New(config.NewOptions())
	require.NoError(t, restored.Restore(ctx, raw))

	got, err := restored.VerifyRefreshToken(ctx, token)
	require.NoError(t, err)
	assert.Equal(t, "oid", got.ObjectID)
}
