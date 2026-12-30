package s3

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/providers/aws/cloudwatch"
	mondriver "github.com/stackshy/cloudemu/v2/services/monitoring/driver"
	"github.com/stackshy/cloudemu/v2/services/storage/driver"
)

func newMetricsMock(t *testing.T) (*Mock, *cloudwatch.Mock, *config.FakeClock) {
	t.Helper()

	fc := config.NewFakeClock(time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC))
	opts := config.NewOptions(config.WithClock(fc), config.WithRegion("us-east-1"))
	m, cw := New(opts), cloudwatch.New(opts)
	m.SetMonitoring(cw)
	requireNoError(t, m.CreateBucket(context.Background(), "bkt"))

	return m, cw, fc
}

// metricSum returns the sum of a request metric of one configuration, and
// false when it has no datapoint.
func metricSum(t *testing.T, cw *cloudwatch.Mock, fc *config.FakeClock, name, filter string) (float64, bool) {
	t.Helper()

	res, err := cw.GetMetricData(context.Background(), mondriver.GetMetricInput{
		Namespace: "AWS/S3", MetricName: name, Dimensions: map[string]string{"BucketName": "bkt", "FilterId": filter},
		StartTime: fc.Now().Add(-time.Hour), EndTime: fc.Now().Add(time.Hour), Period: 7200, Stat: "Sum",
	})
	requireNoError(t, err)

	sum := 0.0
	for _, v := range res.Values {
		sum += v
	}

	return sum, len(res.Values) > 0
}

func TestRequestMetricsNeedAConfiguration(t *testing.T) {
	m, cw, _ := newMetricsMock(t)
	ctx := context.Background()

	requireNoError(t, m.PutObject(ctx, "bkt", "key", []byte("hello"), "text/plain", nil))
	m.RecordRequestMetrics(ctx, "bkt", "key", "PutObject", driver.RequestResult{Status: 200})
	m.RecordRequestMetrics(ctx, "missing", "key", "PutObject", driver.RequestResult{Status: 404})

	names, err := cw.ListMetrics(ctx, "AWS/S3")
	requireNoError(t, err)
	assertEqual(t, 0, len(names))
}

func TestRequestMetricsFilters(t *testing.T) {
	m, cw, fc := newMetricsMock(t)
	ctx := context.Background()
	prefix, empty := "docs/", ""

	for id, f := range map[string]*driver.MetricsFilter{
		"all": nil, "prefix": {Prefix: &prefix}, "empty": {Prefix: &empty}, "tag": {Tags: map[string]string{"class": "blue"}},
		"both": {Prefix: &prefix, Tags: map[string]string{"class": "blue"}}, "point": {AccessPointARN: "arn:aws:s3:us-east-1:1:accesspoint/a"},
	} {
		requireNoError(t, m.PutBucketMetricsConfiguration(ctx, "bkt", id, driver.MetricsConfiguration{ID: id, Filter: f}))
	}

	for key, class := range map[string]string{"docs/blue": "blue", "docs/red": "red", "blue": "blue"} {
		requireNoError(t, m.PutObject(ctx, "bkt", key, nil, "", nil))
		requireNoError(t, m.PutObjectTagging(ctx, "bkt", key, map[string]string{"class": class}))
		m.RecordRequestMetrics(ctx, "bkt", key, "GetObject", driver.RequestResult{Status: 200})
	}

	m.RecordRequestMetrics(ctx, "bkt", "docs/missing", "GetObject", driver.RequestResult{Status: 404})
	m.RecordRequestMetrics(ctx, "bkt", "", "ListObjects", driver.RequestResult{Status: 200})

	for id, want := range map[string]float64{"all": 5, "prefix": 3, "empty": 4, "tag": 2, "both": 1, "point": 0} {
		if got, _ := metricSum(t, cw, fc, "AllRequests", id); got != want {
			t.Errorf("AllRequests of %s = %v, want %v", id, got, want)
		}
	}
}

