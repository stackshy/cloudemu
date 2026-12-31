package secretmanager

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/drivertest"
	"github.com/stackshy/cloudemu/v2/services/scope"
	"github.com/stackshy/cloudemu/v2/services/secrets/driver"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func newClockMock() (*Mock, *config.FakeClock) {
	clock := config.NewFakeClock(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))

	return New(config.NewOptions(config.WithClock(clock), config.WithProjectID("p"))), clock
}

func TestCreateRejectsInvalidMetadata(t *testing.T) {
	topics := []string{"projects/p/topics/t"}
	manyLabels := map[string]string{}

	for i := range maxLabels + 1 {
		manyLabels["k"+strings.Repeat("x", i%50)+string(rune('a'+i%26))] = "v"
	}

	cases := map[string]driver.SecretConfig{
		"label key uppercase":  {Tags: map[string]string{"BAD": "x"}},
		"label value":          {Tags: map[string]string{"k": "A B"}},
		"too many labels":      {Tags: manyLabels},
		"annotation key":       {Annotations: map[string]string{"-x": "y"}},
		"annotation size":      {Annotations: map[string]string{"k": strings.Repeat("v", maxAnnotationBytes)}},
		"ttl negative":         {TTL: "-5s"},
		"ttl unit":             {TTL: "1h"},
		"ttl zero":             {TTL: "0s"},
		"ttl and expireTime":   {TTL: "10s", ExpireTime: "2027-01-01T00:00:00Z"},
		"expireTime past":      {ExpireTime: "2000-01-01T00:00:00Z"},
		"topic name":           {Topics: []string{"junk"}},
		"alias latest":         {VersionAliases: map[string]string{"latest": "1"}},
		"alias start":          {VersionAliases: map[string]string{"1a": "1"}},
		"alias target":         {VersionAliases: map[string]string{"prod": "x"}},
		"destroy ttl short":    {VersionDestroyTTL: "60s"},
		"rotation no topics":   {Rotation: &driver.GCPRotation{NextRotationTime: "2026-02-01T00:00:00Z"}},
		"rotation period low":  {Topics: topics, Rotation: &driver.GCPRotation{RotationPeriod: "1s"}},
		"rotation no next":     {Topics: topics, Rotation: &driver.GCPRotation{RotationPeriod: "3600s"}},
		"rotation next soon":   {Topics: topics, Rotation: &driver.GCPRotation{NextRotationTime: "2026-01-01T00:01:00Z"}},
		"replica empty":        {Replication: &driver.GCPReplication{UserManaged: []driver.GCPReplica{{}}}},
		"replica duplicate":    {Replication: &driver.GCPReplication{UserManaged: []driver.GCPReplica{{Location: "a"}, {Location: "a"}}}},
		"automatic cmek":       {Replication: &driver.GCPReplication{Automatic: true, AutomaticKMSKeyName: "key"}},
		"replica cmek region":  {Replication: &driver.GCPReplication{UserManaged: []driver.GCPReplica{{Location: "us-east1", KMSKeyName: "projects/p/locations/global/keyRings/r/cryptoKeys/k"}}}},
		"regional cmek format": {KMSKeyID: "nope"},
	}

	for name, cfg := range cases {
		t.Run(name, func(t *testing.T) {
			m, _ := newClockMock()
			cfg.Name = "s"
			_, err := m.CreateSecret(context.Background(), cfg, nil)
			assert.True(t, cerrors.IsInvalidArgument(err), "got %v", err)
		})
	}
}

func TestPayloadRules(t *testing.T) {
	m, _ := newClockMock()
	ctx := context.Background()
	_, err := m.CreateSecret(ctx, driver.SecretConfig{Name: "s"}, nil)
	require.NoError(t, err)

	for _, value := range [][]byte{nil, make([]byte, maxPayloadBytes+1)} {
		_, err = m.PutSecretValue(ctx, "s", value)
		assert.True(t, cerrors.IsInvalidArgument(err), "len %d: %v", len(value), err)
	}

	zero := int64(0)
	_, err = m.AddSecretVersion(ctx, "s", []byte("x"), &zero)
	assert.True(t, cerrors.IsInvalidArgument(err), "explicit zero checksum must be verified: %v", err)

	v, err := m.PutSecretValue(ctx, "s", make([]byte, maxPayloadBytes))
	require.NoError(t, err)
	assert.False(t, v.ClientSpecifiedChecksum)

	_, err = m.GetSecretValue(ctx, "s", "9")
	assert.True(t, cerrors.IsNotFound(err))
}

