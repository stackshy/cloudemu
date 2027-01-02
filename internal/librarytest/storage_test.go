package librarytest

import (
	"context"
	"testing"
	"time"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/features/inject"
	storagedriver "github.com/stackshy/cloudemu/v2/services/storage/driver"
)

func TestStorageLifecycle(t *testing.T) {
	ctx := context.Background()
	p := cloudemu.NewAWS()

	// Create bucket
	if err := p.S3.CreateBucket(ctx, "my-bucket"); err != nil {
		t.Fatalf("CreateBucket: %v", err)
	}

	// Put object
	if err := p.S3.PutObject(ctx, "my-bucket", "docs/hello.txt", []byte("hello world"), "text/plain", nil); err != nil {
		t.Fatalf("PutObject: %v", err)
	}

	// Get object
	obj, err := p.S3.GetObject(ctx, "my-bucket", "docs/hello.txt")
	if err != nil {
		t.Fatalf("GetObject: %v", err)
	}
	if string(obj.Data) != "hello world" {
		t.Errorf("expected 'hello world', got %q", string(obj.Data))
	}

	// List with prefix
	result, err := p.S3.ListObjects(ctx, "my-bucket", storagedriver.ListOptions{Prefix: "docs/"})
	if err != nil {
		t.Fatalf("ListObjects: %v", err)
	}
	if len(result.Objects) != 1 {
		t.Errorf("expected 1 object, got %d", len(result.Objects))
	}

	// List with delimiter
	if err := p.S3.PutObject(ctx, "my-bucket", "images/photo.jpg", []byte("jpg"), "image/jpeg", nil); err != nil {
		t.Fatalf("PutObject: %v", err)
	}
	result, err = p.S3.ListObjects(ctx, "my-bucket", storagedriver.ListOptions{Delimiter: "/"})
	if err != nil {
		t.Fatalf("ListObjects: %v", err)
	}
	if len(result.CommonPrefixes) != 2 {
		t.Errorf("expected 2 common prefixes, got %d: %v", len(result.CommonPrefixes), result.CommonPrefixes)
	}

	// Delete object
	if err := p.S3.DeleteObject(ctx, "my-bucket", "docs/hello.txt"); err != nil {
		t.Fatalf("DeleteObject: %v", err)
	}

	// Verify not found
	_, err = p.S3.GetObject(ctx, "my-bucket", "docs/hello.txt")
	if !cerrors.IsNotFound(err) {
		t.Errorf("expected NotFound, got %v", err)
	}
}

func TestStoragePagination(t *testing.T) {
	ctx := context.Background()
	p := cloudemu.NewAWS()

	if err := p.S3.CreateBucket(ctx, "pag-bucket"); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 5; i++ {
		key := "key" + string(rune('A'+i))
		p.S3.PutObject(ctx, "pag-bucket", key, []byte("data"), "text/plain", nil)
	}

	// Page 1: 2 items
	result, err := p.S3.ListObjects(ctx, "pag-bucket", storagedriver.ListOptions{MaxKeys: 2})
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Objects) != 2 {
		t.Errorf("page 1: expected 2 objects, got %d", len(result.Objects))
	}
	if !result.IsTruncated {
		t.Error("page 1: expected truncated")
	}

	// Page 2
	result, err = p.S3.ListObjects(ctx, "pag-bucket", storagedriver.ListOptions{MaxKeys: 2, PageToken: result.NextPageToken})
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Objects) != 2 {
		t.Errorf("page 2: expected 2 objects, got %d", len(result.Objects))
	}

	// Page 3
	result, err = p.S3.ListObjects(ctx, "pag-bucket", storagedriver.ListOptions{MaxKeys: 2, PageToken: result.NextPageToken})
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Objects) != 1 {
		t.Errorf("page 3: expected 1 object, got %d", len(result.Objects))
	}
	if result.IsTruncated {
		t.Error("page 3: expected not truncated")
	}
}

