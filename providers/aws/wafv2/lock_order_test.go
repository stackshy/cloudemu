package wafv2

import (
	"context"
	"encoding/json"
	"fmt"
	"sync"
	"testing"
	"time"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/wafv2/driver"
)

const lockOrderIterations = 300

func groupRefRules(arn string) json.RawMessage {
	return json.RawMessage(fmt.Sprintf(`[{"Name":"r","Statement":{"RuleGroupReferenceStatement":{"ARN":%q}}}]`, arn))
}

// runWithTimeout fails the test instead of hanging the binary when fn deadlocks.
func runWithTimeout(t *testing.T, fn func()) {
	t.Helper()

	done := make(chan struct{})

	go func() {
		defer close(done)

		fn()
	}()

	select {
	case <-done:
	case <-time.After(20 * time.Second):
		t.Fatal("deadlock: concurrent web ACL and rule group operations did not finish")
	}
}

func TestUpdateWebACLVsDeleteRuleGroupNoDeadlock(t *testing.T) {
	m := newMock()
	ctx := context.Background()

	runWithTimeout(t, func() {
		var wg sync.WaitGroup

		for i := 0; i < lockOrderIterations; i++ {
			grp, err := m.CreateRuleGroup(ctx, driver.CreateRuleGroupInput{
				Name: fmt.Sprintf("g%d", i), Scope: driver.ScopeRegional, Capacity: 10,
			})
			if err != nil {
				t.Errorf("CreateRuleGroup: %v", err)
				return
			}

			acl, err := m.CreateWebACL(ctx, driver.CreateWebACLInput{
				Name: fmt.Sprintf("a%d", i), Scope: driver.ScopeRegional, Rules: groupRefRules(grp.ARN),
			})
			if err != nil {
				t.Errorf("CreateWebACL: %v", err)
				return
			}

			wg.Add(3)

			go func() {
				defer wg.Done()

				_, _ = m.UpdateWebACL(ctx, driver.UpdateWebACLInput{
					Scope: driver.ScopeRegional, ID: acl.ID, LockToken: acl.LockToken, Rules: groupRefRules(grp.ARN),
				})
			}()

			go func() {
				defer wg.Done()

				_ = m.DeleteRuleGroup(ctx, driver.Ref{Scope: driver.ScopeRegional, ID: grp.ID}, grp.LockToken)
			}()

			go func(n int) {
				defer wg.Done()

				_, _ = m.CreateWebACL(ctx, driver.CreateWebACLInput{
					Name: fmt.Sprintf("c%d", n), Scope: driver.ScopeRegional, Rules: groupRefRules(grp.ARN),
				})
			}(i)
		}

		wg.Wait()
	})
}

func TestUpdateRuleGroupStaleTokenBeforeCapacity(t *testing.T) {
	m := newMock()
	ctx := context.Background()

	grp, err := m.CreateRuleGroup(ctx, driver.CreateRuleGroupInput{Name: "g", Scope: driver.ScopeRegional, Capacity: 1})
	if err != nil {
		t.Fatalf("CreateRuleGroup: %v", err)
	}

	tooBig := json.RawMessage(`[{"Statement":{"RateBasedStatement":{}}}]`)

	_, err = m.UpdateRuleGroup(ctx, driver.UpdateRuleGroupInput{
		Scope: driver.ScopeRegional, ID: grp.ID, LockToken: "stale", Rules: tooBig,
	})
	if !cerrors.IsFailedPrecondition(err) {
		t.Fatalf("stale token with oversized rules: want lock exception first, got %v", err)
	}

	_, err = m.UpdateRuleGroup(ctx, driver.UpdateRuleGroupInput{
		Scope: driver.ScopeRegional, ID: grp.ID, LockToken: grp.LockToken, Rules: tooBig,
	})
	if err == nil || cerrors.IsFailedPrecondition(err) {
		t.Fatalf("valid token with oversized rules: want limits error, got %v", err)
	}
}
