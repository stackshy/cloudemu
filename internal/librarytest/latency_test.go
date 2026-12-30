package librarytest

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/servetest"
)

// TestLibraryLatency holds the config.WithLatency rows: a Go caller waits the
// latency on a driver call of every provider.
func TestLibraryLatency(t *testing.T) {
	const latency = 50 * time.Millisecond

	opt := config.WithLatency(latency)

	// Built outside the timed call.
	aws, azure, gcp, oci := cloudemu.NewAWS(opt), cloudemu.NewAzure(opt), cloudemu.NewGCP(opt), cloudemu.NewOCI(opt)

	rows := []struct {
		name string
		call func(ctx context.Context) error
	}{
		{"library/latency", func(ctx context.Context) error { return aws.S3.CreateBucket(ctx, "c04-aws") }},
		{"library/latency-azure", func(ctx context.Context) error { return azure.BlobStorage.CreateBucket(ctx, "c04-azure") }},
		{"library/latency-gcp", func(ctx context.Context) error { return gcp.GCS.CreateBucket(ctx, "c04-gcp") }},
		{"library/latency-oci", func(ctx context.Context) error { return oci.ObjectStorage.CreateBucket(ctx, "c04-oci") }},
	}

	for _, r := range rows {
		t.Run(r.name, func(t *testing.T) {
			servetest.Expect(t, nil, r.name, func() error { return delayed(t.Context(), latency, r.call) })
		})
	}
}

// delayed times call and fails unless it took at least latency. The error
// prints the whole delays seen: 0s when none was added.
func delayed(ctx context.Context, latency time.Duration, call func(context.Context) error) error {
	start := time.Now()

	if err := call(ctx); err != nil {
		return err
	}

	if d := time.Since(start); d < latency {
		return fmt.Errorf("%w: CreateBucket took %v, want >= %v", errNoDelay, d.Truncate(latency), latency)
	}

	return nil
}
