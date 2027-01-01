package gcs

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
	mondriver "github.com/stackshy/cloudemu/v2/services/monitoring/driver"
	"github.com/stackshy/cloudemu/v2/services/storage/driver"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func newTestMock() *Mock {
	clk := config.NewFakeClock(time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC))
	opts := config.NewOptions(config.WithClock(clk), config.WithRegion("us-central1"), config.WithProjectID("test-project"))

	return New(opts)
}

func TestCreateBucket(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()

	tests := []struct {
		name      string
		bucket    string
		wantErr   bool
		errSubstr string
	}{
		{name: "success", bucket: "my-bucket"},
		{name: "empty name", bucket: "", wantErr: true, errSubstr: "bucket name required"},
		{name: "duplicate", bucket: "my-bucket", wantErr: true, errSubstr: "already exists"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := m.CreateBucket(ctx, tt.bucket)
			switch {
			case tt.wantErr:
				require.Error(t, err)
				assert.Contains(t, err.Error(), tt.errSubstr)
			default:
				require.NoError(t, err)
			}
		})
	}
}

func TestDeleteBucket(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()

	require.NoError(t, m.CreateBucket(ctx, "bucket1"))

	tests := []struct {
		name      string
		bucket    string
		setup     func()
		wantErr   bool
		errSubstr string
	}{
		{name: "not found", bucket: "nonexistent", wantErr: true, errSubstr: "not found"},
		{name: "not empty", bucket: "bucket1", setup: func() {
			require.NoError(t, m.PutObject(ctx, "bucket1", "key", []byte("data"), "text/plain", nil))
		}, wantErr: true, errSubstr: "not empty"},
		{name: "success after cleanup", bucket: "bucket1", setup: func() {
			require.NoError(t, m.DeleteObject(ctx, "bucket1", "key"))
		}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if tt.setup != nil {
				tt.setup()
			}
			err := m.DeleteBucket(ctx, tt.bucket)
			switch {
			case tt.wantErr:
				require.Error(t, err)
				assert.Contains(t, err.Error(), tt.errSubstr)
			default:
				require.NoError(t, err)
			}
		})
	}
}

func TestListBuckets(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()

	buckets, err := m.ListBuckets(ctx)
	require.NoError(t, err)
	assert.Empty(t, buckets)

	require.NoError(t, m.CreateBucket(ctx, "beta"))
	require.NoError(t, m.CreateBucket(ctx, "alpha"))

	buckets, err = m.ListBuckets(ctx)
	require.NoError(t, err)
	require.Len(t, buckets, 2)
	assert.Equal(t, "alpha", buckets[0].Name)
	assert.Equal(t, "beta", buckets[1].Name)
	assert.Equal(t, "us-central1", buckets[0].Region)
}

func TestPutAndGetObject(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()

	require.NoError(t, m.CreateBucket(ctx, "bucket1"))

	tests := []struct {
		name      string
		bucket    string
		key       string
		data      []byte
		wantErr   bool
		errSubstr string
	}{
		{name: "success", bucket: "bucket1", key: "hello.txt", data: []byte("hello")},
		{name: "bucket not found", bucket: "nope", key: "k", data: []byte("d"), wantErr: true, errSubstr: "not found"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := m.PutObject(ctx, tt.bucket, tt.key, tt.data, "text/plain", map[string]string{"foo": "bar"})
			switch {
			case tt.wantErr:
				require.Error(t, err)
				assert.Contains(t, err.Error(), tt.errSubstr)
			default:
				require.NoError(t, err)
				obj, getErr := m.GetObject(ctx, tt.bucket, tt.key)
				require.NoError(t, getErr)
				assert.Equal(t, tt.data, obj.Data)
				assert.Equal(t, "text/plain", obj.Info.ContentType)
				assert.Equal(t, "bar", obj.Info.Metadata["foo"])
				assert.Equal(t, int64(len(tt.data)), obj.Info.Size)
			}
		})
	}
}

func TestGetObjectErrors(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()

	require.NoError(t, m.CreateBucket(ctx, "bucket1"))

	tests := []struct {
		name      string
		bucket    string
		key       string
		errSubstr string
	}{
		{name: "bucket not found", bucket: "nope", key: "k", errSubstr: "not found"},
		{name: "object not found", bucket: "bucket1", key: "missing", errSubstr: "not found"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := m.GetObject(ctx, tt.bucket, tt.key)
			require.Error(t, err)
			assert.Contains(t, err.Error(), tt.errSubstr)
		})
	}
}

func TestDeleteObject(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()

	require.NoError(t, m.CreateBucket(ctx, "bucket1"))
	require.NoError(t, m.PutObject(ctx, "bucket1", "k1", []byte("d"), "", nil))

	tests := []struct {
		name      string
		bucket    string
		key       string
		wantErr   bool
		errSubstr string
	}{
		{name: "bucket not found", bucket: "nope", key: "k", wantErr: true, errSubstr: "not found"},
		{name: "object not found", bucket: "bucket1", key: "missing", wantErr: true, errSubstr: "not found"},
		{name: "success", bucket: "bucket1", key: "k1"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := m.DeleteObject(ctx, tt.bucket, tt.key)
			switch {
			case tt.wantErr:
				require.Error(t, err)
				assert.Contains(t, err.Error(), tt.errSubstr)
			default:
				require.NoError(t, err)
			}
		})
	}
}

