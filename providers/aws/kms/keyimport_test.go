package kms_test

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"testing"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
	"github.com/stackshy/cloudemu/v2/providers/aws/kms"
	"github.com/stackshy/cloudemu/v2/services/kms/driver"
)

// importInput creates an EXTERNAL key and wraps key material for it.
func importInput(t *testing.T, m *kms.Mock) driver.ImportKeyMaterialInput {
	t.Helper()

	ctx := context.Background()

	key, err := m.CreateKey(ctx, driver.CreateKeyInput{Origin: driver.OriginExternal})
	if err != nil {
		t.Fatal(err)
	}

	params, err := m.GetParametersForImport(ctx, driver.GetParametersForImportInput{
		KeyID: key.KeyID, WrappingAlgorithm: driver.WrapRSAESOAEPSHA256, WrappingKeySpec: driver.WrapKeySpecRSA2048,
	})
	if err != nil {
		t.Fatal(err)
	}

	pub, err := x509.ParsePKIXPublicKey(params.PublicKey)
	if err != nil {
		t.Fatal(err)
	}

	wrapped, err := rsa.EncryptOAEP(sha256.New(), rand.Reader, pub.(*rsa.PublicKey), make([]byte, 32), nil)
	if err != nil {
		t.Fatal(err)
	}

	return driver.ImportKeyMaterialInput{
		KeyID: key.KeyID, ImportToken: params.ImportToken, EncryptedKeyMaterial: wrapped,
		ExpirationModel: driver.ExpirationKeyMaterialDoesNotExpire,
	}
}

// TestImportParametersExpire checks the 24 hours AWS gives import parameters,
// on the source and after a restore.
func TestImportParametersExpire(t *testing.T) {
	const valid = 24 * time.Hour

	ctx := context.Background()

	for name, tc := range map[string]struct {
		age  time.Duration
		want string
	}{
		"in time": {age: valid - time.Second},
		"expired": {age: valid + time.Second, want: driver.ExExpiredImportToken},
	} {
		t.Run(name, func(t *testing.T) {
			clock := config.NewFakeClock(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
			opts := config.NewOptions(config.WithClock(clock))
			src, dst := kms.New(opts), kms.New(opts)
			in := importInput(t, src)

			seg, err := snapshottest.Take(ctx, src, snapshot.Options{})
			if err != nil {
				t.Fatal(err)
			}

			if err := dst.Restore(ctx, seg); err != nil {
				t.Fatal(err)
			}

			clock.Advance(tc.age)

			for where, m := range map[string]*kms.Mock{"source": src, "restored": dst} {
				err := m.ImportKeyMaterial(ctx, in)
				if tc.want != "" {
					wantException(t, err, tc.want)
				} else if err != nil {
					t.Fatalf("import on the %s mock: %v", where, err)
				}
			}
		})
	}
}

// TestImportTokenOfAnotherKey checks that a token works only for its own key.
func TestImportTokenOfAnotherKey(t *testing.T) {
	m := newMock(t)
	in, other := importInput(t, m), importInput(t, m)

	in.ImportToken = other.ImportToken
	wantException(t, m.ImportKeyMaterial(context.Background(), in), driver.ExInvalidImportToken)
}
