//go:build unix

package main

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"cloud.google.com/go/storage"
	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"

	"github.com/stackshy/cloudemu/v2/internal/servetest"
)

// The chaos-gcs-latency row: every storage call of GCP takes chaosLatency
// longer for chaosWindow.
const (
	chaosLatency = 200 * time.Millisecond
	chaosWindow  = 2 * time.Second
)

// TestServeChaos holds the rows of POST /_cloudemu/chaos.
func TestServeChaos(t *testing.T) {
	runServeRows(t, []serveRow{
		{
			Name: "serve/chaos-gcs-latency", Leg: servetest.LegGCP, Opts: []servetest.Option{servetest.WithProviders(servetest.GCP)},
			Run: chaosGCSLatency,
		},
		{
			Name: "serve/chaos-one-operation", Leg: servetest.LegAWS, Opts: []servetest.Option{servetest.WithProviders(servetest.AWS)},
			Run: chaosOneOperation,
		},
	})
}

// chaosGCSLatency is C02: with a latency scenario on GCP storage a GCS read
// takes at least the added latency, and is fast again once the scenario
// expires.
func chaosGCSLatency(t *testing.T, inst *servetest.Instance) error {
	ctx := t.Context()
	gcs := gcpStorage(t, inst)
	obj := gcs.Bucket("chaos-latency").Object("k")

	if err := gcs.Bucket("chaos-latency").Create(ctx, defaultProject, nil); err != nil {
		return err
	}

	w := obj.NewWriter(ctx)
	if _, err := w.Write([]byte("body")); err != nil {
		return err
	}

	if err := w.Close(); err != nil {
		return err
	}

	if _, err := inst.Admin().Chaos(ctx, &servetest.Scenario{
		Scenario: "latency", Cloud: "gcp", Service: "storage", Latency: chaosLatency.String(), Duration: chaosWindow.String(),
	}); err != nil {
		return err
	}

	expires := time.Now().Add(chaosWindow)

	d, err := timeRead(ctx, obj)
	if err != nil {
		return err
	}

	if d < chaosLatency {
		return fmt.Errorf("%w: a GCS read took %v under the scenario, want at least %v", errUnexpected, d, chaosLatency)
	}

	time.Sleep(time.Until(expires))

	fastest := chaosLatency

	// The fastest try counts, so a slow moment of a busy runner does not fail
	// the row.
	for range adminTries {
		d, err := timeRead(ctx, obj)
		if err != nil {
			return err
		}

		fastest = min(fastest, d)
	}

	if fastest >= chaosLatency {
		return fmt.Errorf("%w: a GCS read still takes %v or more after the scenario expired", errUnexpected, chaosLatency)
	}

	return nil
}

// chaosOneOperation: an outage of PutObject fails an S3 upload and leaves the
// download working.
func chaosOneOperation(t *testing.T, inst *servetest.Instance) error {
	ctx := t.Context()
	s3c := awsS3(inst)
	bucket, key := aws.String("chaos-operation"), aws.String("k")

	put := func() error {
		_, err := s3c.PutObject(ctx, &s3.PutObjectInput{Bucket: bucket, Key: key, Body: strings.NewReader("body")},
			func(o *s3.Options) { o.RetryMaxAttempts = 1 })

		return err
	}

	if _, err := s3c.CreateBucket(ctx, &s3.CreateBucketInput{Bucket: bucket}); err != nil {
		return err
	}

	if err := put(); err != nil {
		return err
	}

	if _, err := inst.Admin().Chaos(ctx, &servetest.Scenario{
		Scenario: "outage", Native: "s3", Operation: "PutObject", Duration: "1m",
	}); err != nil {
		return err
	}

	if err := wantAPIError("PutObject", put(), http.StatusServiceUnavailable, "ServiceUnavailable"); err != nil {
		return err
	}

	out, err := s3c.GetObject(ctx, &s3.GetObjectInput{Bucket: bucket, Key: key})
	if err != nil {
		return err
	}

	defer out.Body.Close()

	got, err := io.ReadAll(out.Body)
	if err != nil {
		return err
	}

	if string(got) != "body" {
		return fmt.Errorf("%w: GetObject returned %q, want %q", errUnexpected, got, "body")
	}

	return nil
}

func timeRead(ctx context.Context, obj *storage.ObjectHandle) (time.Duration, error) {
	start := time.Now()

	r, err := obj.NewReader(ctx)
	if err != nil {
		return 0, err
	}
	defer r.Close()

	_, err = io.Copy(io.Discard, r)

	return time.Since(start), err
}