// Storage Enhancement Tests
func TestPresignedURLs(t *testing.T) {
	ctx := context.Background()
	awsP := cloudemu.NewAWS()
	azureP := cloudemu.NewAzure()
	gcpP := cloudemu.NewGCP()

	providers := []struct {
		name string
		d    storagedriver.Bucket
	}{
		{"AWS", awsP.S3},
		{"Azure", azureP.BlobStorage},
		{"GCP", gcpP.GCS},
	}

	for _, p := range providers {
		t.Run(p.name, func(t *testing.T) {
			err := p.d.CreateBucket(ctx, "presign-bucket")
			if err != nil {
				t.Fatalf("CreateBucket: %v", err)
			}
			err = p.d.PutObject(ctx, "presign-bucket", "test.txt", []byte("hello"), "text/plain", nil)
			if err != nil {
				t.Fatalf("PutObject: %v", err)
			}

			// GET presigned URL
			getURL, err := p.d.GeneratePresignedURL(ctx, storagedriver.PresignedURLRequest{
				Bucket:    "presign-bucket",
				Key:       "test.txt",
				Method:    "GET",
				ExpiresIn: 15 * time.Minute,
			})
			if err != nil {
				t.Fatalf("GeneratePresignedURL GET: %v", err)
			}
			if getURL.URL == "" {
				t.Errorf("expected non-empty presigned URL")
			}
			if getURL.Method != "GET" {
				t.Errorf("expected method GET, got %s", getURL.Method)
			}

			// PUT presigned URL
			putURL, err := p.d.GeneratePresignedURL(ctx, storagedriver.PresignedURLRequest{
				Bucket:    "presign-bucket",
				Key:       "upload.txt",
				Method:    "PUT",
				ExpiresIn: 30 * time.Minute,
			})
			if err != nil {
				t.Fatalf("GeneratePresignedURL PUT: %v", err)
			}
			if putURL.URL == "" {
				t.Errorf("expected non-empty presigned URL")
			}
			if putURL.Method != "PUT" {
				t.Errorf("expected method PUT, got %s", putURL.Method)
			}
		})
	}
}

func TestBucketLifecycle(t *testing.T) {
	ctx := context.Background()
	clk := config.NewFakeClock(time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC))
	awsP := cloudemu.NewAWS(config.WithClock(clk))
	azureP := cloudemu.NewAzure(config.WithClock(clk))
	gcpP := cloudemu.NewGCP(config.WithClock(clk))

	providers := []struct {
		name string
		d    storagedriver.Bucket
	}{
		{"AWS", awsP.S3},
		{"Azure", azureP.BlobStorage},
		{"GCP", gcpP.GCS},
	}

	for _, p := range providers {
		t.Run(p.name, func(t *testing.T) {
			err := p.d.CreateBucket(ctx, "lc-bucket")
			if err != nil {
				t.Fatalf("CreateBucket: %v", err)
			}

			// Put objects
			err = p.d.PutObject(ctx, "lc-bucket", "old-file.txt", []byte("old"), "text/plain", nil)
			if err != nil {
				t.Fatalf("PutObject: %v", err)
			}

			// Set lifecycle with 1-day expiration
			err = p.d.PutLifecycleConfig(ctx, "lc-bucket", storagedriver.LifecycleConfig{
				Rules: []storagedriver.LifecycleRule{
					{
						ID:             "expire-old",
						Enabled:        true,
						Prefix:         "",
						ExpirationDays: 1,
					},
				},
			})
			if err != nil {
				t.Fatalf("PutLifecycleConfig: %v", err)
			}

			gotLC, err := p.d.GetLifecycleConfig(ctx, "lc-bucket")
			if err != nil {
				t.Fatalf("GetLifecycleConfig: %v", err)
			}
			if len(gotLC.Rules) != 1 {
				t.Errorf("expected 1 lifecycle rule, got %d", len(gotLC.Rules))
			}

			// Advance time past expiration
			clk.Advance(48 * time.Hour)

			expired, err := p.d.EvaluateLifecycle(ctx, "lc-bucket")
			if err != nil {
				t.Fatalf("EvaluateLifecycle: %v", err)
			}
			if len(expired) < 1 {
				t.Errorf("expected at least 1 expired object, got %d", len(expired))
			}
		})
	}
}

