package kmscrypto_test

import (
	"context"
	"sync"
	"testing"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/lifecycle/lifecycletest"
	"github.com/stackshy/cloudemu/v2/providers/aws/kms"
	"github.com/stackshy/cloudemu/v2/providers/aws/kmscrypto"
	kmsdriver "github.com/stackshy/cloudemu/v2/services/kms/driver"
)

type reentrantKMS struct {
	*kms.Mock
	lifecycletest.Reentrant
}

func (k *reentrantKMS) CreateKey(ctx context.Context, in kmsdriver.CreateKeyInput) (*kmsdriver.KeyMetadata, error) {
	k.Called(ctx)

	return k.Mock.CreateKey(ctx, in)
}

func TestUnlockEffects(t *testing.T) {
	k := &reentrantKMS{Mock: kms.New(config.NewOptions())}
	e := kmscrypto.New(k)

	// KMS uses the envelope for another managed alias while it makes this key.
	k.Back = func(ctx context.Context) {
		if k.Calls() == 1 {
			_, _ = e.Encrypt(ctx, "alias/aws/secretsmanager", []byte("x"))
		}
	}

	lifecycletest.Returns(t, &k.Reentrant, func(ctx context.Context) error {
		_, err := e.Encrypt(ctx, "alias/aws/ssm", []byte("x"))
		return err
	})

	if k.Calls() != 2 {
		t.Fatalf("keys created = %d, want one per alias", k.Calls())
	}
}

// TestConcurrentManagedKey checks that callers who need the same managed key at
// once share one.
func TestConcurrentManagedKey(t *testing.T) {
	k := &reentrantKMS{Mock: kms.New(config.NewOptions())}
	k.Back = func(context.Context) {}
	e := kmscrypto.New(k)

	var wg sync.WaitGroup

	for range 16 {
		wg.Go(func() {
			if _, err := e.Encrypt(context.Background(), "alias/aws/ssm", []byte("x")); err != nil {
				t.Error(err)
			}
		})
	}

	wg.Wait()

	if k.Calls() != 1 {
		t.Fatalf("keys created = %d, want 1", k.Calls())
	}
}
