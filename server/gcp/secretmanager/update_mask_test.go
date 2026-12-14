package secretmanager

import "testing"

func TestCheckUpdateMask(t *testing.T) {
	ok := []string{
		"labels",
		"labels,annotations",
		"customerManagedEncryption",
		"rotation.next_rotation_time",
		"versionDestroyTtl",
	}
	for _, m := range ok {
		if msg := checkUpdateMask(m); msg != "" {
			t.Errorf("mask %q: unexpected error %q", m, msg)
		}
	}

	bad := []string{"", "replication", "labels,replication", "name"}
	for _, m := range bad {
		if msg := checkUpdateMask(m); msg == "" {
			t.Errorf("mask %q: expected an error", m)
		}
	}
}
