package secretmanager_test

import (
	"strings"
	"testing"
	"time"

	sm "google.golang.org/api/secretmanager/v1"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stretchr/testify/require"
)

func TestCreateSecretRejectsInvalidID(t *testing.T) {
	svc := newSMService(t)

	for _, id := range []string{"bad.id", "has space", "slash/id"} {
		_, err := svc.Projects.Secrets.Create("projects/p", &sm.Secret{
			Replication: &sm.Replication{Automatic: &sm.Automatic{}},
		}).SecretId(id).Do()
		if !isHTTPStatus(err, 400) {
			t.Errorf("create %q: want 400, got %v", id, err)
		}
	}

	if _, err := svc.Projects.Secrets.Create("projects/p", &sm.Secret{
		Replication: &sm.Replication{Automatic: &sm.Automatic{}},
	}).SecretId("good_id-1").Do(); err != nil {
		t.Fatalf("create valid id: %v", err)
	}
}

func TestPatchSecretUpdateMask(t *testing.T) {
	svc := newSMService(t)
	createScopedSecret(t, svc, "projects/p", "s", "v")

	name := "projects/p/secrets/s"

	// No mask is rejected.
	if _, err := svc.Projects.Secrets.Patch(name, &sm.Secret{Labels: map[string]string{"a": "b"}}).Do(); !isHTTPStatus(err, 400) {
		t.Errorf("patch without mask: want 400, got %v", err)
	}

	// Replication is immutable.
	if _, err := svc.Projects.Secrets.Patch(name, &sm.Secret{
		Replication: &sm.Replication{Automatic: &sm.Automatic{}},
	}).UpdateMask("replication").Do(); !isHTTPStatus(err, 400) {
		t.Errorf("patch replication: want 400, got %v", err)
	}

	got, err := svc.Projects.Secrets.Patch(name, &sm.Secret{Labels: map[string]string{"a": "b"}}).UpdateMask("labels").Do()
	if err != nil || got.Labels["a"] != "b" {
		t.Fatalf("patch labels: %v %v", got, err)
	}
}

func TestRegionalSecrets(t *testing.T) {
	svc := newSMService(t)

	const parent = "projects/p/locations/us-central1"

	created, err := svc.Projects.Locations.Secrets.Create(parent, &sm.Secret{Labels: map[string]string{"k": "v"}}).SecretId("rs").Do()
	if err != nil {
		t.Fatalf("create regional: %v", err)
	}

	if created.Name != parent+"/secrets/rs" || created.Replication != nil {
		t.Fatalf("regional secret = %q replication %v", created.Name, created.Replication)
	}

	ver, err := svc.Projects.Locations.Secrets.AddVersion(created.Name, &sm.AddSecretVersionRequest{
		Payload: &sm.SecretPayload{Data: encode("x")},
	}).Do()
	if err != nil || ver.Name != created.Name+"/versions/1" {
		t.Fatalf("add regional version: %v %v", ver, err)
	}

	acc, err := svc.Projects.Locations.Secrets.Versions.Access(created.Name + "/versions/latest").Do()
	if err != nil || acc.Payload == nil {
		t.Fatalf("access regional: %v", err)
	}

	// Regional and global namespaces are separate.
	if _, err := svc.Projects.Secrets.Get("projects/p/secrets/rs").Do(); !isHTTPStatus(err, 404) {
		t.Errorf("global get of regional secret: want 404, got %v", err)
	}

	list, err := svc.Projects.Locations.Secrets.List(parent).Do()
	if err != nil || len(list.Secrets) != 1 {
		t.Fatalf("list regional: %v %v", list, err)
	}

	if _, err := svc.Projects.Locations.Secrets.Delete(created.Name).Do(); err != nil {
		t.Fatalf("delete regional: %v", err)
	}
}