func TestListObjects(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()

	require.NoError(t, m.CreateBucket(ctx, "bucket1"))
	require.NoError(t, m.PutObject(ctx, "bucket1", "docs/a.txt", []byte("a"), "", nil))
	require.NoError(t, m.PutObject(ctx, "bucket1", "docs/b.txt", []byte("bucket"), "", nil))
	require.NoError(t, m.PutObject(ctx, "bucket1", "images/c.jpg", []byte("c"), "", nil))

	tests := []struct {
		name          string
		bucket        string
		opts          driver.ListOptions
		wantCount     int
		wantPrefixes  int
		wantErr       bool
		wantTruncated bool
	}{
		{name: "all objects", bucket: "bucket1", opts: driver.ListOptions{}, wantCount: 3},
		{name: "with prefix", bucket: "bucket1", opts: driver.ListOptions{Prefix: "docs/"}, wantCount: 2},
		{name: "with delimiter", bucket: "bucket1", opts: driver.ListOptions{Delimiter: "/"}, wantCount: 0, wantPrefixes: 2},
		{name: "max keys truncation", bucket: "bucket1", opts: driver.ListOptions{MaxKeys: 1}, wantCount: 1, wantTruncated: true},
		{name: "bucket not found", bucket: "nope", wantErr: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result, err := m.ListObjects(ctx, tt.bucket, tt.opts)
			switch {
			case tt.wantErr:
				require.Error(t, err)
			default:
				require.NoError(t, err)
				assert.Len(t, result.Objects, tt.wantCount)
				assert.Len(t, result.CommonPrefixes, tt.wantPrefixes)
				assert.Equal(t, tt.wantTruncated, result.IsTruncated)
			}
		})
	}
}

func TestCopyObject(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()

	require.NoError(t, m.CreateBucket(ctx, "src"))
	require.NoError(t, m.CreateBucket(ctx, "dst"))
	require.NoError(t, m.PutObject(ctx, "src", "file.txt", []byte("content"), "text/plain", map[string]string{"k": "v"}))

	tests := []struct {
		name      string
		dstBucket string
		dstKey    string
		src       driver.CopySource
		wantErr   bool
		errSubstr string
	}{
		{name: "success", dstBucket: "dst", dstKey: "copy.txt", src: driver.CopySource{Bucket: "src", Key: "file.txt"}},
		{name: "source bucket not found", dstBucket: "dst", dstKey: "x", src: driver.CopySource{Bucket: "nope", Key: "file.txt"}, wantErr: true, errSubstr: "not found"},
		{name: "source object not found", dstBucket: "dst", dstKey: "x", src: driver.CopySource{Bucket: "src", Key: "missing"}, wantErr: true, errSubstr: "not found"},
		{name: "dest bucket not found", dstBucket: "nope", dstKey: "x", src: driver.CopySource{Bucket: "src", Key: "file.txt"}, wantErr: true, errSubstr: "not found"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := m.CopyObject(ctx, tt.dstBucket, tt.dstKey, tt.src)
			switch {
			case tt.wantErr:
				require.Error(t, err)
				assert.Contains(t, err.Error(), tt.errSubstr)
			default:
				require.NoError(t, err)
				obj, getErr := m.GetObject(ctx, tt.dstBucket, tt.dstKey)
				require.NoError(t, getErr)
				assert.Equal(t, []byte("content"), obj.Data)
				assert.Equal(t, "v", obj.Info.Metadata["k"])
			}
		})
	}
}

func TestGeneratePresignedURL(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()

	require.NoError(t, m.CreateBucket(ctx, "bucket1"))

	tests := []struct {
		name      string
		req       driver.PresignedURLRequest
		wantErr   bool
		errSubstr string
	}{
		{
			name: "GET success",
			req:  driver.PresignedURLRequest{Bucket: "bucket1", Key: "obj.txt", Method: "GET"},
		},
		{
			name: "PUT success",
			req:  driver.PresignedURLRequest{Bucket: "bucket1", Key: "obj.txt", Method: "PUT", ExpiresIn: 10 * time.Minute},
		},
		{
			name:      "invalid method",
			req:       driver.PresignedURLRequest{Bucket: "bucket1", Key: "obj.txt", Method: "DELETE"},
			wantErr:   true,
			errSubstr: "GET or PUT",
		},
		{
			name:      "bucket not found",
			req:       driver.PresignedURLRequest{Bucket: "nope", Key: "obj.txt", Method: "GET"},
			wantErr:   true,
			errSubstr: "not found",
		},
		{
			name:      "expiry too long",
			req:       driver.PresignedURLRequest{Bucket: "bucket1", Key: "obj.txt", Method: "GET", ExpiresIn: 8 * 24 * time.Hour},
			wantErr:   true,
			errSubstr: "exceeds maximum",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result, err := m.GeneratePresignedURL(ctx, tt.req)
			switch {
			case tt.wantErr:
				require.Error(t, err)
				assert.Contains(t, err.Error(), tt.errSubstr)
			default:
				require.NoError(t, err)
				assert.NotEmpty(t, result.URL)
				assert.Contains(t, result.URL, "storage.googleapis.com")
				assert.Equal(t, tt.req.Method, result.Method)
				assert.False(t, result.ExpiresAt.IsZero())
			}
		})
	}
}

func TestBucketLifecycleConfig(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()

	require.NoError(t, m.CreateBucket(ctx, "bucket1"))

	t.Run("no lifecycle config returns not found", func(t *testing.T) {
		_, err := m.GetLifecycleConfig(ctx, "bucket1")
		require.Error(t, err)
		assert.Contains(t, err.Error(), "no lifecycle")
	})

	t.Run("put and get lifecycle config", func(t *testing.T) {
		cfg := driver.LifecycleConfig{
			Rules: []driver.LifecycleRule{
				{ID: "expire-logs", Enabled: true, Prefix: "logs/", ExpirationDays: 30},
			},
		}
		require.NoError(t, m.PutLifecycleConfig(ctx, "bucket1", cfg))

		got, err := m.GetLifecycleConfig(ctx, "bucket1")
		require.NoError(t, err)
		require.Len(t, got.Rules, 1)
		assert.Equal(t, "expire-logs", got.Rules[0].ID)
		assert.Equal(t, 30, got.Rules[0].ExpirationDays)
	})

	t.Run("evaluate lifecycle deletes expired objects", func(t *testing.T) {
		require.NoError(t, m.PutObject(ctx, "bucket1", "logs/old.txt", []byte("old"), "", nil))

		// Advance clock past expiration
		clk := m.opts.Clock.(*config.FakeClock)
		clk.Advance(31 * 24 * time.Hour)

		expired, err := m.EvaluateLifecycle(ctx, "bucket1")
		require.NoError(t, err)
		assert.Contains(t, expired, "logs/old.txt")
	})

	t.Run("bucket not found", func(t *testing.T) {
		err := m.PutLifecycleConfig(ctx, "missing", driver.LifecycleConfig{})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "not found")
	})
}

