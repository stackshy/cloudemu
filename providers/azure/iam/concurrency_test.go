package iam

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/stackshy/cloudemu/v2/services/iam/driver"
)

// TestConcurrentPolicyVersions adds versions to one policy from several
// goroutines while others list them. The limit check and the append are one step,
// so exactly the versions that fit are created.
func TestConcurrentPolicyVersions(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()

	const doc = `{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Action":"*","Resource":"*"}]}`

	p, err := m.CreatePolicy(ctx, driver.PolicyConfig{Name: "race", PolicyDocument: doc})
	if err != nil {
		t.Fatalf("create policy: %v", err)
	}

	var created atomic.Int64

	const workers, iterations = 4, 5

	var wg sync.WaitGroup

	for w := range workers {
		wg.Add(2)

		go func() {
			defer wg.Done()

			for i := range iterations {
				if _, err := m.CreatePolicyVersion(ctx, driver.PolicyVersionConfig{PolicyARN: p.ARN, PolicyDocument: doc, SetAsDefault: (w+i)%2 == 0}); err == nil {
					created.Add(1)
				}
			}
		}()

		go func() {
			defer wg.Done()

			for range iterations {
				_, _ = m.ListPolicyVersions(ctx, p.ARN)
				_, _ = m.GetPolicy(ctx, p.ARN)
			}
		}()
	}

	wg.Wait()

	versions, err := m.ListPolicyVersions(ctx, p.ARN)
	if err != nil {
		t.Fatalf("list versions: %v", err)
	}

	if len(versions) != maxPolicyVersions || created.Load() != maxPolicyVersions-1 {
		t.Fatalf("versions = %d, created = %d, want %d and %d", len(versions), created.Load(), maxPolicyVersions, maxPolicyVersions-1)
	}
}