// TestPatchSecretNestedMask: a map entry is not a field mask path, so it is
// rejected and changes nothing; a message subfield is applied (GCP-217).
func TestPatchSecretNestedMask(t *testing.T) {
	svc := newSMService(t, config.WithClock(config.NewFakeClock(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))))

	const (
		location = "projects/p/locations/us-central1"
		key      = "projects/p/locations/us-central1/keyRings/r/cryptoKeys/k"
	)

	created, err := svc.Projects.Locations.Secrets.Create(location, &sm.Secret{
		Labels: map[string]string{"a": "1"}, Topics: []*sm.Topic{{Name: "projects/p/topics/t"}},
	}).SecretId("s").Do()
	if err != nil {
		t.Fatalf("create: %v", err)
	}

	body := &sm.Secret{
		Labels:                    map[string]string{"foo": "bar"},
		Annotations:               map[string]string{"foo": "bar"},
		VersionAliases:            map[string]string{"foo": "1"},
		Rotation:                  &sm.Rotation{NextRotationTime: "2098-01-01T00:00:00Z"},
		CustomerManagedEncryption: &sm.CustomerManagedEncryption{KmsKeyName: key},
	}

	for _, mask := range []string{
		"labels.foo", "annotations.foo", "versionAliases.foo", "version_aliases.foo", "topics.name", "ttl.seconds",
		"rotation.foo", "customerManagedEncryption.foo", "labels,labels.foo", "replication", "labels,replication", "name",
	} {
		_, err := svc.Projects.Locations.Secrets.Patch(created.Name, body).UpdateMask(mask).Do()
		requireSMError(t, err, 400, "INVALID_ARGUMENT", mask[strings.LastIndex(mask, ",")+1:])
	}

	got, err := svc.Projects.Locations.Secrets.Get(created.Name).Do()
	if err != nil || got.Etag != created.Etag || got.Labels["a"] != "1" {
		t.Fatalf("rejected masks changed the secret: %+v %v", got, err)
	}

	for _, mask := range []string{"customerManagedEncryption", "customerManagedEncryption.kmsKeyName", "customer_managed_encryption.kms_key_name"} {
		got, err = svc.Projects.Locations.Secrets.Patch(created.Name, body).UpdateMask(mask).Do()
		if err != nil || got.CustomerManagedEncryption == nil || got.CustomerManagedEncryption.KmsKeyName != key {
			t.Errorf("mask %q: key not applied: %+v %v", mask, got, err)
		}

		cleared, err := svc.Projects.Locations.Secrets.Patch(created.Name, &sm.Secret{}).UpdateMask(mask).Do()
		require.NoError(t, err, mask)
		require.Nil(t, cleared.CustomerManagedEncryption, mask)
		stored, err := svc.Projects.Locations.Secrets.Get(created.Name).Do()
		require.NoError(t, err)
		require.Nil(t, stored.CustomerManagedEncryption, mask)
	}

	got, err = svc.Projects.Locations.Secrets.Patch(created.Name, body).UpdateMask("rotation.nextRotationTime").Do()
	if err != nil || got.Rotation == nil || got.Rotation.NextRotationTime != body.Rotation.NextRotationTime {
		t.Errorf("rotation.nextRotationTime: %+v %v", got, err)
	}
}

// TestSecretKeyIsRegionalOnly: customerManagedEncryption on the secret itself
// needs a regional secret and a key in its location (GCP-218).
func TestSecretKeyIsRegionalOnly(t *testing.T) {
	svc := newSMService(t)
	createScopedSecret(t, svc, "projects/p", "s", "v")

	const location = "projects/p/locations/us-central1"

	withKey := func(keyLocation string) *sm.Secret {
		return &sm.Secret{CustomerManagedEncryption: &sm.CustomerManagedEncryption{
			KmsKeyName: "projects/p/locations/" + keyLocation + "/keyRings/r/cryptoKeys/k",
		}}
	}

	global := withKey("us-central1")
	global.Replication = &sm.Replication{Automatic: &sm.Automatic{}}

	const globalMessage = "customerManagedEncryption applies only to regional secrets"
	const regionalMessage = `must be a crypto key in location "us-central1"`
	_, err := svc.Projects.Secrets.Create("projects/p", global).SecretId("g").Do()
	requireSMError(t, err, 400, "INVALID_ARGUMENT", globalMessage)

	before, err := svc.Projects.Secrets.Get("projects/p/secrets/s").Do()
	require.NoError(t, err)
	_, err = svc.Projects.Secrets.Patch(before.Name, withKey("us-central1")).UpdateMask("customerManagedEncryption").Do()
	requireSMError(t, err, 400, "INVALID_ARGUMENT", globalMessage)
	after, err := svc.Projects.Secrets.Get(before.Name).Do()
	require.NoError(t, err)
	require.Equal(t, before.Etag, after.Etag)
	require.Nil(t, after.CustomerManagedEncryption)

	regional := svc.Projects.Locations.Secrets
	_, err = regional.Create(location, withKey("europe-west1")).SecretId("r").Do()
	requireSMError(t, err, 400, "INVALID_ARGUMENT", regionalMessage)

	created, err := regional.Create(location, withKey("us-central1")).SecretId("r").Do()
	require.NoError(t, err)
	require.Equal(t, withKey("us-central1").CustomerManagedEncryption, created.CustomerManagedEncryption)

	_, err = regional.Patch(created.Name, withKey("asia-east1")).UpdateMask("customerManagedEncryption").Do()
	requireSMError(t, err, 400, "INVALID_ARGUMENT", regionalMessage)
	after, err = regional.Get(created.Name).Do()
	require.NoError(t, err)
	require.Equal(t, created.Etag, after.Etag)
	require.Equal(t, created.CustomerManagedEncryption, after.CustomerManagedEncryption)
}

func TestSDKVersionAliasRules(t *testing.T) {
	svc := newSMService(t)
	name := mustCreateSecret(t, svc, "bad-alias")
	for _, tc := range []struct{ alias, target, message string }{
		{"new", "1", `invalid version alias "new"`},
		{"LATEST", "1", `invalid version alias "LATEST"`},
		{"prod", "01", `must point to a version number, got "01"`},
		{"prod", "+1", `must point to a version number, got "+1"`},
	} {
		_, err := svc.Projects.Secrets.Patch(name, &sm.Secret{
			VersionAliases: map[string]string{tc.alias: tc.target},
		}).UpdateMask("versionAliases").Do()
		requireSMError(t, err, 400, "INVALID_ARGUMENT", tc.message)
	}
}
