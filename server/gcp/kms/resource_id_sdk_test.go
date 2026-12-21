package kms_test

import (
	"net/http"
	"strings"
	"testing"

	"google.golang.org/api/cloudkms/v1"
)

// badResourceIDs are rejected by Cloud KMS: a space, a slash, a dot, and
// 64 characters (one over the limit).
var badResourceIDs = []string{"bad id", "bad/id", "bad.id", strings.Repeat("a", 64)}

func TestKMSCreateKeyRingRejectsInvalidID(t *testing.T) {
	svc, _ := newKMSService(t)

	for _, id := range badResourceIDs {
		_, err := svc.Projects.Locations.KeyRings.
			Create(testLocationParent, &cloudkms.KeyRing{}).
			KeyRingId(id).Do()
		assertAPICode(t, err, http.StatusBadRequest)
	}
}

func TestKMSCreateKeyRingAcceptsBoundaryIDs(t *testing.T) {
	svc, _ := newKMSService(t)

	for _, id := range []string{"a", "A_b-9", strings.Repeat("a", 63)} {
		_, err := svc.Projects.Locations.KeyRings.
			Create(testLocationParent, &cloudkms.KeyRing{}).
			KeyRingId(id).Do()
		if err != nil {
			t.Fatalf("KeyRings.Create(%q): %v", id, err)
		}
	}
}

func TestKMSCreateCryptoKeyRejectsInvalidID(t *testing.T) {
	svc, _ := newKMSService(t)
	mustKeyRing(t, svc)

	for _, id := range badResourceIDs {
		_, err := svc.Projects.Locations.KeyRings.CryptoKeys.
			Create(testKeyRingName, &cloudkms.CryptoKey{Purpose: "ENCRYPT_DECRYPT"}).
			CryptoKeyId(id).Do()
		assertAPICode(t, err, http.StatusBadRequest)
	}
}
