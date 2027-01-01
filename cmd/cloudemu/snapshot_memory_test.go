//go:build unix

package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"net/http"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	s3types "github.com/aws/aws-sdk-go-v2/service/s3/types"

	"github.com/stackshy/cloudemu/v2/internal/servetest"
	"github.com/stackshy/cloudemu/v2/persist"
)

const (
	streamObjects  = 8
	streamParts    = 5
	streamPartSize = 5 * mebibyte // 200 MiB in all, in the smallest part S3 takes

	// streamFixed and streamSegments bound what a snapshot may add to the peak
	// memory of serve: a fixed part and a multiple of the largest segment.
	streamFixed    = 64 * mebibyte
	streamSegments = 1.3
)

// TestSnapshotStreamsBothWays: neither an export of 200 MiB of objects nor its
// restore after a reset holds a second copy of the state in memory.
func TestSnapshotStreamsBothWays(t *testing.T) {
	servetest.Heavy(t)

	inst := servetest.Start(t, servetest.WithLeg(servetest.LegOther), servetest.WithProviders(servetest.AWS),
		servetest.WithPersist("on-shutdown"))
	putMultipartObjects(t, inst)

	// The uploads leave a peak that would hide a buffered export. A new process
	// starts from the state alone.
	inst.Restart(servetest.StopGraceful)

	before := peakRSS(t, inst)

	bundle, err := inst.Admin().Export(t.Context())
	if err != nil {
		t.Fatal(err)
	}

	budget := int64(streamFixed + streamSegments*float64(largestSegment(t, bundle)))
	withinStreamBudget(t, "the export", before, peakRSS(t, inst), budget)

	if err := inst.Admin().Reset(t.Context()); err != nil {
		t.Fatal(err)
	}

	if code, body, err := inst.Admin().Restore(t.Context(), bundle); err != nil || code != http.StatusOK {
		t.Fatalf("restore = %d %s, %v", code, body, err)
	}

	withinStreamBudget(t, "the export and the restore", before, peakRSS(t, inst), budget)

	last := aws.String(randomObjectKey(streamObjects - 1))

	head, err := awsS3(inst).HeadObject(t.Context(), &s3.HeadObjectInput{Bucket: aws.String(scaleBucket), Key: last})
	if err != nil || aws.ToInt64(head.ContentLength) != streamParts*streamPartSize {
		t.Fatalf("the last object after the restore: %+v, %v", head, err)
	}
}

func withinStreamBudget(t *testing.T, what string, before, after, budget int64) {
	t.Helper()

	grown := after - before
	t.Logf("%s grew the peak by %d MiB from %d MiB, budget %d MiB", what, grown/mebibyte, before/mebibyte, budget/mebibyte)

	if grown >= budget {
		t.Errorf("%s grew the peak memory by %d MiB, want under %d", what, grown/mebibyte, budget/mebibyte)
	}
}

func largestSegment(t *testing.T, bundle []byte) int {
	t.Helper()

	state, err := persist.ReadBundle(bytes.NewReader(bundle))
	if err != nil {
		t.Fatal(err)
	}

	largest := 0

	for _, services := range state.Providers {
		for _, segment := range services {
			largest = max(largest, len(segment))
		}
	}

	return largest
}

// putMultipartObjects uploads objects of random parts, so no two share content.
func putMultipartObjects(t *testing.T, inst *servetest.Instance) {
	t.Helper()

	c := awsS3(inst)
	if _, err := c.CreateBucket(t.Context(), &s3.CreateBucketInput{Bucket: aws.String(scaleBucket)}); err != nil {
		t.Fatal(err)
	}

	for i := range streamObjects {
		if err := putMultipartObject(t.Context(), c, randomObjectKey(i)); err != nil {
			t.Fatalf("object %d: %v", i, err)
		}
	}
}

func putMultipartObject(ctx context.Context, c *s3.Client, key string) error {
	up, err := c.CreateMultipartUpload(ctx, &s3.CreateMultipartUploadInput{Bucket: aws.String(scaleBucket), Key: aws.String(key)})
	if err != nil {
		return fmt.Errorf("CreateMultipartUpload: %w", err)
	}

	var parts []s3types.CompletedPart

	for n := range int32(streamParts) {
		body := make([]byte, streamPartSize)
		_, randErr := rand.Read(body)

		part, err := c.UploadPart(ctx, &s3.UploadPartInput{
			Bucket: up.Bucket, Key: up.Key, UploadId: up.UploadId, PartNumber: aws.Int32(n + 1), Body: bytes.NewReader(body),
		})
		if err := errors.Join(randErr, err); err != nil {
			return fmt.Errorf("UploadPart: %w", err)
		}

		parts = append(parts, s3types.CompletedPart{ETag: part.ETag, PartNumber: aws.Int32(n + 1)})
	}

	_, err = c.CompleteMultipartUpload(ctx, &s3.CompleteMultipartUploadInput{
		Bucket: up.Bucket, Key: up.Key, UploadId: up.UploadId, MultipartUpload: &s3types.CompletedMultipartUpload{Parts: parts},
	})
	if err != nil {
		return fmt.Errorf("CompleteMultipartUpload: %w", err)
	}

	return nil
}