func TestMultipartUpload(t *testing.T) {
	ctx := context.Background()
	awsP := cloudemu.NewAWS()
	azureP := cloudemu.NewAzure()
	gcpP := cloudemu.NewGCP()

	providers := []struct {
		name string
		d    storagedriver.Bucket
	}{
		{"AWS", awsP.S3},
		{"Azure", azureP.BlobStorage},
		{"GCP", gcpP.GCS},
	}

	for _, p := range providers {
		t.Run(p.name, func(t *testing.T) {
			err := p.d.CreateBucket(ctx, "mp-bucket")
			if err != nil {
				t.Fatalf("CreateBucket: %v", err)
			}

			// Create multipart upload
			upload, err := p.d.CreateMultipartUpload(ctx, "mp-bucket", "big-file.bin", "application/octet-stream")
			if err != nil {
				t.Fatalf("CreateMultipartUpload: %v", err)
			}
			if upload.UploadID == "" {
				t.Fatalf("expected non-empty upload ID")
			}

			// Upload parts
			part1, err := p.d.UploadPart(ctx, "mp-bucket", "big-file.bin", upload.UploadID, 1, []byte("part-one-"))
			if err != nil {
				t.Fatalf("UploadPart 1: %v", err)
			}
			part2, err := p.d.UploadPart(ctx, "mp-bucket", "big-file.bin", upload.UploadID, 2, []byte("part-two"))
			if err != nil {
				t.Fatalf("UploadPart 2: %v", err)
			}

			// List multipart uploads
			uploads, err := p.d.ListMultipartUploads(ctx, "mp-bucket")
			if err != nil {
				t.Fatalf("ListMultipartUploads: %v", err)
			}
			if len(uploads) < 1 {
				t.Errorf("expected at least 1 upload, got %d", len(uploads))
			}

			// Complete
			err = p.d.CompleteMultipartUpload(ctx, "mp-bucket", "big-file.bin", upload.UploadID, []storagedriver.UploadPart{*part1, *part2})
			if err != nil {
				t.Fatalf("CompleteMultipartUpload: %v", err)
			}

			// Verify final object
			obj, err := p.d.GetObject(ctx, "mp-bucket", "big-file.bin")
			if err != nil {
				t.Fatalf("GetObject after multipart: %v", err)
			}
			if string(obj.Data) != "part-one-part-two" {
				t.Errorf("expected 'part-one-part-two', got '%s'", string(obj.Data))
			}
		})
	}
}

func TestMultipartUploadAbort(t *testing.T) {
	ctx := context.Background()
	awsP := cloudemu.NewAWS()
	azureP := cloudemu.NewAzure()
	gcpP := cloudemu.NewGCP()

	providers := []struct {
		name string
		d    storagedriver.Bucket
	}{
		{"AWS", awsP.S3},
		{"Azure", azureP.BlobStorage},
		{"GCP", gcpP.GCS},
	}

	for _, p := range providers {
		t.Run(p.name, func(t *testing.T) {
			err := p.d.CreateBucket(ctx, "abort-bucket")
			if err != nil {
				t.Fatalf("CreateBucket: %v", err)
			}

			upload, err := p.d.CreateMultipartUpload(ctx, "abort-bucket", "aborted.bin", "application/octet-stream")
			if err != nil {
				t.Fatalf("CreateMultipartUpload: %v", err)
			}

			_, err = p.d.UploadPart(ctx, "abort-bucket", "aborted.bin", upload.UploadID, 1, []byte("data"))
			if err != nil {
				t.Fatalf("UploadPart: %v", err)
			}

			err = p.d.AbortMultipartUpload(ctx, "abort-bucket", "aborted.bin", upload.UploadID)
			if err != nil {
				t.Fatalf("AbortMultipartUpload: %v", err)
			}

			// Object should not exist
			_, err = p.d.GetObject(ctx, "abort-bucket", "aborted.bin")
			if err == nil {
				t.Errorf("expected error getting object after abort, got nil")
			}
		})
	}
}