func TestMultipartUpload(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()

	require.NoError(t, m.CreateBucket(ctx, "bucket1"))

	t.Run("full multipart upload flow", func(t *testing.T) {
		mp, err := m.CreateMultipartUpload(ctx, "bucket1", "big-file.bin", "application/octet-stream")
		require.NoError(t, err)
		assert.NotEmpty(t, mp.UploadID)
		assert.Equal(t, "bucket1", mp.Bucket)
		assert.Equal(t, "big-file.bin", mp.Key)

		part1, err := m.UploadPart(ctx, "bucket1", "big-file.bin", mp.UploadID, 1, []byte("part1-"))
		require.NoError(t, err)
		assert.Equal(t, 1, part1.PartNumber)
		assert.NotEmpty(t, part1.ETag)

		part2, err := m.UploadPart(ctx, "bucket1", "big-file.bin", mp.UploadID, 2, []byte("part2"))
		require.NoError(t, err)
		assert.Equal(t, 2, part2.PartNumber)

		err = m.CompleteMultipartUpload(ctx, "bucket1", "big-file.bin", mp.UploadID,
			[]driver.UploadPart{*part1, *part2})
		require.NoError(t, err)

		obj, err := m.GetObject(ctx, "bucket1", "big-file.bin")
		require.NoError(t, err)
		assert.Equal(t, []byte("part1-part2"), obj.Data)
	})

	t.Run("list multipart uploads", func(t *testing.T) {
		_, err := m.CreateMultipartUpload(ctx, "bucket1", "pending.bin", "")
		require.NoError(t, err)

		uploads, err := m.ListMultipartUploads(ctx, "bucket1")
		require.NoError(t, err)
		assert.GreaterOrEqual(t, len(uploads), 1)
	})

	t.Run("bucket not found", func(t *testing.T) {
		_, err := m.CreateMultipartUpload(ctx, "missing", "x", "")
		require.Error(t, err)
		assert.Contains(t, err.Error(), "not found")
	})
}

func TestAbortMultipartUpload(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()

	require.NoError(t, m.CreateBucket(ctx, "bucket1"))

	mp, err := m.CreateMultipartUpload(ctx, "bucket1", "abort-me.bin", "")
	require.NoError(t, err)

	tests := []struct {
		name      string
		bucket    string
		uploadID  string
		wantErr   bool
		errSubstr string
	}{
		{name: "success", bucket: "bucket1", uploadID: mp.UploadID},
		{name: "upload not found after abort", bucket: "bucket1", uploadID: mp.UploadID, wantErr: true, errSubstr: "not found"},
		{name: "bucket not found", bucket: "missing", uploadID: "x", wantErr: true, errSubstr: "not found"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := m.AbortMultipartUpload(ctx, tt.bucket, "abort-me.bin", tt.uploadID)
			switch {
			case tt.wantErr:
				require.Error(t, err)
				assert.Contains(t, err.Error(), tt.errSubstr)
			default:
				require.NoError(t, err)
			}
		})
	}
}

func TestBucketVersioning(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()

	require.NoError(t, m.CreateBucket(ctx, "bucket1"))

	t.Run("default versioning is disabled", func(t *testing.T) {
		enabled, err := m.GetBucketVersioning(ctx, "bucket1")
		require.NoError(t, err)
		assert.False(t, enabled)
	})

	t.Run("enable versioning", func(t *testing.T) {
		require.NoError(t, m.SetBucketVersioning(ctx, "bucket1", true))
		enabled, err := m.GetBucketVersioning(ctx, "bucket1")
		require.NoError(t, err)
		assert.True(t, enabled)
	})

	t.Run("disable versioning", func(t *testing.T) {
		require.NoError(t, m.SetBucketVersioning(ctx, "bucket1", false))
		enabled, err := m.GetBucketVersioning(ctx, "bucket1")
		require.NoError(t, err)
		assert.False(t, enabled)
	})

	t.Run("bucket not found", func(t *testing.T) {
		err := m.SetBucketVersioning(ctx, "missing", true)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "not found")

		_, err = m.GetBucketVersioning(ctx, "missing")
		require.Error(t, err)
		assert.Contains(t, err.Error(), "not found")
	})
}

func TestMetricsEmission(t *testing.T) {
	ctx := context.Background()
	clk := config.NewFakeClock(time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC))
	opts := config.NewOptions(config.WithClock(clk), config.WithRegion("us-central1"), config.WithProjectID("test-project"))

	monOpts := config.NewOptions(config.WithClock(clk))
	mon := newMonitoringMock(monOpts)

	m := New(opts)
	m.SetMonitoring(mon)

	require.NoError(t, m.CreateBucket(ctx, "bucket1"))

	t.Run("PutObject emits request and received bytes metrics", func(t *testing.T) {
		require.NoError(t, m.PutObject(ctx, "bucket1", "k1", []byte("hello"), "text/plain", nil))

		result, err := mon.GetMetricData(ctx, mondriver.GetMetricInput{
			Namespace:  "storage.googleapis.com",
			MetricName: "api/request_count",
			Dimensions: map[string]string{"bucket_name": "bucket1"},
			StartTime:  clk.Now().Add(-time.Minute),
			EndTime:    clk.Now().Add(time.Minute),
			Period:     60,
			Stat:       "Sum",
		})
		require.NoError(t, err)
		assert.NotEmpty(t, result.Values)
	})

	t.Run("GetObject emits request and sent bytes metrics", func(t *testing.T) {
		_, err := m.GetObject(ctx, "bucket1", "k1")
		require.NoError(t, err)

		result, err := mon.GetMetricData(ctx, mondriver.GetMetricInput{
			Namespace:  "storage.googleapis.com",
			MetricName: "network/sent_bytes_count",
			Dimensions: map[string]string{"bucket_name": "bucket1"},
			StartTime:  clk.Now().Add(-time.Minute),
			EndTime:    clk.Now().Add(time.Minute),
			Period:     60,
			Stat:       "Sum",
		})
		require.NoError(t, err)
		assert.NotEmpty(t, result.Values)
	})
}

