//go:build unix

package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"

	"github.com/stackshy/cloudemu/v2/internal/servetest"
)

// TestPersistRestorePolicy holds the rows that restore a bundle into a running
// server (POST /_cloudemu/snapshot, cloudemu snapshot load).
func TestPersistRestorePolicy(t *testing.T) {
	runPersistRows(t, []persistRow{
		{label: "P14-empty-sections", leg: servetest.LegOther, run: restoreEmptySectionsOfStoppedProviders},
	})
}

const p14eBucket = "p14e-kept"

// restoreEmptySectionsOfStoppedProviders is P14e (owner decision 6): a bundle
// exported from an AWS, Azure and GCP server whose Azure and GCP sections hold
// no resources restores into a server that runs only AWS: 200, and the AWS
// state is back.
func restoreEmptySectionsOfStoppedProviders(t *testing.T, leg servetest.Leg) error {
	ctx := t.Context()
	src := servetest.Start(t, servetest.WithLeg(leg), servetest.WithProviders(servetest.AWS, servetest.Azure, servetest.GCP))

	if _, err := awsS3(src).CreateBucket(ctx, &s3.CreateBucketInput{Bucket: aws.String(p14eBucket)}); err != nil {
		return err
	}

	bundle, err := src.Admin().Export(ctx)
	if err != nil {
		return err
	}

	var shape struct {
		Providers map[string]json.RawMessage `json:"providers"`
	}

	if err := json.Unmarshal(bundle, &shape); err != nil {
		return err
	}

	for _, p := range []string{"azure", "gcp"} {
		if _, ok := shape.Providers[p]; !ok {
			return fmt.Errorf("%w: the bundle has no %s section; the row needs one", errMismatch, p)
		}
	}

	dst := servetest.Start(t, servetest.WithLeg(leg), servetest.WithProviders(servetest.AWS))

	code, body, err := dst.Admin().Restore(ctx, bundle)
	if err != nil {
		return err
	}

	if code != http.StatusOK {
		return fmt.Errorf("%w: restore into --providers aws = %d: %s, want 200", errStatus, code, body)
	}

	if _, err := awsS3(dst).HeadBucket(ctx, &s3.HeadBucketInput{Bucket: aws.String(p14eBucket)}); err != nil {
		return fmt.Errorf("bucket after the restore: %w", err)
	}

	return nil
}
