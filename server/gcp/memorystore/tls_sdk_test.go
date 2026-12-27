package memorystore_test

import (
	"context"
	"crypto/sha1" //nolint:gosec // the API defines the fingerprint as SHA-1
	"crypto/x509"
	"encoding/hex"
	"encoding/pem"
	"testing"
	"time"

	redis "google.golang.org/api/redis/v1"
)

// TestSDKMemorystoreInTransitEncryption guards that a TLS instance listens on
// 6378 and returns a CA certificate a client can load, and that an instance
// without TLS keeps 6379 and returns none.
func TestSDKMemorystoreInTransitEncryption(t *testing.T) {
	svc := newRedisService(t)
	ctx := context.Background()
	instances := svc.Projects.Locations.Instances

	for id, mode := range map[string]string{"tls": "SERVER_AUTHENTICATION", "plain": "DISABLED"} {
		if _, err := instances.Create(parent(), &redis.Instance{
			Tier: "STANDARD_HA", MemorySizeGb: 5, ReadReplicasMode: "READ_REPLICAS_ENABLED", TransitEncryptionMode: mode,
		}).InstanceId(id).Context(ctx).Do(); err != nil {
			t.Fatalf("Create %s: %v", id, err)
		}
	}

	plain, err := instances.Get(instanceName("plain")).Context(ctx).Do()
	if err != nil {
		t.Fatalf("Get plain: %v", err)
	}

	if plain.Port != 6379 || len(plain.ServerCaCerts) != 0 {
		t.Errorf("plain: port=%d serverCaCerts=%d, want 6379 and none", plain.Port, len(plain.ServerCaCerts))
	}

	got, err := instances.Get(instanceName("tls")).Context(ctx).Do()
	if err != nil {
		t.Fatalf("Get tls: %v", err)
	}

	if got.Port != 6378 || got.ReadEndpointPort != 6378 || got.TransitEncryptionMode != "SERVER_AUTHENTICATION" {
		t.Errorf("tls: port=%d readEndpointPort=%d mode=%s", got.Port, got.ReadEndpointPort, got.TransitEncryptionMode)
	}

	if len(got.ServerCaCerts) != 1 {
		t.Fatalf("serverCaCerts has %d entries, want 1", len(got.ServerCaCerts))
	}

	ca := got.ServerCaCerts[0]

	block, _ := pem.Decode([]byte(ca.Cert))
	if block == nil {
		t.Fatalf("cert is not PEM: %q", ca.Cert)
	}

	cert, err := x509.ParseCertificate(block.Bytes)
	if err != nil {
		t.Fatalf("ParseCertificate: %v", err)
	}

	sum := sha1.Sum(block.Bytes) //nolint:gosec // see import
	if !cert.IsCA || ca.SerialNumber != cert.SerialNumber.String() || ca.Sha1Fingerprint != hex.EncodeToString(sum[:]) {
		t.Errorf("certificate fields do not match the PEM: %+v", ca)
	}

	if ca.CreateTime != cert.NotBefore.Format(time.RFC3339) || ca.ExpireTime != cert.NotAfter.Format(time.RFC3339) ||
		!cert.NotAfter.Equal(cert.NotBefore.AddDate(10, 0, 0)) {
		t.Errorf("valid from %s to %s, want ten years", ca.CreateTime, ca.ExpireTime)
	}

	again, err := instances.Get(instanceName("tls")).Context(ctx).Do()
	if err != nil || len(again.ServerCaCerts) != 1 || again.ServerCaCerts[0].Cert != ca.Cert {
		t.Errorf("the CA changed between reads: %v", err)
	}
}