func TestCompleteMultipartUploadPartsValidation(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()

	require.NoError(t, m.CreateBucket(ctx, "mp-val"))

	t.Run("only part 1 yields part 1 data", func(t *testing.T) {
		mp, err := m.CreateMultipartUpload(ctx, "mp-val", "file1.bin", "application/octet-stream")
		require.NoError(t, err)

		part1, err := m.UploadPart(ctx, "mp-val", "file1.bin", mp.UploadID, 1, []byte("AAAA"))
		require.NoError(t, err)
		_, err = m.UploadPart(ctx, "mp-val", "file1.bin", mp.UploadID, 2, []byte("BBBB"))
		require.NoError(t, err)

		err = m.CompleteMultipartUpload(ctx, "mp-val", "file1.bin", mp.UploadID, []driver.UploadPart{*part1})
		require.NoError(t, err)

		obj, err := m.GetObject(ctx, "mp-val", "file1.bin")
		require.NoError(t, err)
		assert.Equal(t, []byte("AAAA"), obj.Data)
	})

	t.Run("reversed order yields part2+part1 data", func(t *testing.T) {
		mp, err := m.CreateMultipartUpload(ctx, "mp-val", "file2.bin", "application/octet-stream")
		require.NoError(t, err)

		part1, err := m.UploadPart(ctx, "mp-val", "file2.bin", mp.UploadID, 1, []byte("AAAA"))
		require.NoError(t, err)
		part2, err := m.UploadPart(ctx, "mp-val", "file2.bin", mp.UploadID, 2, []byte("BBBB"))
		require.NoError(t, err)

		err = m.CompleteMultipartUpload(ctx, "mp-val", "file2.bin", mp.UploadID, []driver.UploadPart{*part2, *part1})
		require.NoError(t, err)

		obj, err := m.GetObject(ctx, "mp-val", "file2.bin")
		require.NoError(t, err)
		assert.Equal(t, []byte("BBBBAAAA"), obj.Data)
	})

	t.Run("non-existent part 99 returns error", func(t *testing.T) {
		mp, err := m.CreateMultipartUpload(ctx, "mp-val", "file3.bin", "application/octet-stream")
		require.NoError(t, err)

		_, err = m.UploadPart(ctx, "mp-val", "file3.bin", mp.UploadID, 1, []byte("AAAA"))
		require.NoError(t, err)

		err = m.CompleteMultipartUpload(ctx, "mp-val", "file3.bin", mp.UploadID, []driver.UploadPart{
			{PartNumber: 99, ETag: "fake"},
		})
		require.Error(t, err)
	})
}

func TestCopyObjectMetrics(t *testing.T) {
	ctx := context.Background()
	clk := config.NewFakeClock(time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC))
	opts := config.NewOptions(config.WithClock(clk), config.WithRegion("us-central1"), config.WithProjectID("test-project"))

	monOpts := config.NewOptions(config.WithClock(clk))
	mon := newMonitoringMock(monOpts)

	m := New(opts)
	m.SetMonitoring(mon)

	require.NoError(t, m.CreateBucket(ctx, "src"))
	require.NoError(t, m.CreateBucket(ctx, "dst"))
	require.NoError(t, m.PutObject(ctx, "src", "file.txt", []byte("data"), "text/plain", nil))

	err := m.CopyObject(ctx, "dst", "copy.txt", driver.CopySource{Bucket: "src", Key: "file.txt"})
	require.NoError(t, err)

	result, getErr := mon.GetMetricData(ctx, mondriver.GetMetricInput{
		Namespace:  "storage.googleapis.com",
		MetricName: "api/request_count",
		Dimensions: map[string]string{"bucket_name": "dst"},
		StartTime:  clk.Now().Add(-time.Minute),
		EndTime:    clk.Now().Add(time.Minute),
		Period:     60,
		Stat:       "Sum",
	})
	require.NoError(t, getErr)
	assert.NotEmpty(t, result.Values)
}

func TestHeadObject(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()

	require.NoError(t, m.CreateBucket(ctx, "bucket1"))
	require.NoError(t, m.PutObject(ctx, "bucket1", "doc.txt", []byte("hello world"), "text/plain", nil))

	t.Run("success", func(t *testing.T) {
		info, err := m.HeadObject(ctx, "bucket1", "doc.txt")
		require.NoError(t, err)
		assert.Equal(t, "doc.txt", info.Key)
		assert.Equal(t, int64(11), info.Size)
		assert.Equal(t, "text/plain", info.ContentType)
	})

	t.Run("object not found", func(t *testing.T) {
		_, err := m.HeadObject(ctx, "bucket1", "missing.txt")
		require.Error(t, err)
		assert.Contains(t, err.Error(), "not found")
	})

	t.Run("bucket not found", func(t *testing.T) {
		_, err := m.HeadObject(ctx, "no-bucket", "doc.txt")
		require.Error(t, err)
		assert.Contains(t, err.Error(), "not found")
	})
}

