package secretmanager_test

import (
	"testing"

	sm "google.golang.org/api/secretmanager/v1"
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
