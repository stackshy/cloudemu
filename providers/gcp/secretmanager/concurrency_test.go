package secretmanager

import (
	"context"
	"fmt"
	"sync"
	"testing"

	"github.com/stackshy/cloudemu/v2/services/secrets/driver"
)

// TestConcurrentSecretVersions adds versions to one secret from several
// goroutines while others read it. A stored value is never written in place, so the
// race detector must stay quiet and no write may be lost.
func TestConcurrentSecretVersions(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()

	if _, err := m.CreateSecret(ctx, driver.SecretConfig{Name: "race"}, []byte("v")); err != nil {
		t.Fatalf("create secret: %v", err)
	}

	base, err := m.ListSecretVersions(ctx, "race")
	if err != nil {
		t.Fatalf("list versions: %v", err)
	}

	const workers, iterations = 4, 25

	var wg sync.WaitGroup

	for w := range workers {
		wg.Add(2)

		go func() {
			defer wg.Done()

			for i := range iterations {
				if _, err := m.PutSecretValue(ctx, "race", []byte(fmt.Sprintf("v%d-%d", w, i))); err != nil {
					t.Errorf("write: %v", err)
					return
				}
			}
		}()

		go func() {
			defer wg.Done()

			for range iterations {
				_, _ = m.ListSecretVersions(ctx, "race")
				_, _ = m.GetSecretValue(ctx, "race", "")
				_, _ = m.ListSecrets(ctx)
			}
		}()
	}

	wg.Wait()

	versions, err := m.ListSecretVersions(ctx, "race")
	if err != nil {
		t.Fatalf("list versions: %v", err)
	}

	if got := len(versions) - len(base); got != workers*iterations {
		t.Fatalf("versions = %d, want %d", got, workers*iterations)
	}
}