func TestBucketPolicy(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()

	require.NoError(t, m.CreateBucket(ctx, "bucket1"))

	t.Run("put and get policy", func(t *testing.T) {
		policy := driver.BucketPolicy{
			Version: "2012-10-17",
			Statements: []driver.PolicyStatement{
				{
					Effect:    "Allow",
					Principal: "*",
					Actions:   []string{"storage.objects.get"},
					Resources: []string{"projects/_/buckets/b1/objects/*"},
				},
			},
		}
		require.NoError(t, m.PutBucketPolicy(ctx, "bucket1", policy))

		got, err := m.GetBucketPolicy(ctx, "bucket1")
		require.NoError(t, err)
		assert.Equal(t, "2012-10-17", got.Version)
		require.Len(t, got.Statements, 1)
		assert.Equal(t, "Allow", got.Statements[0].Effect)
		assert.Equal(t, "*", got.Statements[0].Principal)
		assert.Equal(t, []string{"storage.objects.get"}, got.Statements[0].Actions)
	})

	t.Run("get without policy", func(t *testing.T) {
		require.NoError(t, m.CreateBucket(ctx, "empty-policy"))
		_, err := m.GetBucketPolicy(ctx, "empty-policy")
		require.Error(t, err)
		assert.Contains(t, err.Error(), "no policy")
	})

	t.Run("delete policy", func(t *testing.T) {
		require.NoError(t, m.DeleteBucketPolicy(ctx, "bucket1"))

		_, err := m.GetBucketPolicy(ctx, "bucket1")
		require.Error(t, err)
		assert.Contains(t, err.Error(), "no policy")
	})

	t.Run("bucket not found", func(t *testing.T) {
		err := m.PutBucketPolicy(ctx, "no-bucket", driver.BucketPolicy{})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "not found")

		_, err = m.GetBucketPolicy(ctx, "no-bucket")
		require.Error(t, err)
		assert.Contains(t, err.Error(), "not found")

		err = m.DeleteBucketPolicy(ctx, "no-bucket")
		require.Error(t, err)
		assert.Contains(t, err.Error(), "not found")
	})
}

func TestObjectTagging(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()

	require.NoError(t, m.CreateBucket(ctx, "bucket1"))
	require.NoError(t, m.PutObject(ctx, "bucket1", "file.txt", []byte("data"), "text/plain", nil))

	t.Run("put and get tags", func(t *testing.T) {
		tags := map[string]string{"env": "prod", "team": "backend"}
		require.NoError(t, m.PutObjectTagging(ctx, "bucket1", "file.txt", tags))

		got, err := m.GetObjectTagging(ctx, "bucket1", "file.txt")
		require.NoError(t, err)
		assert.Equal(t, "prod", got["env"])
		assert.Equal(t, "backend", got["team"])
		assert.Len(t, got, 2)
	})

	t.Run("replace tags", func(t *testing.T) {
		newTags := map[string]string{"env": "staging"}
		require.NoError(t, m.PutObjectTagging(ctx, "bucket1", "file.txt", newTags))

		got, err := m.GetObjectTagging(ctx, "bucket1", "file.txt")
		require.NoError(t, err)
		assert.Equal(t, "staging", got["env"])
		assert.Len(t, got, 1)
	})

	t.Run("delete tags", func(t *testing.T) {
		require.NoError(t, m.DeleteObjectTagging(ctx, "bucket1", "file.txt"))

		got, err := m.GetObjectTagging(ctx, "bucket1", "file.txt")
		require.NoError(t, err)
		assert.Empty(t, got)
	})

	t.Run("object not found", func(t *testing.T) {
		err := m.PutObjectTagging(ctx, "bucket1", "missing.txt", map[string]string{"a": "bucket"})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "not found")

		_, err = m.GetObjectTagging(ctx, "bucket1", "missing.txt")
		require.Error(t, err)
		assert.Contains(t, err.Error(), "not found")

		err = m.DeleteObjectTagging(ctx, "bucket1", "missing.txt")
		require.Error(t, err)
		assert.Contains(t, err.Error(), "not found")
	})

	t.Run("bucket not found", func(t *testing.T) {
		err := m.PutObjectTagging(ctx, "no-bucket", "file.txt", map[string]string{"a": "bucket"})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "not found")

		_, err = m.GetObjectTagging(ctx, "no-bucket", "file.txt")
		require.Error(t, err)
		assert.Contains(t, err.Error(), "not found")

		err = m.DeleteObjectTagging(ctx, "no-bucket", "file.txt")
		require.Error(t, err)
		assert.Contains(t, err.Error(), "not found")
	})
}

func TestBucketTagging(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()

	require.NoError(t, m.CreateBucket(ctx, "bucket1"))

	t.Run("put and get tags", func(t *testing.T) {
		tags := map[string]string{"env": "prod", "team": "infra"}
		require.NoError(t, m.PutBucketTagging(ctx, "bucket1", tags))

		got, err := m.GetBucketTagging(ctx, "bucket1")
		require.NoError(t, err)
		assert.Equal(t, "prod", got["env"])
		assert.Equal(t, "infra", got["team"])
		assert.Len(t, got, 2)
	})

	t.Run("replace tags", func(t *testing.T) {
		newTags := map[string]string{"env": "dev"}
		require.NoError(t, m.PutBucketTagging(ctx, "bucket1", newTags))

		got, err := m.GetBucketTagging(ctx, "bucket1")
		require.NoError(t, err)
		assert.Equal(t, "dev", got["env"])
		assert.Len(t, got, 1)
	})

	t.Run("delete tags", func(t *testing.T) {
		require.NoError(t, m.DeleteBucketTagging(ctx, "bucket1"))

		got, err := m.GetBucketTagging(ctx, "bucket1")
		require.NoError(t, err)
		assert.Empty(t, got)
	})

	t.Run("bucket not found", func(t *testing.T) {
		err := m.PutBucketTagging(ctx, "no-bucket", map[string]string{"a": "bucket"})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "not found")

		_, err = m.GetBucketTagging(ctx, "no-bucket")
		require.Error(t, err)
		assert.Contains(t, err.Error(), "not found")

		err = m.DeleteBucketTagging(ctx, "no-bucket")
		require.Error(t, err)
		assert.Contains(t, err.Error(), "not found")
	})
}

