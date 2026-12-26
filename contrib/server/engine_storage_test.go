package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"strings"
	"testing"

	"cloud.google.com/go/storage"
	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"google.golang.org/api/option"

	"github.com/stackshy/cloudemu/v2/internal/servetest"
)

var errWrongBody = errors.New("wrong body")

// TestStorageRefsDoNotCollideAcrossClouds gives an S3 bucket and a GCS bucket
// the same name and key on one localfs storage engine: each cloud reads back
// the body it wrote.
func TestStorageRefsDoNotCollideAcrossClouds(t *testing.T) {
	const bucket, key = "shared", "k"

	engines := allEnginesOff()
	engines.storage, engines.storageDir = storageLocalFS, t.TempDir()

	cfg := testConfig(t, engines)

	awsURL, stop := startAWS(t, cfg, mustOptions(t, &cfg))
	defer stop()

	waitListening(t, cfg.Host, cfg.GCPPort)

	ctx := t.Context()
	s3c := s3Client(t, awsURL, aws.Credentials{AccessKeyID: "test", SecretAccessKey: "test"}, false)
	gcs := gcsClient(ctx, t, "http://"+net.JoinHostPort(cfg.Host, cfg.GCPPort)).Bucket(bucket)

	if _, err := s3c.CreateBucket(ctx, &s3.CreateBucketInput{Bucket: aws.String(bucket)}); err != nil {
		t.Fatalf("s3 CreateBucket: %v", err)
	}

	if _, err := s3c.PutObject(ctx, &s3.PutObjectInput{
		Bucket: aws.String(bucket), Key: aws.String(key), Body: bytes.NewReader([]byte("A")),
	}); err != nil {
		t.Fatalf("s3 PutObject: %v", err)
	}

	if err := gcs.Create(ctx, cfg.ProjectID, nil); err != nil {
		t.Fatalf("gcs create bucket: %v", err)
	}

	w := gcs.Object(key).NewWriter(ctx)
	if _, err := w.Write([]byte("B")); err != nil {
		t.Fatalf("gcs write: %v", err)
	}

	if err := w.Close(); err != nil {
		t.Fatalf("gcs close writer: %v", err)
	}

	servetest.Expect(t, nil, "s3 keeps its body", func() error {
		out, err := s3c.GetObject(ctx, &s3.GetObjectInput{Bucket: aws.String(bucket), Key: aws.String(key)})
		if err != nil {
			return err
		}

		return wantBody(out.Body, "A")
	})

	servetest.Expect(t, nil, "gcs keeps its body", func() error {
		r, err := gcs.Object(key).NewReader(ctx)
		if err != nil {
			return err
		}

		return wantBody(r, "B")
	})
}

// TestStorageKeysDoNotCollide puts keys that clean to the same path, and one
// that climbs into another bucket, into S3 on the localfs storage engine: each
// object reads back its own body, and deleting one leaves the others.
func TestStorageKeysDoNotCollide(t *testing.T) {
	engines := allEnginesOff()
	engines.storage, engines.storageDir = storageLocalFS, t.TempDir()

	cfg := testConfig(t, engines)

	awsURL, stop := startAWS(t, cfg, mustOptions(t, &cfg))
	defer stop()

	ctx := t.Context()
	s3c := s3Client(t, awsURL, aws.Credentials{AccessKeyID: "test", SecretAccessKey: "test"}, false)

	objects := []struct{ bucket, key string }{
		{"aaa", "../../bbb/current/x"}, {"aaa", "p//q"}, {"aaa", "X"}, {"aaa", "p/q"}, {"aaa", "x"}, {"bbb", "x"},
	}

	for _, bucket := range []string{"aaa", "bbb"} {
		if _, err := s3c.CreateBucket(ctx, &s3.CreateBucketInput{Bucket: aws.String(bucket)}); err != nil {
			t.Fatalf("CreateBucket %s: %v", bucket, err)
		}
	}

	for _, o := range objects {
		if _, err := s3c.PutObject(ctx, &s3.PutObjectInput{
			Bucket: aws.String(o.bucket), Key: aws.String(o.key), Body: strings.NewReader(o.bucket + " " + o.key),
		}); err != nil {
			t.Fatalf("PutObject %s %s: %v", o.bucket, o.key, err)
		}
	}

	for i, deleted := range objects {
		for _, o := range objects[i:] {
			servetest.Expect(t, nil, fmt.Sprintf("%s %s after %d deletes", o.bucket, o.key, i), func() error {
				out, err := s3c.GetObject(ctx, &s3.GetObjectInput{Bucket: aws.String(o.bucket), Key: aws.String(o.key)})
				if err != nil {
					return err
				}

				return wantBody(out.Body, o.bucket+" "+o.key)
			})
		}

		if _, err := s3c.DeleteObject(ctx, &s3.DeleteObjectInput{
			Bucket: aws.String(deleted.bucket), Key: aws.String(deleted.key),
		}); err != nil {
			t.Fatalf("DeleteObject %s %s: %v", deleted.bucket, deleted.key, err)
		}
	}
}

// gcsClient returns the real Cloud Storage client for the GCP listener. The
// SDK appends /b/... to the endpoint, so it has the /storage/v1/ path.
func gcsClient(ctx context.Context, t *testing.T, endpoint string) *storage.Client {
	t.Helper()

	c, err := storage.NewClient(ctx, option.WithEndpoint(endpoint+"/storage/v1/"), option.WithoutAuthentication())
	if err != nil {
		t.Fatalf("storage client: %v", err)
	}

	t.Cleanup(func() { _ = c.Close() })

	return c
}

// wantBody reads and closes r and compares what it held.
func wantBody(r io.ReadCloser, want string) error {
	defer r.Close()

	got, err := io.ReadAll(r)
	if err != nil {
		return err
	}

	if string(got) != want {
		return fmt.Errorf("%w: body %s, want %s", errWrongBody, got, want)
	}

	return nil
}
