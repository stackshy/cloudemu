package secretsmanager

import (
	"context"
	"testing"

	"github.com/stackshy/cloudemu/v2/internal/lifecycle/lifecycletest"
	kmsdriver "github.com/stackshy/cloudemu/v2/services/kms/driver"
	"github.com/stackshy/cloudemu/v2/services/secrets/driver"
)

type reentrantKMS struct{ lifecycletest.Reentrant }

func (k *reentrantKMS) DescribeKey(ctx context.Context, keyID string) (*kmsdriver.KeyMetadata, error) {
	k.Called(ctx)

	return &kmsdriver.KeyMetadata{KeyID: keyID, Enabled: true, KeyState: "Enabled"}, nil
}

func (k *reentrantKMS) Encrypt(ctx context.Context, _ string, plaintext []byte) ([]byte, error) {
	k.Called(ctx)

	return plaintext, nil
}

func (k *reentrantKMS) Decrypt(ctx context.Context, ciphertext []byte) ([]byte, error) {
	k.Called(ctx)

	return ciphertext, nil
}

func TestUnlockEffects(t *testing.T) {
	m := newTestMock()

	k := &reentrantKMS{}
	k.Back = func(ctx context.Context) {
		_ = m.TagSecret(ctx, "s", map[string]string{"k": "v"})
		_ = m.DeleteSecret(ctx, "none")
	}
	m.SetKMSCrypto(k)

	for _, call := range []func(ctx context.Context) error{
		func(ctx context.Context) error {
			_, err := m.CreateSecret(ctx, driver.SecretConfig{Name: "s"}, []byte("1"))
			return err
		},
		func(ctx context.Context) error { _, err := m.PutSecretValue(ctx, "s", []byte("2")); return err },
		func(ctx context.Context) error { _, err := m.GetSecretValue(ctx, "s", ""); return err },
	} {
		lifecycletest.Returns(t, &k.Reentrant, call)
	}
}