func TestBucketVersioning(t *testing.T) {
	ctx := context.Background()
	awsP := cloudemu.NewAWS()
	azureP := cloudemu.NewAzure()
	gcpP := cloudemu.NewGCP()

	providers := []struct {
		name string
		d    storagedriver.Bucket
	}{
		{"AWS", awsP.S3},
		{"Azure", azureP.BlobStorage},
		{"GCP", gcpP.GCS},
	}

	for _, p := range providers {
		t.Run(p.name, func(t *testing.T) {
			err := p.d.CreateBucket(ctx, "ver-bucket")
			if err != nil {
				t.Fatalf("CreateBucket: %v", err)
			}

			// Default should be disabled
			enabled, err := p.d.GetBucketVersioning(ctx, "ver-bucket")
			if err != nil {
				t.Fatalf("GetBucketVersioning: %v", err)
			}
			if enabled {
				t.Errorf("expected versioning disabled by default")
			}

			// Enable
			err = p.d.SetBucketVersioning(ctx, "ver-bucket", true)
			if err != nil {
				t.Fatalf("SetBucketVersioning enable: %v", err)
			}

			enabled, err = p.d.GetBucketVersioning(ctx, "ver-bucket")
			if err != nil {
				t.Fatalf("GetBucketVersioning after enable: %v", err)
			}
			if !enabled {
				t.Errorf("expected versioning enabled")
			}

			// Disable
			err = p.d.SetBucketVersioning(ctx, "ver-bucket", false)
			if err != nil {
				t.Fatalf("SetBucketVersioning disable: %v", err)
			}
			enabled, err = p.d.GetBucketVersioning(ctx, "ver-bucket")
			if err != nil {
				t.Fatalf("GetBucketVersioning after disable: %v", err)
			}
			if enabled {
				t.Errorf("expected versioning disabled")
			}
		})
	}
}

func TestBucketPolicyAWS(t *testing.T) {
	ctx := context.Background()
	p := cloudemu.NewAWS()

	if err := p.S3.CreateBucket(ctx, "b1"); err != nil {
		t.Fatal(err)
	}

	policy := storagedriver.BucketPolicy{
		Version: "2012-10-17",
		Statements: []storagedriver.PolicyStatement{
			{Effect: "Allow", Principal: "*", Actions: []string{"s3:GetObject"}, Resources: []string{"arn:aws:s3:::b1/*"}},
		},
	}

	if err := p.S3.PutBucketPolicy(ctx, "b1", policy); err != nil {
		t.Fatal(err)
	}

	got, err := p.S3.GetBucketPolicy(ctx, "b1")
	if err != nil {
		t.Fatal(err)
	}

	if got.Version != "2012-10-17" {
		t.Errorf("expected version '2012-10-17', got %q", got.Version)
	}

	if len(got.Statements) != 1 {
		t.Fatalf("expected 1 statement, got %d", len(got.Statements))
	}

	if got.Statements[0].Effect != "Allow" {
		t.Errorf("expected effect 'Allow', got %q", got.Statements[0].Effect)
	}

	if err := p.S3.DeleteBucketPolicy(ctx, "b1"); err != nil {
		t.Fatal(err)
	}

	_, err = p.S3.GetBucketPolicy(ctx, "b1")
	if !cerrors.IsNotFound(err) {
		t.Errorf("expected NotFound after delete, got %v", err)
	}
}

func TestBucketPolicyAzure(t *testing.T) {
	ctx := context.Background()
	p := cloudemu.NewAzure()

	if err := p.BlobStorage.CreateBucket(ctx, "c1"); err != nil {
		t.Fatal(err)
	}

	policy := storagedriver.BucketPolicy{
		Version: "1.0",
		Statements: []storagedriver.PolicyStatement{
			{Effect: "Allow", Principal: "*", Actions: []string{"read"}, Resources: []string{"c1/*"}},
		},
	}

	if err := p.BlobStorage.PutBucketPolicy(ctx, "c1", policy); err != nil {
		t.Fatal(err)
	}

	got, err := p.BlobStorage.GetBucketPolicy(ctx, "c1")
	if err != nil {
		t.Fatal(err)
	}

	if len(got.Statements) != 1 {
		t.Fatalf("expected 1 statement, got %d", len(got.Statements))
	}
}