func TestExpiryDeletesSecret(t *testing.T) {
	m, clock := newClockMock()
	ctx := context.Background()
	_, err := m.CreateSecret(ctx, driver.SecretConfig{Name: "s", TTL: "60s"}, []byte("v"))
	require.NoError(t, err)

	clock.Advance(61 * time.Second)

	list, err := m.ListSecrets(ctx)
	require.NoError(t, err)
	assert.Empty(t, list)

	_, err = m.GetSecret(ctx, "s")
	assert.True(t, cerrors.IsNotFound(err))

	_, err = m.CreateSecret(ctx, driver.SecretConfig{Name: "s"}, nil)
	require.NoError(t, err)
}

func TestDelayedDestruction(t *testing.T) {
	m, clock := newClockMock()
	ctx := context.Background()
	_, err := m.CreateSecret(ctx, driver.SecretConfig{Name: "s", VersionDestroyTTL: "86400s"}, []byte("v"))
	require.NoError(t, err)

	v, err := m.DestroySecretVersion(ctx, "s", "1", "")
	require.NoError(t, err)
	assert.Equal(t, driver.VersionDisabled, v.State)
	assert.NotEmpty(t, v.ScheduledDestroyTime)

	// Enabling cancels the schedule.
	v, err = m.EnableSecretVersion(ctx, "s", "1", "")
	require.NoError(t, err)
	assert.Empty(t, v.ScheduledDestroyTime)

	_, err = m.DestroySecretVersion(ctx, "s", "1", "")
	require.NoError(t, err)

	clock.Advance(25 * time.Hour)

	v, err = m.GetSecretVersion(ctx, "s", "1")
	require.NoError(t, err)
	assert.Equal(t, driver.VersionDestroyed, v.State)
}

func TestPatchValidatesAndIsAtomic(t *testing.T) {
	m, clock := newClockMock()
	ctx := context.Background()
	_, err := m.CreateSecret(ctx, driver.SecretConfig{
		Name:     "s",
		Topics:   []string{"projects/p/topics/t"},
		Rotation: &driver.GCPRotation{RotationPeriod: "3600s", NextRotationTime: "2026-01-02T00:00:00Z"},
	}, nil)
	require.NoError(t, err)

	_, err = m.PatchSecret(ctx, "s", driver.GCPSecretPatch{
		SetAnnotations: true, Annotations: map[string]string{"a": "b"},
		SetLabels: true, Labels: map[string]string{"BAD": "x"},
	})
	assert.True(t, cerrors.IsInvalidArgument(err))

	got, err := m.GetSecret(ctx, "s")
	require.NoError(t, err)
	assert.Empty(t, got.Annotations, "a rejected patch changes nothing")

	_, err = m.PatchSecret(ctx, "s", driver.GCPSecretPatch{SetTopics: true})
	assert.True(t, cerrors.IsInvalidArgument(err), "rotation needs topics")

	got, err = m.PatchSecret(ctx, "s", driver.GCPSecretPatch{
		SetRotationPeriod: true, Rotation: &driver.GCPRotation{RotationPeriod: "7200s"},
	})
	require.NoError(t, err)
	assert.Equal(t, "2026-01-02T00:00:00Z", got.Rotation.NextRotationTime)

	// A passed nextRotationTime does not block unrelated updates.
	clock.Advance(48 * time.Hour)
	_, err = m.PatchSecret(ctx, "s", driver.GCPSecretPatch{SetLabels: true, Labels: map[string]string{"a": "b"}})
	require.NoError(t, err)
}

func TestIAMMemberValidation(t *testing.T) {
	m, _ := newClockMock()
	ctx := context.Background()
	_, err := m.CreateSecret(ctx, driver.SecretConfig{Name: "s"}, nil)
	require.NoError(t, err)

	set := func(member string) error {
		_, err := m.SetSecretIAMPolicy(ctx, "s", driver.GCPIAMPolicy{
			Bindings: []driver.GCPIAMBinding{{Role: "roles/viewer", Members: []string{member}}},
		})

		return err
	}

	for _, bad := range []string{"bogus", "user:", "robot:x", "principal:x"} {
		assert.True(t, cerrors.IsInvalidArgument(set(bad)), bad)
	}

	for _, good := range []string{"allUsers", "serviceAccount:a@p.iam.gserviceaccount.com", "deleted:user:a@b.c?uid=1"} {
		assert.NoError(t, set(good), good)
	}
}