func TestCORSConfig(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()

	require.NoError(t, m.CreateBucket(ctx, "bucket1"))

	t.Run("put and get", func(t *testing.T) {
		cfg := driver.CORSConfig{
			Rules: []driver.CORSRule{
				{
					AllowedOrigins: []string{"https://example.com"},
					AllowedMethods: []string{"GET", "PUT"},
					AllowedHeaders: []string{"Content-Type"},
					ExposeHeaders:  []string{"ETag"},
					MaxAgeSeconds:  3600,
				},
			},
		}
		require.NoError(t, m.PutCORSConfig(ctx, "bucket1", cfg))

		got, err := m.GetCORSConfig(ctx, "bucket1")
		require.NoError(t, err)
		require.Len(t, got.Rules, 1)
		assert.Equal(t, []string{"https://example.com"}, got.Rules[0].AllowedOrigins)
		assert.Equal(t, []string{"GET", "PUT"}, got.Rules[0].AllowedMethods)
		assert.Equal(t, []string{"Content-Type"}, got.Rules[0].AllowedHeaders)
		assert.Equal(t, []string{"ETag"}, got.Rules[0].ExposeHeaders)
		assert.Equal(t, 3600, got.Rules[0].MaxAgeSeconds)
	})

	t.Run("get without config", func(t *testing.T) {
		require.NoError(t, m.CreateBucket(ctx, "no-cors"))
		_, err := m.GetCORSConfig(ctx, "no-cors")
		require.Error(t, err)
		assert.Contains(t, err.Error(), "no CORS")
	})

	t.Run("delete config", func(t *testing.T) {
		require.NoError(t, m.DeleteCORSConfig(ctx, "bucket1"))

		_, err := m.GetCORSConfig(ctx, "bucket1")
		require.Error(t, err)
		assert.Contains(t, err.Error(), "no CORS")
	})

	t.Run("bucket not found", func(t *testing.T) {
		err := m.PutCORSConfig(ctx, "no-bucket", driver.CORSConfig{})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "not found")

		_, err = m.GetCORSConfig(ctx, "no-bucket")
		require.Error(t, err)
		assert.Contains(t, err.Error(), "not found")

		err = m.DeleteCORSConfig(ctx, "no-bucket")
		require.Error(t, err)
		assert.Contains(t, err.Error(), "not found")
	})
}

func TestEncryptionConfig(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()

	require.NoError(t, m.CreateBucket(ctx, "bucket1"))

	t.Run("put and get AES256", func(t *testing.T) {
		cfg := driver.EncryptionConfig{
			Enabled:   true,
			Algorithm: "AES256",
		}
		require.NoError(t, m.PutEncryptionConfig(ctx, "bucket1", cfg))

		got, err := m.GetEncryptionConfig(ctx, "bucket1")
		require.NoError(t, err)
		assert.True(t, got.Enabled)
		assert.Equal(t, "AES256", got.Algorithm)
		assert.Empty(t, got.KeyID)
	})

	t.Run("put with KMS key", func(t *testing.T) {
		cfg := driver.EncryptionConfig{
			Enabled:   true,
			Algorithm: "aws:kms",
			KeyID:     "projects/test-project/locations/global/keyRings/my-ring/cryptoKeys/my-key",
		}
		require.NoError(t, m.PutEncryptionConfig(ctx, "bucket1", cfg))

		got, err := m.GetEncryptionConfig(ctx, "bucket1")
		require.NoError(t, err)
		assert.True(t, got.Enabled)
		assert.Equal(t, "aws:kms", got.Algorithm)
		assert.Equal(t, "projects/test-project/locations/global/keyRings/my-ring/cryptoKeys/my-key", got.KeyID)
	})

	t.Run("get without config", func(t *testing.T) {
		require.NoError(t, m.CreateBucket(ctx, "no-enc"))
		_, err := m.GetEncryptionConfig(ctx, "no-enc")
		require.Error(t, err)
		assert.Contains(t, err.Error(), "no encryption")
	})

	t.Run("bucket not found", func(t *testing.T) {
		err := m.PutEncryptionConfig(ctx, "no-bucket", driver.EncryptionConfig{})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "not found")

		_, err = m.GetEncryptionConfig(ctx, "no-bucket")
		require.Error(t, err)
		assert.Contains(t, err.Error(), "not found")
	})
}

// newMonitoringMock creates a Cloud Monitoring mock for testing metric emission.
func newMonitoringMock(opts *config.Options) *monitoringMock {
	return &monitoringMock{
		data: make(map[string][]mondriver.MetricDatum),
		opts: opts,
	}
}

// monitoringMock is a minimal in-memory monitoring implementation for testing.
type monitoringMock struct {
	data map[string][]mondriver.MetricDatum
	opts *config.Options
}

func (m *monitoringMock) PutMetricData(_ context.Context, data []mondriver.MetricDatum) error {
	for _, d := range data {
		key := d.Namespace + "/" + d.MetricName
		m.data[key] = append(m.data[key], d)
	}

	return nil
}

func (m *monitoringMock) GetMetricData(
	_ context.Context, input mondriver.GetMetricInput,
) (*mondriver.MetricDataResult, error) {
	key := input.Namespace + "/" + input.MetricName
	datums := m.data[key]

	var timestamps []time.Time

	var values []float64

	for _, d := range datums {
		if !d.Timestamp.Before(input.StartTime) && !d.Timestamp.After(input.EndTime) {
			timestamps = append(timestamps, d.Timestamp)
			values = append(values, d.Value)
		}
	}

	return &mondriver.MetricDataResult{Timestamps: timestamps, Values: values}, nil
}

func (m *monitoringMock) ListMetrics(_ context.Context, _ string) ([]string, error) {
	return nil, nil
}

func (m *monitoringMock) CreateAlarm(_ context.Context, _ mondriver.AlarmConfig) error {
	return nil
}

func (m *monitoringMock) DeleteAlarm(_ context.Context, _ string) error {
	return nil
}

func (m *monitoringMock) DescribeAlarms(_ context.Context, _ []string) ([]mondriver.AlarmInfo, error) {
	return nil, nil
}

func (m *monitoringMock) SetAlarmState(_ context.Context, _, _, _ string) error {
	return nil
}

func (m *monitoringMock) CreateNotificationChannel(_ context.Context, _ mondriver.NotificationChannelConfig) (*mondriver.NotificationChannelInfo, error) {
	return nil, nil
}

func (m *monitoringMock) DeleteNotificationChannel(_ context.Context, _ string) error {
	return nil
}

