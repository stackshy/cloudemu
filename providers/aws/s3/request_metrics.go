package s3

import (
	"context"
	"slices"
	"strings"
	"time"

	mondriver "github.com/stackshy/cloudemu/v2/services/monitoring/driver"
	"github.com/stackshy/cloudemu/v2/services/storage/driver"
)

// requestMetricNamespace holds the CloudWatch request metrics of S3.
// https://docs.aws.amazon.com/AmazonS3/latest/userguide/metrics-dimensions.html
const requestMetricNamespace = "AWS/S3"

// requestMetricInterval is how often S3 publishes its request metrics.
const requestMetricInterval = time.Minute

// The first status of the client and of the server errors.
const (
	clientErrors = 400
	serverErrors = 500
)

// The request metrics that count one kind of request.
const (
	metricGetRequests    = "GetRequests"
	metricPutRequests    = "PutRequests"
	metricDeleteRequests = "DeleteRequests"
	metricHeadRequests   = "HeadRequests"
	metricPostRequests   = "PostRequests"
	metricListRequests   = "ListRequests"
)

// kindMetric returns the metric that counts requests of one kind of operation,
// named by the start of its operations. It is empty for the others, which
// count in AllRequests only.
func kindMetric(op string) string {
	for _, k := range [...]struct{ metric, prefixes string }{
		{metricGetRequests, "GetObj"},
		{metricPutRequests, "PutObject CopyObj UploadPart"},
		{metricDeleteRequests, "DeleteObj AbortMultipart"},
		{metricHeadRequests, "Head"},
		{metricPostRequests, "CreateMultipart CompleteMultipart Restore"},
		{metricListRequests, "ListObject"},
	} {
		for _, p := range strings.Fields(k.prefixes) {
			if strings.HasPrefix(op, p) {
				return k.metric
			}
		}
	}

	return ""
}

// RecordRequestMetrics implements driver.RequestMetricsRecorder: it puts the
// CloudWatch request metrics of one request once for every metrics
// configuration of the bucket it matches, and none for a bucket without one. A
// copy is also a GET of its source, which counts in the source's bucket.
//
//cloudemu:nointercept the sink the server reports every request to; no AWS operation
func (m *Mock) RecordRequestMetrics(ctx context.Context, bucket, key, op string, res driver.RequestResult) {
	m.putRequestData(ctx, bucket, key, requestData(op, res))

	if src := res.CopySource; src.Bucket != "" {
		m.putRequestData(ctx, src.Bucket, src.Key, []mondriver.MetricDatum{requestDatum(metricGetRequests, 1, "Count")})
	}
}

// putRequestData puts data once for every metrics configuration of the bucket
// that a request for key matches, stamped with the minute S3 publishes them for.
func (m *Mock) putRequestData(ctx context.Context, bucket, key string, data []mondriver.MetricDatum) {
	if m.monitoring == nil {
		return
	}

	bkt, ok := m.buckets.Get(bucket)
	if !ok {
		return
	}

	minute := m.opts.Clock.Now().Truncate(requestMetricInterval)

	for _, cfg := range bkt.config.Load().metrics {
		if !bkt.matchesFilter(cfg.Filter, key) {
			continue
		}

		dims := map[string]string{dimBucketName: bucket, "FilterId": cfg.ID}

		put := slices.Clone(data)
		for i := range put {
			put[i].Dimensions, put[i].Timestamp = dims, minute
		}

		_ = m.monitoring.PutMetricData(ctx, put)
	}
}

// matchesFilter reports whether a request for key passes f. A bucket-level
// request, which has no key, passes no filter. The tags are those the object
// has after the request, so a tag filter never matches a deleted object, and
// no request comes through an access point.
func (b *bucketMeta) matchesFilter(f *driver.MetricsFilter, key string) bool {
	if f == nil {
		return true
	}

	if key == "" || f.AccessPointARN != "" || (f.Prefix != nil && !strings.HasPrefix(key, *f.Prefix)) {
		return false
	}

	if len(f.Tags) == 0 {
		return true
	}

	obj, ok := b.objects.Get(key)

	return ok && hasTags(obj.Tags, f.Tags)
}

func hasTags(tags, want map[string]string) bool {
	for k, v := range want {
		if got, ok := tags[k]; !ok || got != v {
			return false
		}
	}

	return true
}

func requestDatum(name string, value float64, unit string) mondriver.MetricDatum {
	return mondriver.MetricDatum{Namespace: requestMetricNamespace, MetricName: name, Value: value, Unit: unit}
}

// requestData is the datapoints of one request. The error metrics are 0 or 1
// for every request, so their average is the error rate.
func requestData(op string, res driver.RequestResult) []mondriver.MetricDatum {
	data := []mondriver.MetricDatum{
		requestDatum("AllRequests", 1, "Count"),
		requestDatum("4xxErrors", boolCount(res.Status >= clientErrors && res.Status < serverErrors), "Count"),
		requestDatum("5xxErrors", boolCount(res.Status >= serverErrors), "Count"),
		requestDatum("FirstByteLatency", milliseconds(res.FirstByte), "Milliseconds"),
		requestDatum("TotalRequestLatency", milliseconds(res.Total), "Milliseconds"),
	}

	if name := kindMetric(op); name != "" {
		data = append(data, requestDatum(name, 1, "Count"))
	}

	if res.BytesReceived > 0 {
		data = append(data, requestDatum("BytesUploaded", float64(res.BytesReceived), "Bytes"))
	}

	if res.BytesSent > 0 {
		data = append(data, requestDatum("BytesDownloaded", float64(res.BytesSent), "Bytes"))
	}

	return data
}

func boolCount(b bool) float64 {
	if b {
		return 1
	}

	return 0
}

func milliseconds(d time.Duration) float64 { return float64(d) / float64(time.Millisecond) }
