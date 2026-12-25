package secretsmanager

import (
	"context"
	"fmt"
	"sync"
	"testing"

	"github.com/stackshy/cloudemu/v2/services/secrets/driver"
)

// TestConcurrentSecretValuesAndTags puts values on and tags one secret from
// several goroutines while others read it. A stored secret is never written
// in place, so the race detector must stay quiet and no tag may be lost.
func TestConcurrentSecretValuesAndTags(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()

	if _, err := m.CreateSecret(ctx, driver.SecretConfig{Name: "hot"}, []byte("v0")); err != nil {
		t.Fatalf("create secret: %v", err)
	}

	const workers, iterations = 4, 10

	var wg sync.WaitGroup

	for w := range workers {
		wg.Add(2)

		go func() {
			defer wg.Done()

			for i := range iterations {
				if err := m.TagSecret(ctx, "hot", map[string]string{fmt.Sprintf("k%d-%d", w, i): "v"}); err != nil {
					t.Errorf("tag: %v", err)
					return
				}

				if _, err := m.PutSecretValue(ctx, "hot", []byte(fmt.Sprintf("v%d-%d", w, i))); err != nil {
					t.Errorf("put value: %v", err)
					return
				}
			}
		}()

		go func() {
			defer wg.Done()

			for range iterations {
				_, _ = m.GetSecretValue(ctx, "hot", "")
				_, _ = m.ListSecretVersions(ctx, "hot")
				_, _ = m.ListSecrets(ctx)
			}
		}()
	}

	wg.Wait()

	info, err := m.GetSecret(ctx, "hot")
	if err != nil {
		t.Fatalf("get secret: %v", err)
	}

	if len(info.Tags) != workers*iterations {
		t.Fatalf("tags = %d, want %d", len(info.Tags), workers*iterations)
	}
}