func TestBucketPolicyGCP(t *testing.T) {
	ctx := context.Background()
	p := cloudemu.NewGCP()

	if err := p.GCS.CreateBucket(ctx, "bucket1"); err != nil {
		t.Fatal(err)
	}

	policy := storagedriver.BucketPolicy{
		Version: "1",
		Statements: []storagedriver.PolicyStatement{
			{Effect: "Allow", Principal: "allUsers", Actions: []string{"storage.objects.get"}, Resources: []string{"b1/*"}},
		},
	}

	if err := p.GCS.PutBucketPolicy(ctx, "bucket1", policy); err != nil {
		t.Fatal(err)
	}

	got, err := p.GCS.GetBucketPolicy(ctx, "bucket1")
	if err != nil {
		t.Fatal(err)
	}

	if len(got.Statements) != 1 {
		t.Fatalf("expected 1 statement, got %d", len(got.Statements))
	}
}

func TestCORSConfigAWS(t *testing.T) {
	ctx := context.Background()
	p := cloudemu.NewAWS()

	if err := p.S3.CreateBucket(ctx, "b1"); err != nil {
		t.Fatal(err)
	}

	cors := storagedriver.CORSConfig{
		Rules: []storagedriver.CORSRule{
			{
				AllowedOrigins: []string{"https://example.com"},
				AllowedMethods: []string{"GET", "PUT"},
				AllowedHeaders: []string{"*"},
				MaxAgeSeconds:  3600,
			},
		},
	}

	if err := p.S3.PutCORSConfig(ctx, "b1", cors); err != nil {
		t.Fatal(err)
	}

	got, err := p.S3.GetCORSConfig(ctx, "b1")
	if err != nil {
		t.Fatal(err)
	}

	if len(got.Rules) != 1 {
		t.Fatalf("expected 1 CORS rule, got %d", len(got.Rules))
	}

	if got.Rules[0].AllowedOrigins[0] != "https://example.com" {
		t.Errorf("expected origin 'https://example.com', got %q", got.Rules[0].AllowedOrigins[0])
	}

	if err := p.S3.DeleteCORSConfig(ctx, "b1"); err != nil {
		t.Fatal(err)
	}

	_, err = p.S3.GetCORSConfig(ctx, "b1")
	if !cerrors.IsNotFound(err) {
		t.Errorf("expected NotFound after delete, got %v", err)
	}
}

func TestEncryptionConfigAWS(t *testing.T) {
	ctx := context.Background()
	p := cloudemu.NewAWS()

	if err := p.S3.CreateBucket(ctx, "b1"); err != nil {
		t.Fatal(err)
	}

	enc := storagedriver.EncryptionConfig{
		Enabled:   true,
		Algorithm: "AES256",
	}

	if err := p.S3.PutEncryptionConfig(ctx, "b1", enc); err != nil {
		t.Fatal(err)
	}

	got, err := p.S3.GetEncryptionConfig(ctx, "b1")
	if err != nil {
		t.Fatal(err)
	}

	if !got.Enabled {
		t.Error("expected encryption enabled")
	}

	if got.Algorithm != "AES256" {
		t.Errorf("expected algorithm 'AES256', got %q", got.Algorithm)
	}
}

func TestEncryptionConfigAzure(t *testing.T) {
	ctx := context.Background()
	p := cloudemu.NewAzure()

	if err := p.BlobStorage.CreateBucket(ctx, "c1"); err != nil {
		t.Fatal(err)
	}

	enc := storagedriver.EncryptionConfig{
		Enabled:   true,
		Algorithm: "AES256",
	}

	if err := p.BlobStorage.PutEncryptionConfig(ctx, "c1", enc); err != nil {
		t.Fatal(err)
	}

	got, err := p.BlobStorage.GetEncryptionConfig(ctx, "c1")
	if err != nil {
		t.Fatal(err)
	}

	if !got.Enabled {
		t.Error("expected encryption enabled")
	}
}

