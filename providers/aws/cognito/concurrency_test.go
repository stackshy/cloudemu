package cognito

import (
	"context"
	"fmt"
	"sync"
	"testing"

	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
	"github.com/stackshy/cloudemu/v2/services/cognito/driver"
)

// TestConcurrentUserAttributesAndPoolTags sets a different attribute of one
// user from each goroutine and tags its pool, while others read both and
// export the state. A stored user is never written in place, so the race
// detector must stay quiet, and no attribute or tag may be lost.
func TestConcurrentUserAttributesAndPoolTags(t *testing.T) {
	const iterations = 10

	ctx := context.Background()
	m := newMock(t)
	pool := mustCreatePool(t, m, "users")
	mustCreateUser(t, m, pool.ID, "alice")

	attrs := []string{"name", "nickname", "given_name", "family_name"}

	var wg sync.WaitGroup

	for _, attr := range attrs {
		wg.Add(2)

		go func() {
			defer wg.Done()

			for i := range iterations {
				value := []driver.Attribute{{Name: attr, Value: fmt.Sprintf("v%d", i)}}
				if err := m.AdminUpdateUserAttributes(ctx, pool.ID, "alice", value); err != nil {
					t.Errorf("update %s: %v", attr, err)
					return
				}

				if err := m.TagResource(ctx, pool.ARN, map[string]string{fmt.Sprintf("%s-%d", attr, i): "v"}); err != nil {
					t.Errorf("tag: %v", err)
					return
				}
			}
		}()

		go func() {
			defer wg.Done()

			for range iterations {
				_, _ = m.AdminGetUser(ctx, pool.ID, "alice")
				_, _ = m.ListTagsForResource(ctx, pool.ARN)

				if _, err := snapshottest.Take(ctx, m, snapshot.Options{IncludeBodies: true}); err != nil {
					t.Errorf("snapshot: %v", err)
					return
				}
			}
		}()
	}

	wg.Wait()

	user, err := m.AdminGetUser(ctx, pool.ID, "alice")
	requireNoError(t, err, "AdminGetUser")

	last := fmt.Sprintf("v%d", iterations-1)
	for _, attr := range attrs {
		if got := attrValue(user.Attributes, attr); got != last {
			t.Errorf("%s = %q, want %q", attr, got, last)
		}
	}

	tags, err := m.ListTagsForResource(ctx, pool.ARN)
	requireNoError(t, err, "ListTagsForResource")

	if want := len(attrs) * iterations; len(tags) != want {
		t.Errorf("tags = %d, want %d", len(tags), want)
	}
}
