//go:build unix

package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"

	"github.com/stackshy/cloudemu/v2/internal/servetest"
)

// TestPersistRestorePolicy holds the rows that restore a bundle into a running
// server (POST /_cloudemu/snapshot, cloudemu snapshot load).
func TestPersistRestorePolicy(t *testing.T) {
	runPersistRows(t, persistRestoreRows())
}

// persistRestoreRows are the rows of TestPersistRestorePolicy.
func persistRestoreRows() []persistRow {
	return []persistRow{
		{label: "P14-empty-sections", leg: servetest.LegOther, run: restoreEmptySectionsOfStoppedProviders},
	}
}

const p14eBucket = "p14e-kept"

// restoreEmptySectionsOfStoppedProviders is P14e (owner decision 6): a bundle
// exported from an AWS, Azure and GCP server whose Azure and GCP sections hold
// no resources restores into a server that runs only AWS: 200, and the AWS
// state is back.
func restoreEmptySectionsOfStoppedProviders(t *testing.T, on servetest.Option) error {
	ctx := t.Context()
	src := servetest.Start(t, on, servetest.WithProviders(servetest.AWS, servetest.Azure, servetest.GCP))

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

	dst := servetest.Start(t, on, servetest.WithProviders(servetest.AWS))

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

const emptyDataPlaneBucket = "data-plane-off"

// TestRestoreEmptyDataPlaneSection: an export of a default server carries a
// Kubernetes section with no clusters in it. It restores into a server
// started with --k8s-port "" (no data plane): 200, and the cloud state is
// back.
func TestRestoreEmptyDataPlaneSection(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
	defer cancel()

	clouds := []servetest.Cloud{servetest.AWS, servetest.Azure, servetest.GCP}
	src := servetest.Start(t, servetest.WithLeg(servetest.LegOther), servetest.WithProviders(append(clouds, servetest.K8s)...))

	if _, err := awsS3(src).CreateBucket(ctx, &s3.CreateBucketInput{Bucket: aws.String(emptyDataPlaneBucket)}); err != nil {
		t.Fatal(err)
	}

	bundle, err := src.Admin().Export(ctx)
	if err != nil {
		t.Fatal(err)
	}

	var shape struct {
		Kubernetes json.RawMessage `json:"kubernetes"`
	}

	if err := json.Unmarshal(bundle, &shape); err != nil {
		t.Fatal(err)
	}

	if len(shape.Kubernetes) == 0 {
		t.Fatal("the export of a server with the data plane has no kubernetes section; the test needs one")
	}

	dst := servetest.Start(t, servetest.WithLeg(servetest.LegOther), servetest.WithProviders(clouds...))

	code, body, err := dst.Admin().Restore(ctx, bundle)
	if err != nil {
		t.Fatal(err)
	}

	if code != http.StatusOK {
		t.Fatalf("restore into a server without the data plane = %d: %s, want 200", code, body)
	}

	if _, err := awsS3(dst).HeadBucket(ctx, &s3.HeadBucketInput{Bucket: aws.String(emptyDataPlaneBucket)}); err != nil {
		t.Fatalf("bucket after the restore: %v", err)
	}
}