func TestEncryptionConfigGCP(t *testing.T) {
	ctx := context.Background()
	p := cloudemu.NewGCP()

	if err := p.GCS.CreateBucket(ctx, "bucket1"); err != nil {
		t.Fatal(err)
	}

	enc := storagedriver.EncryptionConfig{
		Enabled:   true,
		Algorithm: "AES256",
	}

	if err := p.GCS.PutEncryptionConfig(ctx, "bucket1", enc); err != nil {
		t.Fatal(err)
	}

	got, err := p.GCS.GetEncryptionConfig(ctx, "bucket1")
	if err != nil {
		t.Fatal(err)
	}

	if !got.Enabled {
		t.Error("expected encryption enabled")
	}
}

// ─── Object & Bucket Tagging ────────────────────────────────────────────

func TestObjectTaggingAWS(t *testing.T) {
	ctx := context.Background()
	p := cloudemu.NewAWS()
	testObjectTagging(t, ctx, p.S3)
}

func TestObjectTaggingAzure(t *testing.T) {
	ctx := context.Background()
	p := cloudemu.NewAzure()
	testObjectTagging(t, ctx, p.BlobStorage)
}

func TestObjectTaggingGCP(t *testing.T) {
	ctx := context.Background()
	p := cloudemu.NewGCP()
	testObjectTagging(t, ctx, p.GCS)
}

func testObjectTagging(t *testing.T, ctx context.Context, d storagedriver.Bucket) {
	t.Helper()

	// Setup: create bucket and object.
	if err := d.CreateBucket(ctx, "tag-bucket"); err != nil {
		t.Fatalf("CreateBucket: %v", err)
	}

	if err := d.PutObject(ctx, "tag-bucket", "file.txt", []byte("data"), "text/plain", nil); err != nil {
		t.Fatalf("PutObject: %v", err)
	}

	// Initially no tags.
	tags, err := d.GetObjectTagging(ctx, "tag-bucket", "file.txt")
	if err != nil {
		t.Fatalf("GetObjectTagging (empty): %v", err)
	}

	if len(tags) != 0 {
		t.Errorf("expected 0 tags initially, got %d", len(tags))
	}

	// Put tags.
	err = d.PutObjectTagging(ctx, "tag-bucket", "file.txt", map[string]string{
		"env": "prod", "team": "platform",
	})
	if err != nil {
		t.Fatalf("PutObjectTagging: %v", err)
	}

	// Get tags.
	tags, err = d.GetObjectTagging(ctx, "tag-bucket", "file.txt")
	if err != nil {
		t.Fatalf("GetObjectTagging: %v", err)
	}

	if len(tags) != 2 {
		t.Errorf("expected 2 tags, got %d", len(tags))
	}

	if tags["env"] != "prod" {
		t.Errorf("expected tag env=prod, got %q", tags["env"])
	}

	if tags["team"] != "platform" {
		t.Errorf("expected tag team=platform, got %q", tags["team"])
	}

	// Replace tags (PutObjectTagging replaces all).
	err = d.PutObjectTagging(ctx, "tag-bucket", "file.txt", map[string]string{"version": "v2"})
	if err != nil {
		t.Fatalf("PutObjectTagging (replace): %v", err)
	}

	tags, err = d.GetObjectTagging(ctx, "tag-bucket", "file.txt")
	if err != nil {
		t.Fatalf("GetObjectTagging (after replace): %v", err)
	}

	if len(tags) != 1 || tags["version"] != "v2" {
		t.Errorf("expected {version: v2}, got %v", tags)
	}

	// Delete tags.
	err = d.DeleteObjectTagging(ctx, "tag-bucket", "file.txt")
	if err != nil {
		t.Fatalf("DeleteObjectTagging: %v", err)
	}

	tags, err = d.GetObjectTagging(ctx, "tag-bucket", "file.txt")
	if err != nil {
		t.Fatalf("GetObjectTagging (after delete): %v", err)
	}

	if len(tags) != 0 {
		t.Errorf("expected 0 tags after delete, got %d", len(tags))
	}

	// Error: tag nonexistent object.
	err = d.PutObjectTagging(ctx, "tag-bucket", "missing.txt", map[string]string{"a": "b"})
	if !cerrors.IsNotFound(err) {
		t.Errorf("expected NotFound for missing object, got %v", err)
	}

	// Error: tag in nonexistent bucket.
	err = d.PutObjectTagging(ctx, "no-bucket", "file.txt", map[string]string{"a": "b"})
	if !cerrors.IsNotFound(err) {
		t.Errorf("expected NotFound for missing bucket, got %v", err)
	}
}

