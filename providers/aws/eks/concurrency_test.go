package eks

import (
	"context"
	"sync"
	"testing"

	eksdriver "github.com/stackshy/cloudemu/v2/providers/aws/eks/driver"
)

// TestConcurrentAccessPolicyRaceFree associates access policies on one access
// entry while other goroutines read it. A stored entry is never written in
// place, so the race detector must stay quiet.
func TestConcurrentAccessPolicyRaceFree(t *testing.T) {
	ctx := context.Background()
	m := newAPICluster(t, "API_AND_CONFIG_MAP")

	if _, err := m.CreateAccessEntry(ctx, eksdriver.AccessEntryConfig{ClusterName: "c1", PrincipalArn: testRoleArn}); err != nil {
		t.Fatalf("create entry: %v", err)
	}

	const workers, iterations = 8, 25

	policies := []string{testAdminPolicy, testViewPolicy}

	var wg sync.WaitGroup

	for w := 0; w < workers; w++ {
		wg.Add(2)

		go func(w int) {
			defer wg.Done()

			for i := 0; i < iterations; i++ {
				scope := eksdriver.AccessScope{Type: "cluster"}
				if _, err := m.AssociateAccessPolicy(ctx, "c1", testRoleArn, policies[(w+i)%len(policies)], scope); err != nil {
					t.Errorf("associate: %v", err)
					return
				}
			}
		}(w)

		go func() {
			defer wg.Done()

			for i := 0; i < iterations; i++ {
				_, _ = m.DescribeAccessEntry(ctx, "c1", testRoleArn)
				_, _ = m.ListAssociatedAccessPolicies(ctx, "c1", testRoleArn)
			}
		}()
	}

	wg.Wait()

	got, err := m.ListAssociatedAccessPolicies(ctx, "c1", testRoleArn)
	if err != nil {
		t.Fatalf("list: %v", err)
	}

	if len(got) != len(policies) {
		t.Fatalf("associated policies = %d, want %d", len(got), len(policies))
	}
}
