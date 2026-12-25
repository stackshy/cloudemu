//go:build unix

package main

import (
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"

	"github.com/stackshy/cloudemu/v2/internal/servetest"
)

// shutdownTimeout is the --shutdown-timeout of the backlog row.
const shutdownTimeout = 3 * time.Second

// TestServeWorkers holds the background work rows: serve's own work stops
// when serve stops.
func TestServeWorkers(t *testing.T) {
	runServeRows(t, []serveRow{
		{
			Name: "serve/shutdown-with-backlog", Leg: servetest.LegAWS,
			Opts: []servetest.Option{servetest.WithFlags("--shutdown-timeout", shutdownTimeout.String(), "--latency", "500ms")},
			Run:  serveShutdownWithBacklog,
		},
	})
}

// backlogRequests is how many slow requests are in flight when serve stops.
const backlogRequests = 32

// serveShutdownWithBacklog is W02: with requests in flight (each held 500 ms
// by --latency), a graceful stop exits 0 within --shutdown-timeout.
func serveShutdownWithBacklog(t *testing.T, inst *servetest.Instance) error {
	ctx := t.Context()
	s3c := awsS3(inst)

	if _, err := s3c.CreateBucket(ctx, &s3.CreateBucketInput{Bucket: aws.String("w02-bucket")}); err != nil {
		return fmt.Errorf("CreateBucket: %w", err)
	}

	var wg sync.WaitGroup

	for i := range backlogRequests {
		wg.Go(func() {
			_, _ = s3c.PutObject(ctx, &s3.PutObjectInput{
				Bucket: aws.String("w02-bucket"), Key: aws.String(fmt.Sprintf("k%02d", i)), Body: strings.NewReader("v"),
			})
		})
	}

	// Let the requests reach serve before it is told to stop.
	time.Sleep(100 * time.Millisecond)

	start := time.Now()
	exit := inst.Stop(servetest.StopGraceful)
	took := time.Since(start)

	wg.Wait()

	if exit.Code != 0 {
		return fmt.Errorf("%w: serve exited %d after SIGTERM with a backlog", errUnexpected, exit.Code)
	}

	// The grace period plus the time a process needs to exit.
	if limit := shutdownTimeout + 2*time.Second; took > limit {
		return fmt.Errorf("%w: serve took %v to exit, want at most %v", errUnexpected, took, limit)
	}

	return nil
}
