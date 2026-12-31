package secretmanager_test

import (
	"testing"

	sm "google.golang.org/api/secretmanager/v1"
)

func TestCheckUpdateMask(t *testing.T) {
	svc := newSMService(t)

	// A rotation is only valid on a secret with a topic.
	if _, err := svc.Projects.Secrets.Create("projects/p", &sm.Secret{
		Replication: &sm.Replication{Automatic: &sm.Automatic{}},
		Topics:      []*sm.Topic{{Name: "projects/p/topics/t"}},
	}).SecretId("s").Do(); err != nil {
		t.Fatalf("create secret: %v", err)
	}

	const name = "projects/p/secrets/s"

	patch := func(mask string) error {
		_, err := svc.Projects.Secrets.Patch(name, &sm.Secret{Labels: map[string]string{"a": "b"}}).UpdateMask(mask).Do()
		return err
	}

	ok := []string{
		"labels",
		"labels,annotations",
		"customerManagedEncryption",
		"rotation.next_rotation_time",
		"rotation.rotationPeriod",
		"customerManagedEncryption.kmsKeyName",
		"versionDestroyTtl",
	}
	for _, m := range ok {
		if err := patch(m); err != nil {
			t.Errorf("mask %q: unexpected error %v", m, err)
		}
	}

	bad := []string{"", "replication", "labels,replication", "name", "labels.foo", "rotation.foo"}
	for _, m := range bad {
		if err := patch(m); !isHTTPStatus(err, 400) {
			t.Errorf("mask %q: want 400, got %v", m, err)
		}
	}
}