func (m *monitoringMock) GetNotificationChannel(_ context.Context, _ string) (*mondriver.NotificationChannelInfo, error) {
	return nil, nil
}

func (m *monitoringMock) ListNotificationChannels(_ context.Context) ([]mondriver.NotificationChannelInfo, error) {
	return nil, nil
}

func (m *monitoringMock) GetAlarmHistory(_ context.Context, _ string, _ int) ([]mondriver.AlarmHistoryEntry, error) {
	return nil, nil
}

// TestInvalidObjectNames checks the driver writes that do not share the wire
// layer's write path.
func TestInvalidObjectNames(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()
	require.NoError(t, m.CreateBucket(ctx, "names"))
	require.NoError(t, m.PutObject(ctx, "names", "src", []byte("data"), "", nil))

	for _, name := range []string{"", ".", "..", "a\nb"} {
		requireCode(t, m.PutObject(ctx, "names", name, nil, "", nil), cerrors.InvalidArgument)
		requireCode(t, m.CopyObject(ctx, "names", name, driver.CopySource{Bucket: "names", Key: "src"}), cerrors.InvalidArgument)

		_, err := m.CreateMultipartUpload(ctx, "names", name, "")
		requireCode(t, err, cerrors.InvalidArgument)
	}

	list, err := m.ListObjects(ctx, "names", driver.ListOptions{})
	require.NoError(t, err)
	require.Len(t, list.Objects, 1)
}

// TestMultipartUploadKeyBinding checks that an upload can be used only with the
// object name it was started for.
func TestMultipartUploadKeyBinding(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()
	require.NoError(t, m.CreateBucket(ctx, "bind"))

	up, err := m.CreateMultipartUpload(ctx, "bind", "valid.txt", "")
	require.NoError(t, err)

	part, err := m.UploadPart(ctx, "bind", "valid.txt", up.UploadID, 1, []byte("data"))
	require.NoError(t, err)

	parts := []driver.UploadPart{*part}

	for _, name := range []string{"", ".", "..", "a\nb", "other.txt"} {
		requireCode(t, m.CompleteMultipartUpload(ctx, "bind", name, up.UploadID, parts), cerrors.NotFound)
		requireCode(t, m.AbortMultipartUpload(ctx, "bind", name, up.UploadID), cerrors.NotFound)

		_, err = m.UploadPart(ctx, "bind", name, up.UploadID, 1, []byte("changed"))
		requireCode(t, err, cerrors.NotFound)

		_, err = m.ListParts(ctx, "bind", name, up.UploadID)
		requireCode(t, err, cerrors.NotFound)
	}

	list, err := m.ListObjects(ctx, "bind", driver.ListOptions{})
	require.NoError(t, err)
	require.Empty(t, list.Objects)

	require.NoError(t, m.CompleteMultipartUpload(ctx, "bind", "valid.txt", up.UploadID, parts))

	obj, err := m.GetObject(ctx, "bind", "valid.txt")
	require.NoError(t, err)
	require.Equal(t, []byte("data"), obj.Data)
}

// TestSetBucketAttrsValidation covers the location and storage class checks for
// callers of the Go API.
func TestSetBucketAttrsValidation(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()
	requireNoError(t, m.CreateBucket(ctx, "attrs"))

	for _, location := range []string{
		"US", "eu", "Asia", "NAM4", "eur8", "ASIA1", "us-central1", "EUROPE-WEST12", "ME-CENTRAL2", // fixed codes
		"AU", "CA", "DE", "IN", "IT", // configurable dual-regions
		"us-central1-a", "US-CENTRAL1-AI1A", // zones
	} {
		requireNoError(t, m.SetBucketAttrsGCS(ctx, "attrs", location, ""))

		attrs, err := m.BucketAttrsGCS(ctx, "attrs")
		requireNoError(t, err)
		assertEqual(t, strings.ToUpper(location), attrs.Location)
	}

	for _, bad := range [][2]string{
		{"MARS-1", ""}, {"US-EAST9", ""}, {"mars-1-a", ""}, {"us-central1-", ""}, {"us-central1-a-b", ""}, {"US ", ""},
		{"EU", "FAKE_CLASS"},
	} {
		if err := m.SetBucketAttrsGCS(ctx, "attrs", bad[0], bad[1]); !cerrors.IsInvalidArgument(err) {
			t.Errorf("location %q class %q: got %v, want InvalidArgument", bad[0], bad[1], err)
		}
	}

	attrs, err := m.BucketAttrsGCS(ctx, "attrs")
	requireNoError(t, err)
	assertEqual(t, "US-CENTRAL1-AI1A", attrs.Location)
}

func TestBucketConditionsAndMissingBucket(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()

	require.NoError(t, m.CreateBucket(ctx, "bkt"))
	require.NoError(t, m.TouchBucket(ctx, "bkt")) // metageneration 2

	one, two := int64(1), int64(2)

	for name, tc := range map[string]struct {
		pre  driver.GCSPrecondition
		want string // the message of the failed condition, empty when all hold
	}{
		"no condition":       {},
		"match holds":        {pre: driver.GCSPrecondition{IfMetagenerationMatch: &two}},
		"match fails":        {driver.GCSPrecondition{IfMetagenerationMatch: &one}, "conditionNotMet: ifMetagenerationMatch"},
		"not match holds":    {pre: driver.GCSPrecondition{IfMetagenerationNotMatch: &one}},
		"not match fails":    {driver.GCSPrecondition{IfMetagenerationNotMatch: &two}, "conditionNotMet: ifMetagenerationNotMatch"},
		"match goes first":   {driver.GCSPrecondition{IfMetagenerationMatch: &one, IfMetagenerationNotMatch: &two}, "conditionNotMet: ifMetagenerationMatch"},
		"both conditions ok": {pre: driver.GCSPrecondition{IfMetagenerationMatch: &two, IfMetagenerationNotMatch: &one}},
	} {
		t.Run(name, func(t *testing.T) {
			err := m.CheckBucketConditionGCS(ctx, "bkt", tc.pre)
			if tc.want == "" {
				require.NoError(t, err)
				return
			}

			require.Equal(t, driver.GCSReasonConditionNotMet, cerrors.ReasonOf(err))
			assert.Equal(t, tc.want, cerrors.Message(err))
		})
	}

	// A missing bucket is not found, whatever the condition.
	for _, pre := range []driver.GCSPrecondition{{}, {IfMetagenerationMatch: &one}} {
		err := m.CheckBucketConditionGCS(ctx, "missing", pre)
		requireCode(t, err, cerrors.NotFound)
		assert.Equal(t, `bucket "missing" not found`, cerrors.Message(err))
	}
}

