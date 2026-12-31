package iam

import (
	"crypto/x509"
	"encoding/pem"
	"testing"

	"github.com/stackshy/cloudemu/v2/services/iam/driver"
)

func TestNewServiceAccountKeyMaterial(t *testing.T) {
	m := New(nil)

	keyID, privPEM, stored, err := m.NewServiceAccountKeyMaterial(driver.GCPKeyAlgRSA2048, "USER_MANAGED")
	if err != nil {
		t.Fatal(err)
	}

	if len(keyID) != 2*keyIDBytes {
		t.Errorf("key id %q", keyID)
	}

	client, _ := pem.Decode([]byte(privPEM))
	kept, _ := pem.Decode([]byte(stored))

	if client == nil || kept == nil || len(client.Headers) != 0 {
		t.Fatal("not PEM blocks")
	}

	if _, err := x509.ParsePKCS8PrivateKey(client.Bytes); err != nil {
		t.Errorf("not a PKCS#8 key: %v", err)
	}

	if kept.Headers[driver.GCPKeyTypeHeader] != "USER_MANAGED" ||
		kept.Headers[driver.GCPKeyAlgorithmHeader] != driver.GCPKeyAlgRSA2048 {
		t.Errorf("headers %v", kept.Headers)
	}
}
