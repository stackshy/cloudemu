package secretmanager_test

import (
	"testing"
	"time"

	sm "google.golang.org/api/secretmanager/v1"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stretchr/testify/require"
)

func TestCheckUpdateMask(t *testing.T) {
	clock := config.NewFakeClock(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
	svc := newSMService(t, config.WithClock(clock))
	secrets := svc.Projects.Secrets
	created, err := secrets.Create("projects/p", &sm.Secret{
		Replication: &sm.Replication{Automatic: &sm.Automatic{}},
		Topics:      []*sm.Topic{{Name: "projects/p/topics/t"}},
	}).SecretId("s").Do()
	require.NoError(t, err)

	patch := func(mask string, body *sm.Secret) *sm.Secret {
		t.Helper()
		got, err := secrets.Patch(created.Name, body).UpdateMask(mask).Do()
		require.NoError(t, err, mask)
		return got
	}
	body := &sm.Secret{
		Labels:            map[string]string{"a": "b"},
		Annotations:       map[string]string{"note": "value"},
		Rotation:          &sm.Rotation{NextRotationTime: "2026-02-01T00:00:00Z", RotationPeriod: "7200s"},
		VersionDestroyTtl: "86400s",
	}
	got := patch("labels", body)
	require.Equal(t, body.Labels, got.Labels)
	require.Empty(t, got.Annotations)
	got = patch("labels,annotations", body)
	require.Equal(t, body.Annotations, got.Annotations)
	got = patch("rotation.next_rotation_time", body)
	require.NotNil(t, got.Rotation)
	require.Equal(t, body.Rotation.NextRotationTime, got.Rotation.NextRotationTime)
	require.Empty(t, got.Rotation.RotationPeriod)
	got = patch("rotation.rotationPeriod", body)
	require.Equal(t, body.Rotation, got.Rotation)
	got = patch("versionDestroyTtl", body)
	require.Equal(t, body.VersionDestroyTtl, got.VersionDestroyTtl)

	_, err = secrets.Patch(created.Name, &sm.Secret{}).Do()
	requireSMError(t, err, 400, "INVALID_ARGUMENT", "update mask is required")
	stored, err := secrets.Get(created.Name).Do()
	require.NoError(t, err)
	require.Equal(t, got.Etag, stored.Etag)
	require.Equal(t, body.Rotation, stored.Rotation)
}