func TestRequestMetricsOfAnOperation(t *testing.T) {
	kinds := []string{"GetRequests", "PutRequests", "DeleteRequests", "HeadRequests", "PostRequests", "ListRequests", "CopyRequests"}

	tests := []struct {
		op, kind     string
		status       int
		is4xx, is5xx float64
		src          driver.CopySource
	}{
		{op: "GetObject", kind: "GetRequests", status: 200},
		{op: "PutObject", kind: "PutRequests", status: 403, is4xx: 1},
		{op: "CopyObject", kind: "PutRequests", status: 200},
		{op: "DeleteObject", kind: "DeleteRequests", status: 204},
		{op: "DeleteObjects", kind: "DeleteRequests", status: 200},
		{op: "HeadObject", kind: "HeadRequests", status: 499, is4xx: 1},
		{op: "CreateMultipartUpload", kind: "PostRequests", status: 200},
		{op: "ListObjects", kind: "ListRequests", status: 503, is5xx: 1},
		{op: "GetBucketPolicy", status: 304},
		{op: "ListParts", status: 200},
		{op: "ListMultipartUploads", status: 200},
		{op: "CopyObject", kind: "PutRequests GetRequests", status: 200, src: driver.CopySource{Bucket: "bkt", Key: "from"}},
	}

	for _, tc := range tests {
		t.Run(tc.op, func(t *testing.T) {
			m, cw, fc := newMetricsMock(t)
			requireNoError(t, m.PutBucketMetricsConfiguration(context.Background(), "bkt", "all", driver.MetricsConfiguration{ID: "all"}))

			m.RecordRequestMetrics(context.Background(), "bkt", "k", tc.op, driver.RequestResult{
				Status: tc.status, BytesReceived: 7, BytesSent: 9, FirstByte: 2 * time.Millisecond, Total: 1500 * time.Microsecond,
				CopySource: tc.src,
			})

			want := map[string]float64{
				"AllRequests": 1, "4xxErrors": tc.is4xx, "5xxErrors": tc.is5xx, "BytesUploaded": 7, "BytesDownloaded": 9,
				"FirstByteLatency": 2, "TotalRequestLatency": 1.5,
			}
			for name, v := range want {
				if got, ok := metricSum(t, cw, fc, name, "all"); !ok || got != v {
					t.Errorf("%s = %v (present %v), want %v", name, got, ok, v)
				}
			}

			for _, kind := range kinds {
				if got, ok := metricSum(t, cw, fc, kind, "all"); ok != slices.Contains(strings.Fields(tc.kind), kind) || (ok && got != 1) {
					t.Errorf("%s = %v (present %v), want only %q", kind, got, ok, tc.kind)
				}
			}
		})
	}
}

// TestRequestMetricsOfACopySource: a copy counts in GetRequests of the bucket
// it reads, under the configurations whose filter the source passes, and in
// nothing else there.
func TestRequestMetricsOfACopySource(t *testing.T) {
	m, cw, fc := newMetricsMock(t)
	ctx := context.Background()

	requireNoError(t, m.CreateBucket(ctx, "dst"))

	for _, id := range []string{"docs", "logs"} {
		prefix := id + "/"
		f := &driver.MetricsFilter{Prefix: &prefix}
		requireNoError(t, m.PutBucketMetricsConfiguration(ctx, "bkt", id, driver.MetricsConfiguration{ID: id, Filter: f}))
	}

	m.RecordRequestMetrics(ctx, "dst", "logs/a", "CopyObject", driver.RequestResult{
		Status: 200, BytesSent: 9, CopySource: driver.CopySource{Bucket: "bkt", Key: "docs/a"},
	})

	if got, _ := metricSum(t, cw, fc, "GetRequests", "docs"); got != 1 {
		t.Errorf("GetRequests of the source = %v, want 1", got)
	}

	if _, ok := metricSum(t, cw, fc, "GetRequests", "logs"); ok {
		t.Error("GetRequests counts under a filter the source does not pass")
	}

	for _, name := range []string{"AllRequests", "PutRequests", "BytesDownloaded", "4xxErrors"} {
		if _, ok := metricSum(t, cw, fc, name, "docs"); ok {
			t.Errorf("%s counts for the source of a copy", name)
		}
	}
}

func TestRequestMetricsWithoutBodies(t *testing.T) {
	m, cw, fc := newMetricsMock(t)
	requireNoError(t, m.PutBucketMetricsConfiguration(context.Background(), "bkt", "all", driver.MetricsConfiguration{ID: "all"}))
	m.RecordRequestMetrics(context.Background(), "bkt", "k", "HeadObject", driver.RequestResult{Status: 200})

	for _, name := range []string{"BytesUploaded", "BytesDownloaded"} {
		if _, ok := metricSum(t, cw, fc, name, "all"); ok {
			t.Errorf("%s has a datapoint for a request without a body", name)
		}
	}
}

// S3 publishes its request metrics once a minute, so a minute of requests is
// one datapoint, whatever their number.
func TestRequestMetricsAreOneDatapointAMinute(t *testing.T) {
	m, cw, fc := newMetricsMock(t)
	ctx := context.Background()
	start := fc.Now()

	requireNoError(t, m.PutBucketMetricsConfiguration(ctx, "bkt", "all", driver.MetricsConfiguration{ID: "all"}))

	const seconds = 90

	for i := range seconds {
		m.RecordRequestMetrics(ctx, "bkt", "key", "GetObject", driver.RequestResult{Status: 200, Total: time.Duration(i+1) * time.Millisecond})
		fc.Advance(time.Second)
	}

	for stat, want := range map[string][]float64{
		"SampleCount": {60, 30}, "Sum": {1830, 2265}, "Minimum": {1, 61}, "Maximum": {60, 90}, "p50": {30, 75},
	} {
		res, err := cw.GetMetricData(ctx, mondriver.GetMetricInput{
			Namespace: "AWS/S3", MetricName: "TotalRequestLatency", Dimensions: map[string]string{"BucketName": "bkt", "FilterId": "all"},
			StartTime: start, EndTime: fc.Now(), Period: 1, Stat: stat,
		})
		requireNoError(t, err)

		if !slices.Equal(res.Values, want) || !slices.Equal(res.Timestamps, []time.Time{start, start.Add(time.Minute)}) {
			t.Errorf("%s = %v at %v, want %v, one a minute", stat, res.Values, res.Timestamps, want)
		}
	}
}

