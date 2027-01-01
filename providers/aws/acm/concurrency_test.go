package acm_test

import (
	"context"
	"fmt"
	"sync"
	"testing"

	"github.com/stackshy/cloudemu/v2/services/acm/driver"
)

// TestConcurrentCertificateTags tags one certificate from several goroutines
// while others read it. A stored certificate is never written in place, so
// the race detector must stay quiet and no tag may be lost.
func TestConcurrentCertificateTags(t *testing.T) {
	ctx := context.Background()
	m := newMock(t)

	arn, err := m.RequestCertificate(ctx, driver.RequestCertificateInput{DomainName: "race.example.com"})
	if err != nil {
		t.Fatalf("request certificate: %v", err)
	}

	const workers, iterations = 4, 10

	var wg sync.WaitGroup

	for w := range workers {
		wg.Add(2)

		go func() {
			defer wg.Done()

			for i := range iterations {
				if err := m.AddTagsToCertificate(ctx, arn, map[string]string{fmt.Sprintf("k%d-%d", w, i): "v"}); err != nil {
					t.Errorf("add tags: %v", err)
					return
				}

				_ = m.UpdateCertificateOptions(ctx, arn, "DISABLED")
			}
		}()

		go func() {
			defer wg.Done()

			for range iterations {
				_, _ = m.DescribeCertificate(ctx, arn)
				_, _ = m.ListTagsForCertificate(ctx, arn)
			}
		}()
	}

	wg.Wait()

	tags, err := m.ListTagsForCertificate(ctx, arn)
	if err != nil {
		t.Fatalf("list tags: %v", err)
	}

	if len(tags) != workers*iterations {
		t.Fatalf("tags = %d, want %d", len(tags), workers*iterations)
	}
}
