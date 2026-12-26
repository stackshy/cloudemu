package secretmanager

import "testing"

func TestCheckUpdateMask(t *testing.T) {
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
		if msg := checkUpdateMask(m); msg != "" {
			t.Errorf("mask %q: unexpected error %q", m, msg)
		}
	}

	bad := []string{"", "replication", "labels,replication", "name", "labels.foo", "rotation.foo"}
	for _, m := range bad {
		if msg := checkUpdateMask(m); msg == "" {
			t.Errorf("mask %q: expected an error", m)
		}
	}
}
