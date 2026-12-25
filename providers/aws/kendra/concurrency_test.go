package kendra_test

import (
	"context"
	"fmt"
	"sync"
	"testing"

	"github.com/stackshy/cloudemu/v2/services/kendra/driver"
)

// TestConcurrentIndexAndFaqTags tags an index and one of its FAQs from
// several goroutines while others read them. Stored records are never
// written in place, so the race detector must stay quiet and no tag may be
// lost.
func TestConcurrentIndexAndFaqTags(t *testing.T) {
	ctx := context.Background()
	m := newMock()
	idx := createIndex(t, m)

	faq, err := m.CreateFaq(ctx, &driver.CreateFaqInput{
		IndexID: idx.ID, Name: "f", RoleArn: roleArn, S3Path: driver.S3Path{Bucket: "my-bucket", Key: "k"},
	})
	requireNoError(t, err)

	indexARN := "arn:aws:kendra:us-east-1:000000000000:index/" + idx.ID
	faqARN := indexARN + "/faq/" + faq.ID

	const workers, iterations = 4, 10

	var wg sync.WaitGroup

	for w := range workers {
		wg.Add(2)

		go func() {
			defer wg.Done()

			for i := range iterations {
				tag := []driver.Tag{{Key: fmt.Sprintf("k%d-%d", w, i), Value: "v"}}
				if err := m.TagResource(ctx, indexARN, tag); err != nil {
					t.Errorf("tag index: %v", err)
					return
				}

				if err := m.TagResource(ctx, faqARN, tag); err != nil {
					t.Errorf("tag faq: %v", err)
					return
				}
			}
		}()

		go func() {
			defer wg.Done()

			for range iterations {
				_, _ = m.ListTagsForResource(ctx, indexARN)
				_, _ = m.ListTagsForResource(ctx, faqARN)
			}
		}()
	}

	wg.Wait()

	for _, arn := range []string{indexARN, faqARN} {
		tags, err := m.ListTagsForResource(ctx, arn)
		requireNoError(t, err)
		assertEqual(t, len(tags), workers*iterations)
	}
}
