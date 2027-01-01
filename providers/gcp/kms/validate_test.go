package kms

import (
	"testing"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/drivertest"
	"github.com/stackshy/cloudemu/v2/services/kms/driver"
)

func TestRefusals(t *testing.T) {
	m := New(config.NewOptions())
	ring := driver.GCPKeyRef{Project: "p", Location: "global", KeyRing: "r"}

	keyRing := func(id string) func() error {
		return func() error {
			_, err := m.CreateKeyRing(t.Context(), &driver.GCPKeyRef{Project: "p", Location: "global", KeyRing: id})

			return err
		}
	}
	key := func(cfg driver.GCPKeyConfig) func() error {
		return func() error {
			_, err := m.CreateCryptoKey(t.Context(), &ring, &cfg)

			return err
		}
	}
	patch := func(p driver.GCPKeyPatch) func() error {
		return func() error {
			_, err := m.UpdateCryptoKey(t.Context(), &ring, &p)

			return err
		}
	}
	bad := "BAD"

	drivertest.RunRefusals(t, []drivertest.Refusal{
		{Name: "no ring id", Call: keyRing(""), Message: "keyRingId is required"},
		{Name: "bad ring id", Call: keyRing("a b"), Message: "keyRingId must be 1-63 characters of [a-zA-Z0-9_-]"},
		{Name: "no key id", Call: key(driver.GCPKeyConfig{}), Message: "cryptoKeyId is required"},
		{Name: "bad key id", Call: key(driver.GCPKeyConfig{ID: "a b"}), Message: "cryptoKeyId must be 1-63 characters of [a-zA-Z0-9_-]"},
		{Name: "no purpose", Call: key(driver.GCPKeyConfig{ID: "k"}), Message: "purpose is required and must be a valid CryptoKeyPurpose"},
		{
			Name: "protection level", Message: "invalid versionTemplate.protectionLevel",
			Call: key(driver.GCPKeyConfig{ID: "k", Purpose: "MAC", ProtectionLevel: bad}),
		},
		{
			Name: "no algorithm", Message: "versionTemplate.algorithm is required and must be a valid algorithm",
			Call: key(driver.GCPKeyConfig{ID: "k", Purpose: "MAC"}),
		},
		{
			Name: "destroy duration", Message: `invalid destroyScheduledDuration "BAD": it must be a duration in seconds between 86400s and 10368000s`,
			Call: key(driver.GCPKeyConfig{ID: "k", Purpose: driver.GCPPurposeEncryptDecrypt, DestroyScheduledDuration: bad}),
		},
		{
			Name: "rotation period", Message: `invalid rotationPeriod "BAD": it must be a duration in seconds between 86400s and 3153600000s`,
			Call: key(driver.GCPKeyConfig{ID: "k", Purpose: driver.GCPPurposeEncryptDecrypt, RotationPeriod: bad}),
		},
		{
			Name: "rotation period NaN", Message: `invalid rotationPeriod "NaNs": it must be a duration in seconds between 86400s and 3153600000s`,
			Call: key(driver.GCPKeyConfig{ID: "k", Purpose: driver.GCPPurposeEncryptDecrypt, RotationPeriod: "NaNs"}),
		},
		{
			Name: "rotation period Inf", Message: `invalid rotationPeriod "Infs": it must be a duration in seconds between 86400s and 3153600000s`,
			Call: key(driver.GCPKeyConfig{ID: "k", Purpose: driver.GCPPurposeEncryptDecrypt, RotationPeriod: "Infs"}),
		},
		{
			Name: "rotation period overflow", Message: `invalid rotationPeriod "99999999999999999999s": it must be a duration in seconds between 86400s and 3153600000s`,
			Call: key(driver.GCPKeyConfig{ID: "k", Purpose: driver.GCPPurposeEncryptDecrypt, RotationPeriod: "99999999999999999999s"}),
		},
		{Name: "patched algorithm", Call: patch(driver.GCPKeyPatch{Algorithm: &bad}), Message: "invalid versionTemplate.algorithm"},
		{
			Name: "patched protection level", Message: "invalid versionTemplate.protectionLevel",
			Call: patch(driver.GCPKeyPatch{ProtectionLevel: &bad}),
		},
		{Name: "new version state", Message: "state must be ENABLED or DISABLED on create", Call: func() error {
			_, err := m.CreateCryptoKeyVersion(t.Context(), &ring, driver.GCPStateDestroyed)

			return err
		}},
		{Name: "version state", Message: "invalid state", Call: func() error {
			_, err := m.UpdateCryptoKeyVersion(t.Context(), &ring, bad)

			return err
		}},
		{Name: "plaintext", Message: "plaintext exceeds the 65536-byte limit", Call: func() error {
			_, err := m.Encrypt(t.Context(), &ring, make([]byte, maxPayloadBytes+1), nil)

			return err
		}},
	})
}

func TestKeyDefaults(t *testing.T) {
	clk := config.NewFakeClock(time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC))
	m := New(config.NewOptions(config.WithClock(clk)))
	ring := driver.GCPKeyRef{Project: "p", Location: "global", KeyRing: "r"}

	if _, err := m.CreateKeyRing(t.Context(), &ring); err != nil {
		t.Fatal(err)
	}

	cfg := driver.GCPKeyConfig{ID: "k", Purpose: driver.GCPPurposeEncryptDecrypt}

	key, err := m.CreateCryptoKey(t.Context(), &ring, &cfg)
	if err != nil {
		t.Fatal(err)
	}

	if key.Algorithm != "GOOGLE_SYMMETRIC_ENCRYPTION" || key.ProtectionLevel != "SOFTWARE" || key.DestroyScheduledDuration != "2592000s" {
		t.Errorf("key = %+v", key)
	}

	if cfg.Algorithm != "" {
		t.Error("the caller's config changed")
	}

	v, err := m.DestroyCryptoKeyVersion(t.Context(),
		&driver.GCPKeyRef{Project: "p", Location: "global", KeyRing: "r", CryptoKey: "k", Version: "1"})
	if err != nil {
		t.Fatal(err)
	}

	if want := formatTime(clk.Now().Add(30 * 24 * time.Hour)); v.DestroyTime != want {
		t.Errorf("destroyTime = %q, want %q", v.DestroyTime, want)
	}
}
