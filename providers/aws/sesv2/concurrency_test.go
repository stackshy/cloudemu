package sesv2_test

import (
	"context"
	"fmt"
	"sync"
	"testing"

	"github.com/stackshy/cloudemu/v2/services/sesv2/driver"
)

// TestConcurrentIdentityEdits adds policies, sets the MAIL FROM domain and tags
// one identity from several goroutines while others read it and scribble on what
// they got. A stored value is never written in place and a caller only gets
// copies, so the race detector must stay quiet and no edit may be lost.
func TestConcurrentIdentityEdits(t *testing.T) {
	const (
		workers, edits = 4, 10
		identity       = "example.com"
		arn            = "arn:aws:ses:us-east-1:000000000000:identity/" + identity
	)

	m, ctx := newMock(t), context.Background()
	if _, err := m.CreateEmailIdentity(ctx, driver.CreateIdentityInput{EmailIdentity: identity}); err != nil {
		t.Fatalf("CreateEmailIdentity: %v", err)
	}

	var wg sync.WaitGroup

	for w := range workers {
		wg.Go(func() {
			for i := range edits {
				key := fmt.Sprintf("k%d-%d", w, i)

				if err := m.CreateEmailIdentityPolicy(ctx, identity, key, "{}"); err != nil {
					t.Errorf("CreateEmailIdentityPolicy: %v", err)
				}

				if err := m.PutEmailIdentityMailFromAttributes(ctx, identity, "mail."+identity, "USE_DEFAULT_VALUE"); err != nil {
					t.Errorf("PutEmailIdentityMailFromAttributes: %v", err)
				}

				if err := m.TagResource(ctx, arn, map[string]string{key: "v"}); err != nil {
					t.Errorf("TagResource: %v", err)
				}
			}
		})
		wg.Go(func() {
			for range edits {
				id, err := m.GetEmailIdentity(ctx, identity)
				if err != nil {
					t.Errorf("GetEmailIdentity: %v", err)
					return
				}

				clear(id.Policies)
				clear(id.Tags)

				tags, err := m.ListTagsForResource(ctx, arn)
				if err != nil {
					t.Errorf("ListTagsForResource: %v", err)
					return
				}

				clear(tags)
			}
		})
	}

	wg.Wait()

	id, err := m.GetEmailIdentity(ctx, identity)
	if err != nil {
		t.Fatalf("GetEmailIdentity: %v", err)
	}

	if len(id.Policies) != workers*edits || len(id.Tags) != workers*edits || id.MailFromDomain != "mail."+identity {
		t.Fatalf("policies = %d, tags = %d, want %d of each; mail from %q",
			len(id.Policies), len(id.Tags), workers*edits, id.MailFromDomain)
	}
}