type chunkCase struct {
	ContentRange                  string
	Start, End, Total, Size, Held int64
}

func TestCheckUploadChunkGCS(t *testing.T) {

	for name, tc := range map[string]struct {
		chunk chunkCase
		want  string
	}{
		"full chunk":         {chunk: chunkCase{ContentRange: "bytes 0-4/10", End: 4, Total: 10, Size: 5}},
		"unknown total":      {chunk: chunkCase{ContentRange: "bytes 5-9/*", Start: 5, End: 9, Total: -1, Size: 5, Held: 5}},
		"probe":              {chunk: chunkCase{ContentRange: "bytes */10", End: -1, Total: 10, Held: 5}},
		"probe of all bytes": {chunk: chunkCase{ContentRange: "bytes */5", End: -1, Total: 5, Held: 5}},
		"empty object":       {chunk: chunkCase{ContentRange: "bytes */0", End: -1}},
		"body longer":        {chunkCase{ContentRange: "bytes 0-4/10", End: 4, Total: 10, Size: 8}, sizeProblem(8, 5, "bytes 0-4/10")},
		"body shorter":       {chunkCase{ContentRange: "bytes 0-9/10", End: 9, Total: 10, Size: 5}, sizeProblem(5, 10, "bytes 0-9/10")},
		"probe with a body":  {chunkCase{ContentRange: "bytes */10", End: -1, Total: 10, Size: 3}, sizeProblem(3, 0, "bytes */10")},
		"holds more than total": {
			chunkCase{ContentRange: "bytes */3", End: -1, Total: 3, Held: 5},
			`Invalid request. The upload already holds 5 byte(s), more than Content-Range "bytes */3" declares.`,
		},
		"whole object": {chunk: chunkCase{End: 4, Total: 5, Size: 5, Held: 2}},
		"holds more than the whole object": {
			chunkCase{End: 1, Total: 2, Size: 2, Held: 5},
			"Invalid request. The upload already holds 5 byte(s), more than the 2 byte(s) of the object in the request body.",
		},
	} {
		t.Run(name, func(t *testing.T) {
			c := tc.chunk
			var chunk *driver.GCSUploadChunk
			if c.ContentRange != "" {
				chunk = &driver.GCSUploadChunk{ContentRange: c.ContentRange, Start: c.Start, End: c.End, Total: c.Total}
			}
			err := checkUploadChunk(chunk, c.Size, c.Held)
			if tc.want == "" {
				require.NoError(t, err)
				return
			}

			requireCode(t, err, cerrors.InvalidArgument)
			assert.Equal(t, tc.want, cerrors.Message(err))
		})
	}
}

func sizeProblem(got, want int, contentRange string) string {
	return fmt.Sprintf("Invalid request. There were %d byte(s) in the request body. "+
		"There should have been %d byte(s) according to the Content-Range header %q.", got, want, contentRange)
}

// TestNullEncryptionFromOldSnapshot: an older writer could save a JSON null
// encryption setting, which a later key update must replace.
func TestNullEncryptionFromOldSnapshot(t *testing.T) {
	ctx := context.Background()
	src, _ := newClockMock(t)
	require.NoError(t, src.editSettings("bkt", func(s *bucketSettings) error {
		s.extras = map[string]json.RawMessage{extraEncryption: json.RawMessage("null")}
		return nil
	}))

	seg, err := snapshottest.Take(ctx, src, snapshot.Options{IncludeBodies: true})
	require.NoError(t, err)

	dst, _ := newClockMock(t)
	require.NoError(t, dst.Restore(ctx, seg))

	const key = `{"defaultKmsKeyName":"projects/p/locations/us/keyRings/r/cryptoKeys/k"}`
	require.NoError(t, dst.SetBucketExtrasGCS(ctx, "bkt", map[string]json.RawMessage{extraEncryption: json.RawMessage(key)}))

	_, extras, err := dst.BucketSettingsGCS(ctx, "bkt")
	require.NoError(t, err)
	assert.JSONEq(t, key, string(extras[extraEncryption]))
}

// TestBucketIAMConditionsNeedUniformAccess: a conditional binding is accepted
// only on a bucket with uniform bucket-level access.
func TestBucketIAMConditionsNeedUniformAccess(t *testing.T) {
	ctx := context.Background()
	m, _ := newClockMock(t)
	policy := []byte(`{"version":3,"bindings":[{"role":"roles/storage.objectViewer",` +
		`"members":["user:a@example.com"],"condition":{"title":"t","expression":"true"}}]}`)

	_, err := m.CompareAndSetBucketIAMPolicy(ctx, "bkt", "", policy)
	assert.True(t, cerrors.IsInvalidArgument(err), "got %v", err)

	on := true
	require.NoError(t, m.SetBucketIAMConfigGCS(ctx, "bkt", &on, ""))

	_, err = m.CompareAndSetBucketIAMPolicy(ctx, "bkt", "", policy)
	require.NoError(t, err)
}

// TestValidateLocation: a create can check its location before the bucket
// exists.
func TestValidateLocation(t *testing.T) {
	m, _ := newClockMock(t)

	for _, ok := range []string{"", "us-central1", "EU"} {
		assert.NoError(t, m.ValidateLocationGCS(context.Background(), ok))
	}

	err := m.ValidateLocationGCS(context.Background(), "mars-1")
	assert.True(t, cerrors.IsInvalidArgument(err), "got %v", err)
}