func TestMetricsConfiguration(t *testing.T) {
	m := newTestMock()
	ctx := context.Background()
	requireNoError(t, m.CreateBucket(ctx, "bkt"))

	prefix := "a/"
	tags := map[string]string{"k": "v"}

	for _, id := range []string{"b", "c", "a"} {
		requireNoError(t, m.PutBucketMetricsConfiguration(ctx, "bkt", id, driver.MetricsConfiguration{
			ID: id, Filter: &driver.MetricsFilter{Prefix: &prefix, Tags: tags},
		}))
	}

	// What the caller holds is a copy, on the way in and out.
	tags["k"], prefix = "changed", "changed"

	got, err := m.GetBucketMetricsConfiguration(ctx, "bkt", "a")
	requireNoError(t, err)

	got.Filter.Tags["k"] = "changed too"

	list, err := m.ListBucketMetricsConfigurations(ctx, "bkt")
	requireNoError(t, err)
	assertEqual(t, 3, len(list))

	for i, id := range []string{"a", "b", "c"} {
		assertEqual(t, id, list[i].ID)
		assertEqual(t, "a/", *list[i].Filter.Prefix)
		assertEqual(t, "v", list[i].Filter.Tags["k"])
	}

	requireNoError(t, m.PutBucketMetricsConfiguration(ctx, "bkt", "b", driver.MetricsConfiguration{ID: "b"}))

	got, err = m.GetBucketMetricsConfiguration(ctx, "bkt", "b")
	requireNoError(t, err)
	assertEqual(t, true, got.Filter == nil)

	requireNoError(t, m.DeleteBucketMetricsConfiguration(ctx, "bkt", "b"))

	_, err = m.GetBucketMetricsConfiguration(ctx, "bkt", "b")
	assertEqual(t, true, errors.Is(err, driver.ErrNoMetricsConfiguration))
	assertEqual(t, true, errors.Is(m.DeleteBucketMetricsConfiguration(ctx, "bkt", "b"), driver.ErrNoMetricsConfiguration))
}

func TestMetricsConfigurationErrors(t *testing.T) {
	m := newTestMock()
	ctx := context.Background()
	requireNoError(t, m.CreateBucket(ctx, "bkt"))

	for _, id := range []string{"", "with space", string(make([]byte, 65))} {
		if err := m.PutBucketMetricsConfiguration(ctx, "bkt", id, driver.MetricsConfiguration{ID: id}); !cerrors.IsInvalidArgument(err) {
			t.Errorf("id %q: %v, want InvalidArgument", id, err)
		}
	}

	if err := m.PutBucketMetricsConfiguration(ctx, "bkt", "a", driver.MetricsConfiguration{ID: "b"}); !cerrors.IsInvalidArgument(err) {
		t.Errorf("another id in the document: %v, want InvalidArgument", err)
	}

	_, getErr := m.GetBucketMetricsConfiguration(ctx, "none", "a")
	_, listErr := m.ListBucketMetricsConfigurations(ctx, "none")

	for _, err := range []error{
		getErr, listErr, m.DeleteBucketMetricsConfiguration(ctx, "none", "a"),
		m.PutBucketMetricsConfiguration(ctx, "none", "a", driver.MetricsConfiguration{ID: "a"}),
	} {
		if !cerrors.IsNotFound(err) || errors.Is(err, driver.ErrNoMetricsConfiguration) {
			t.Errorf("missing bucket: %v", err)
		}
	}

	for i := range maxMetricsConfigurations {
		requireNoError(t, m.PutBucketMetricsConfiguration(ctx, "bkt", fmt.Sprint(i), driver.MetricsConfiguration{ID: fmt.Sprint(i)}))
	}

	err := m.PutBucketMetricsConfiguration(ctx, "bkt", "more", driver.MetricsConfiguration{ID: "more"})
	assertEqual(t, true, errors.Is(err, driver.ErrTooManyMetricsConfigurations))
	requireNoError(t, m.PutBucketMetricsConfiguration(ctx, "bkt", "7", driver.MetricsConfiguration{ID: "7"}))
}

func TestMetricsConfigurationConcurrent(t *testing.T) {
	m, _, _ := newMetricsMock(t)
	ctx := context.Background()

	var wg sync.WaitGroup

	for i := range 8 {
		wg.Go(func() {
			id := fmt.Sprint(i)
			_ = m.PutBucketMetricsConfiguration(ctx, "bkt", id, driver.MetricsConfiguration{ID: id})
			m.RecordRequestMetrics(ctx, "bkt", "k", "GetObject", driver.RequestResult{Status: 200})
			_, _ = m.ListBucketMetricsConfigurations(ctx, "bkt")
			_ = m.DeleteBucketMetricsConfiguration(ctx, "bkt", id)
		})
	}

	wg.Wait()

	list, err := m.ListBucketMetricsConfigurations(ctx, "bkt")
	requireNoError(t, err)
	assertEqual(t, 0, len(list))
}