// TestIAMPolicyValidation covers the version and role rules of
// https://cloud.google.com/iam/docs/reference/rest/v1/Policy (GCP-226).
func TestIAMPolicyValidation(t *testing.T) {
	m, _ := newClockMock()
	ctx := context.Background()
	_, err := m.CreateSecret(ctx, driver.SecretConfig{Name: "s"}, nil)
	require.NoError(t, err)

	set := func(version int, role string) error {
		_, err := m.SetSecretIAMPolicy(ctx, "s", driver.GCPIAMPolicy{
			Version:  version,
			Bindings: []driver.GCPIAMBinding{{Role: role, Members: []string{"user:a@example.com"}}},
		})

		return err
	}

	for _, version := range []int{-1, 2, 4, 99} {
		err := set(version, "roles/viewer")
		assert.True(t, cerrors.IsInvalidArgument(err), "version %d: %v", version, err)
	}

	for _, role := range []string{"", "viewer", "roles/", "projects/p/roles/", "folders/1/roles/r"} {
		err := set(1, role)
		assert.True(t, cerrors.IsInvalidArgument(err), "role %q: %v", role, err)
	}

	got, err := m.GetSecretIAMPolicy(ctx, "s")
	require.NoError(t, err)
	assert.Empty(t, got.Bindings, "a rejected policy is not stored")

	for _, version := range []int{0, 1, 3} {
		assert.NoError(t, set(version, "roles/secretmanager.secretAccessor"), "version %d", version)
	}

	for _, role := range []string{"projects/p/roles/custom", "organizations/123/roles/custom"} {
		assert.NoError(t, set(1, role), role)
	}
}

// TestNotFoundNamesTheResource proves the error carries the resource name of
// the request, not the store scope (GCP-224).
func TestNotFoundNamesTheResource(t *testing.T) {
	m, _ := newClockMock()

	for project, want := range map[string]string{
		"p":             "Secret [projects/p/secrets/x] not found.",
		"p@us-central1": "Secret [projects/p/locations/us-central1/secrets/x] not found.",
	} {
		ctx := scope.WithProject(t.Context(), project)
		_, get := m.GetSecret(ctx, "x")
		_, getPolicy := m.GetSecretIAMPolicy(ctx, "x")
		_, setPolicy := m.SetSecretIAMPolicy(ctx, "x", driver.GCPIAMPolicy{})
		_, permissions := m.TestSecretIAMPermissions(ctx, "x", nil)

		for _, err := range []error{get, getPolicy, setPolicy, permissions} {
			assert.True(t, cerrors.IsNotFound(err), "%v", err)
			assert.Equal(t, want, cerrors.Message(err))
		}
	}
}

// TestVersionAliasRules: "latest" and "new" are reserved in any letter case,
// and a target is a plain version number (GCP-220).
func TestVersionAliasRules(t *testing.T) {
	m, _ := newClockMock()
	ctx := context.Background()
	_, err := m.CreateSecret(ctx, driver.SecretConfig{Name: "s"}, nil)
	require.NoError(t, err)

	set := func(alias, version string) error {
		_, err := m.PatchSecret(ctx, "s", driver.GCPSecretPatch{
			SetVersionAliases: true, VersionAliases: map[string]string{alias: version},
		})

		return err
	}

	for _, alias := range []string{"latest", "Latest", "LATEST", "new", "New", "NEW"} {
		assert.True(t, cerrors.IsInvalidArgument(set(alias, "1")), alias)
	}

	for _, version := range []string{"01", "+1", "0", "-1", ""} {
		assert.True(t, cerrors.IsInvalidArgument(set("prod", version)), version)
	}

	for _, alias := range []string{"prod", "newest", "latest-1"} {
		assert.NoError(t, set(alias, "10"), alias)
	}
}

// TestSecretKeyLocation: the secret's own CMEK key is for regional secrets and
// must be in the secret's location (GCP-218).
func TestSecretKeyLocation(t *testing.T) {
	const key = "projects/p/locations/us-central1/keyRings/r/cryptoKeys/k"

	m, _ := newClockMock()
	global := context.Background()
	regional := scope.WithProject(global, "p@us-central1")
	elsewhere := scope.WithProject(global, "p@europe-west1")

	for name, ctx := range map[string]context.Context{"global": global, "other location": elsewhere} {
		_, err := m.CreateSecret(ctx, driver.SecretConfig{Name: "s", KMSKeyID: key}, nil)
		assert.True(t, cerrors.IsInvalidArgument(err), "create %s: %v", name, err)

		_, err = m.CreateSecret(ctx, driver.SecretConfig{Name: "s"}, nil)
		require.NoError(t, err)

		_, err = m.PatchSecret(ctx, "s", driver.GCPSecretPatch{SetKMSKeyName: true, KMSKeyName: key})
		assert.True(t, cerrors.IsInvalidArgument(err), "patch %s: %v", name, err)

		got, err := m.GetSecret(ctx, "s")
		require.NoError(t, err)
		assert.Empty(t, got.KMSKeyID, name)
	}

	_, err := m.CreateSecret(regional, driver.SecretConfig{Name: "s", KMSKeyID: key}, nil)
	require.NoError(t, err)

	got, err := m.PatchSecret(regional, "s", driver.GCPSecretPatch{SetKMSKeyName: true})
	require.NoError(t, err, "clearing the key")
	assert.Empty(t, got.KMSKeyID)
}