func TestBucketTaggingAWS(t *testing.T) {
	ctx := context.Background()
	p := cloudemu.NewAWS()
	testBucketTagging(t, ctx, p.S3)
}

func TestBucketTaggingAzure(t *testing.T) {
	ctx := context.Background()
	p := cloudemu.NewAzure()
	testBucketTagging(t, ctx, p.BlobStorage)
}

func TestBucketTaggingGCP(t *testing.T) {
	ctx := context.Background()
	p := cloudemu.NewGCP()
	testBucketTagging(t, ctx, p.GCS)
}

func testBucketTagging(t *testing.T, ctx context.Context, d storagedriver.Bucket) {
	t.Helper()

	if err := d.CreateBucket(ctx, "tagged-bucket"); err != nil {
		t.Fatalf("CreateBucket: %v", err)
	}

	// Initially no tags.
	tags, err := d.GetBucketTagging(ctx, "tagged-bucket")
	if err != nil {
		t.Fatalf("GetBucketTagging (empty): %v", err)
	}

	if len(tags) != 0 {
		t.Errorf("expected 0 tags initially, got %d", len(tags))
	}

	// Put bucket tags.
	err = d.PutBucketTagging(ctx, "tagged-bucket", map[string]string{
		"project": "cloudemu", "cost-center": "engineering",
	})
	if err != nil {
		t.Fatalf("PutBucketTagging: %v", err)
	}

	// Get bucket tags.
	tags, err = d.GetBucketTagging(ctx, "tagged-bucket")
	if err != nil {
		t.Fatalf("GetBucketTagging: %v", err)
	}

	if len(tags) != 2 {
		t.Errorf("expected 2 tags, got %d", len(tags))
	}

	if tags["project"] != "cloudemu" {
		t.Errorf("expected tag project=cloudemu, got %q", tags["project"])
	}

	// Delete bucket tags.
	err = d.DeleteBucketTagging(ctx, "tagged-bucket")
	if err != nil {
		t.Fatalf("DeleteBucketTagging: %v", err)
	}

	tags, err = d.GetBucketTagging(ctx, "tagged-bucket")
	if err != nil {
		t.Fatalf("GetBucketTagging (after delete): %v", err)
	}

	if len(tags) != 0 {
		t.Errorf("expected 0 tags after delete, got %d", len(tags))
	}

	// Error: nonexistent bucket.
	err = d.PutBucketTagging(ctx, "no-bucket", map[string]string{"a": "b"})
	if !cerrors.IsNotFound(err) {
		t.Errorf("expected NotFound for missing bucket, got %v", err)
	}
}

// TestStorageCatalogInterceptors checks that Azure storage discovery follows the normal driver chain.
func TestStorageCatalogInterceptors(t *testing.T) {
	inj := inject.NewInjector()
	inj.Set(inject.Rule{Service: "storage", Operation: "ListOperations"}, cerrors.New(cerrors.NotFound, "injected"), inject.NewNthCall(2))
	provider := cloudemu.NewAzure(config.WithInterceptors(inj))

	ops, err := provider.BlobStorage.ListOperations(t.Context())
	if err != nil {
		t.Fatal(err)
	}

	if len(ops) == 0 {
		t.Fatal("no storage operations before provisioning an account")
	}

	_, err = provider.BlobStorage.ListOperations(t.Context())
	if !cerrors.IsNotFound(err) {
		t.Fatalf("second ListOperations call: expected injected NotFound, got %v", err)
	}
}