func TestRefuseReplication(t *testing.T) {
	create := func(r *driver.GCPReplication) func() error {
		return func() error {
			_, err := New(config.NewOptions()).CreateSecret(t.Context(), driver.SecretConfig{Name: "s", Replication: r}, nil)

			return err
		}
	}

	drivertest.RunRefusals(t, []drivertest.Refusal{
		{
			Name: "neither", Reason: "invalidArgument", Message: "replication must specify automatic or userManaged",
			Call: create(&driver.GCPReplication{}),
		},
		{
			Name: "no replica", Reason: "invalidArgument", Message: "userManaged replication requires at least one replica",
			Call: create(&driver.GCPReplication{UserManaged: []driver.GCPReplica{}}),
		},
	})
}

func TestCheckSecretMask(t *testing.T) {
	m := newTestMock()

	for _, mask := range []string{
		"labels", "labels,annotations", "customerManagedEncryption", "rotation.next_rotation_time", "versionDestroyTtl",
		"rotation.nextRotationTime", "rotation.rotationPeriod", "rotation.rotation_period",
		"customerManagedEncryption.kmsKeyName", "customer_managed_encryption.kms_key_name",
	} {
		if err := m.CheckSecretMask(t.Context(), mask); err != nil {
			t.Errorf("mask %q: unexpected error %v", mask, err)
		}
	}

	for _, mask := range []string{
		"", "replication", "labels,replication", "name", "labels.foo", "rotation.foo", "topics.name",
		"versionAliases.prod", "customerManagedEncryption.foo", "rotation.nextRotationTime.seconds",
	} {
		if err := m.CheckSecretMask(t.Context(), mask); !cerrors.IsInvalidArgument(err) {
			t.Errorf("mask %q: err = %v, want InvalidArgument", mask, err)
		}
	}
}

func TestGetSecretLocation(t *testing.T) {
	m := newTestMock()

	if l, err := m.GetSecretLocation(t.Context(), "us-central1"); err != nil || l.DisplayName != "Iowa" {
		t.Errorf("location = %v, %v", l, err)
	}

	if _, err := m.GetSecretLocation(t.Context(), "none"); !cerrors.IsNotFound(err) {
		t.Errorf("missing location = %v, want NotFound", err)
	}
}

func TestCreateSecretRequiresReplication(t *testing.T) {
	m := newTestMock()

	_, err := m.CreateSecret(t.Context(), driver.SecretConfig{Name: "s", RequireReplication: true}, nil)
	if !cerrors.IsInvalidArgument(err) || cerrors.Message(err) != "replication is required" {
		t.Fatalf("create without replication = %v", err)
	}

	if _, err := m.GetSecret(t.Context(), "s"); !cerrors.IsNotFound(err) {
		t.Fatalf("a refused create stored the secret: %v", err)
	}
}

func TestListSecretLocationsFiltered(t *testing.T) {
	m, _ := newClockMock()
	ctx := scope.WithProject(t.Context(), "other")
	all, err := m.ListSecretLocations(ctx)
	require.NoError(t, err)
	require.NotEmpty(t, all)
	unfiltered, err := m.ListSecretLocationsFiltered(ctx, "")
	require.NoError(t, err)
	assert.Equal(t, all, unfiltered)

	for _, filter := range []string{
		"location_id=us-central1", "displayName=IOWA", "name=projects/other/locations/us-central1",
	} {
		got, err := m.ListSecretLocationsFiltered(ctx, filter)
		require.NoError(t, err)
		assert.Equal(t, []driver.GCPLocation{{ID: "us-central1", DisplayName: "Iowa"}}, got, filter)
	}
	none, err := m.ListSecretLocationsFiltered(ctx, "name=projects/p/locations/us-central1")
	require.NoError(t, err)
	assert.Empty(t, none)
	_, err = m.ListSecretLocationsFiltered(ctx, "((")
	assert.True(t, cerrors.IsInvalidArgument(err), "%v", err)
}
