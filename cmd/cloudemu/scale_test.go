//go:build unix

package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/cloudwatch"
	cwtypes "github.com/aws/aws-sdk-go-v2/service/cloudwatch/types"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/sqs"

	"github.com/stackshy/cloudemu/v2/internal/sdkconfig"
	"github.com/stackshy/cloudemu/v2/internal/servetest"
	"github.com/stackshy/cloudemu/v2/persist"
)

const (
	scaleBucket    = "scale-bucket"
	scaleObjectKey = "k"
	scaleFilterID  = "all"

	// scaleGetBudget is the most the monitoring segment of a cloud may take
	// after the GETs of J01 and J04, whatever their number.
	scaleGetBudget = 64 << 10

	// j03History is how many requests the bucket of J03 has behind it, and
	// j03MaxRatio how much an alarm on a request metric may slow a GET.
	j03History  = 50_000
	j03MaxRatio = 2.0

	// j05Tick is the serve tick, j05Samples how many gauge samples follow the
	// first, and j05SampleBudget the most one gauge sample may add to the
	// CloudWatch segment.
	j05Tick         = "200ms"
	j05Samples      = 4
	j05SampleBudget = 100
	j05SampleWait   = 60 * time.Second
	j05Gauges       = 3

	// j06Small is the smaller bucket of J06, j06Lists how often each is
	// listed, and j06MaxRatio how much longer a page of the larger may take.
	j06Small    = 500
	j06Lists    = 101
	j06Page     = 10
	j06MaxRatio = 3.0
	j06Writers  = 8

	// j09Snapshots is how many snapshots J09 takes in a pull request, and
	// j09Nightly how many every night.
	j09Snapshots = 100
	j09Nightly   = 1000

	// j08StateMB is the state J08 saves and J10 restores, j08NightlyMB the one
	// of every night, both in objects of j08ObjectMB. Peak memory may be
	// j08MaxRatio times the state over an idle serve.
	j08StateMB   = 40
	j08NightlyMB = 100
	j08ObjectMB  = 4
	j08MaxRatio  = 2.5
	mebibyte     = 1 << 20
)

// TestServeScale holds the scale rows: what serve keeps, and how fast it
// answers, stays bounded as requests and resources add up.
func TestServeScale(t *testing.T) {
	runServeRows(t, []serveRow{
		{Name: "J01", Leg: servetest.LegAWS, Run: scaleRequestMetricState},
		{Name: "J03", Leg: servetest.LegAWS, Run: scaleAlarmOnRequestMetric},
		{
			Name: "J05", Leg: servetest.LegAWS, Run: scaleIdleQueues,
			Opts: []servetest.Option{servetest.WithFlags("--tick-interval", j05Tick)},
		},
		{Name: "J04-blob", Leg: servetest.LegAzure, Run: scaleBlobMetricState},
		{Name: "J04-gcs", Leg: servetest.LegGCP, Run: scaleGCSMetricState},
		{Name: "J06", Leg: servetest.LegAWS, Run: scaleListPage},
		{
			Name: "J07", Leg: servetest.LegAWS, Run: scaleSaveSize,
			Gap: &servetest.Gap{Issues: []string{"B4"}, Symptom: "over budget"},
			Opts: []servetest.Option{
				servetest.WithProviders(servetest.AWS), servetest.WithPersist("scheduled"), servetest.WithFlags("--persist-interval", "1s"),
			},
		},
		{
			Name: "J08", Leg: servetest.LegOther, Run: scaleSaveMemory,
			Opts: []servetest.Option{servetest.WithProviders(servetest.AWS), servetest.WithPersist("on-request")},
		},
		{
			Name: "J10", Leg: servetest.LegOther, Run: scaleRestoreMemory,
			Opts: []servetest.Option{servetest.WithProviders(servetest.AWS), servetest.WithPersist("on-shutdown")},
		},
		{
			Name: "J09", Leg: servetest.LegOther, Run: snapshotsUnderChurn(j09Snapshots, j09Nightly),
			Opts: []servetest.Option{servetest.WithProviders(servetest.AWS, servetest.Azure)},
		},
	})
}

// scaleRequestMetricState is J01: every S3 GET sends request metrics, and the
// CloudWatch segment of a snapshot keeps a bounded size.
func scaleRequestMetricState(t *testing.T, inst *servetest.Instance) error {
	ctx := t.Context()

	c, err := scaleObject(ctx, inst)
	if err != nil {
		return err
	}

	gets := servetest.Size(2_000, 20_000)
	if _, err := timedGets(ctx, c, gets); err != nil {
		return err
	}

	return monitoringWithinBudget(t, inst, cloudWatchSegment, gets)
}

// monitoringWithinBudget checks the size of a monitoring segment after gets
// reads of one object.
func monitoringWithinBudget(
	t *testing.T, inst *servetest.Instance, segment func(context.Context, *servetest.Instance) (string, error), gets int,
) error {
	seg, err := segment(t.Context(), inst)
	if err != nil {
		return err
	}

	t.Logf("monitoring segment after %d GETs: %d bytes", gets, len(seg))

	if len(seg) > scaleGetBudget {
		return fmt.Errorf("%w: over budget: the monitoring segment is %d bytes after %d GETs, want at most %d",
			errUnexpected, len(seg), gets, scaleGetBudget)
	}

	return nil
}

// scaleBlobMetricState is the Blob part of J04: every blob GET sends storage
// metrics, and the Azure Monitor segment of a snapshot keeps a bounded size.
func scaleBlobMetricState(t *testing.T, inst *servetest.Instance) error {
	ctx := t.Context()

	c, err := azBlobClient(inst)
	if err != nil {
		return err
	}

	if _, err := c.CreateContainer(ctx, scaleBucket, nil); err != nil {
		return fmt.Errorf("CreateContainer: %w", err)
	}

	if _, err := c.UploadBuffer(ctx, scaleBucket, scaleObjectKey, []byte("body"), nil); err != nil {
		return fmt.Errorf("UploadBuffer: %w", err)
	}

	gets := servetest.Size(2_000, 20_000)

	for range gets {
		out, err := c.DownloadStream(ctx, scaleBucket, scaleObjectKey, nil)
		if err != nil {
			return fmt.Errorf("DownloadStream: %w", err)
		}

		if err := drain(out.Body); err != nil {
			return err
		}
	}

	return monitoringWithinBudget(t, inst, azureMonitorSegment, gets)
}

// scaleGCSMetricState is the GCS part of J04: every object GET sends request
// metrics, and the Cloud Monitoring segment of a snapshot keeps a bounded size.
func scaleGCSMetricState(t *testing.T, inst *servetest.Instance) error {
	ctx := t.Context()
	bucket := gcpStorage(t, inst).Bucket(scaleBucket)

	if err := bucket.Create(ctx, defaultProject, nil); err != nil {
		return fmt.Errorf("create the bucket: %w", err)
	}

	w := bucket.Object(scaleObjectKey).NewWriter(ctx)
	if _, err := io.WriteString(w, "body"); err != nil {
		return fmt.Errorf("write the object: %w", err)
	}

	if err := w.Close(); err != nil {
		return fmt.Errorf("write the object: %w", err)
	}

	gets := servetest.Size(2_000, 20_000)

	for range gets {
		r, err := bucket.Object(scaleObjectKey).NewReader(ctx)
		if err != nil {
			return fmt.Errorf("read the object: %w", err)
		}

		if err := drain(r); err != nil {
			return err
		}
	}

	return monitoringWithinBudget(t, inst, cloudMonitoringSegment, gets)
}

// drain reads body to its end and closes it.
func drain(body io.ReadCloser) error {
	_, err := io.Copy(io.Discard, body)
	body.Close()

	if err != nil {
		return fmt.Errorf("read the body: %w", err)
	}

	return nil
}

// scaleAlarmOnRequestMetric is J03: on a bucket with a long request history,
// an alarm on the request count does not slow a GET down.
func scaleAlarmOnRequestMetric(t *testing.T, inst *servetest.Instance) error {
	ctx := t.Context()

	c, err := scaleObject(ctx, inst)
	if err != nil {
		return err
	}

	cw := awsCloudWatch(inst)
	dims := []cwtypes.Dimension{
		{Name: aws.String("BucketName"), Value: aws.String(scaleBucket)}, {Name: aws.String("FilterId"), Value: aws.String(scaleFilterID)},
	}

	if err := putRequestHistory(ctx, cw, dims); err != nil {
		return err
	}

	gets := servetest.Size(500, 5_000)

	before, err := timedGets(ctx, c, gets)
	if err != nil {
		return err
	}

	if _, err := cw.PutMetricAlarm(ctx, &cloudwatch.PutMetricAlarmInput{
		AlarmName: aws.String("scale-gets"), Namespace: aws.String("AWS/S3"), MetricName: aws.String("GetRequests"), Dimensions: dims,
		Statistic: cwtypes.StatisticSum, Period: aws.Int32(60), EvaluationPeriods: aws.Int32(1), Threshold: aws.Float64(1e9),
		ComparisonOperator: cwtypes.ComparisonOperatorGreaterThanThreshold,
	}); err != nil {
		return fmt.Errorf("PutMetricAlarm: %w", err)
	}

	after, err := timedGets(ctx, c, gets)
	if err != nil {
		return err
	}

	t.Logf("GET p50: %v without an alarm, %v with one", before, after)

	if ratio := float64(after) / float64(before); ratio > j03MaxRatio {
		return fmt.Errorf("%w: over budget: GET p50 is %v with an alarm on GetRequests and %v without, %.1f times as slow, want at most %.1f",
			errUnexpected, after, before, ratio, j03MaxRatio)
	}

	return nil
}

// putRequestHistory gives the bucket the GetRequests datapoints of
// j03History earlier requests, all inside the last minutes.
func putRequestHistory(ctx context.Context, cw *cloudwatch.Client, dims []cwtypes.Dimension) error {
	const batch = 1_000

	at := time.Now()

	for sent := 0; sent < j03History; sent += batch {
		data := make([]cwtypes.MetricDatum, batch)
		for i := range data {
			data[i] = cwtypes.MetricDatum{
				MetricName: aws.String("GetRequests"), Dimensions: dims, Value: aws.Float64(1), Unit: cwtypes.StandardUnitCount,
				Timestamp: aws.Time(at.Add(-time.Duration((sent+i)%120) * time.Second)),
			}
		}

		if _, err := cw.PutMetricData(ctx, &cloudwatch.PutMetricDataInput{Namespace: aws.String("AWS/S3"), MetricData: data}); err != nil {
			return fmt.Errorf("PutMetricData: %w", err)
		}
	}

	return nil
}

// scaleIdleQueues is J05: serve samples the gauges of every idle queue once a
// minute, and each sample adds a bounded amount of state. The state moves one
// minute into the past between samples, so the row does not wait for real
// minutes.
func scaleIdleQueues(t *testing.T, inst *servetest.Instance) error {
	ctx := t.Context()
	c := awsSQS(inst)
	queues := servetest.Size(500, 5_000)

	for i := range queues {
		if _, err := c.CreateQueue(ctx, &sqs.CreateQueueInput{QueueName: aws.String(fmt.Sprintf("idle-%05d", i))}); err != nil {
			return fmt.Errorf("CreateQueue: %w", err)
		}
	}

	first, err := sampledSegment(ctx, inst, 0)
	if err != nil {
		return err
	}

	last := first

	for range j05Samples {
		state, err := inst.Admin().Export(ctx)
		if err != nil {
			return err
		}

		if state, err = minuteOld(ctx, state); err != nil {
			return err
		}

		if err := restoreState(ctx, inst, state); err != nil {
			return err
		}

		if last, err = sampledSegment(ctx, inst, last); err != nil {
			return err
		}
	}

	perSample := float64(last-first) / float64(j05Samples*queues*j05Gauges)

	t.Logf("CloudWatch segment of %d idle queues: %d bytes after one sample, %d after %d more, %.0f bytes per gauge sample",
		queues, first, last, j05Samples, perSample)

	if perSample > j05SampleBudget {
		return fmt.Errorf("%w: over budget: one gauge sample adds %.0f bytes of state, want at most %d", errUnexpected, perSample, j05SampleBudget)
	}

	return nil
}

// scaleListPage is J06: a page of ListObjectsV2 takes as long in a large
// bucket as in a small one.
func scaleListPage(t *testing.T, inst *servetest.Instance) error {
	ctx := t.Context()
	c := awsS3(inst)
	small, large := servetest.Size(j06Small, 2*j06Small), servetest.Size(40*j06Small, 100*j06Small)

	took := make([]time.Duration, 0, 2)

	for _, n := range []int{small, large} {
		bucket := fmt.Sprintf("scale-list-%d", n)
		if err := fillBucket(ctx, c, bucket, n); err != nil {
			return err
		}

		d, err := timedPages(ctx, c, bucket, n)
		if err != nil {
			return err
		}

		took = append(took, d)
	}

	ratio := float64(took[1]) / float64(took[0])

	t.Logf("p50 of a page of %d objects: %v in a bucket of %d, %v in one of %d, ratio %.1f", j06Page, took[0], small, took[1], large, ratio)

	if ratio > j06MaxRatio {
		return fmt.Errorf("%w: over budget: a page takes %v among %d objects and %v among %d, ratio %.1f, want at most %.1f",
			errUnexpected, took[1], large, took[0], small, ratio, j06MaxRatio)
	}

	return nil
}

func listKey(i int) string { return fmt.Sprintf("logs/region=us-east-1/service=checkout/part-%06d", i) }

// fillBucket creates the bucket with n empty objects.
func fillBucket(ctx context.Context, c *s3.Client, bucket string, n int) error {
	if _, err := c.CreateBucket(ctx, &s3.CreateBucketInput{Bucket: aws.String(bucket)}); err != nil {
		return fmt.Errorf("CreateBucket: %w", err)
	}

	errs := make(chan error, j06Writers)

	for w := range j06Writers {
		go func() {
			for i := w; i < n; i += j06Writers {
				in := &s3.PutObjectInput{Bucket: aws.String(bucket), Key: aws.String(listKey(i)), Body: strings.NewReader("")}
				if _, err := c.PutObject(ctx, in); err != nil {
					errs <- fmt.Errorf("PutObject: %w", err)

					return
				}
			}

			errs <- nil
		}()
	}

	var err error
	for range j06Writers {
		err = errors.Join(err, <-errs)
	}

	return err
}

// timedPages lists the last page of a bucket of n objects j06Lists times and
// returns the median time.
func timedPages(ctx context.Context, c *s3.Client, bucket string, n int) (time.Duration, error) {
	took := make([]time.Duration, 0, j06Lists)

	for range j06Lists {
		start := time.Now()

		out, err := c.ListObjectsV2(ctx, &s3.ListObjectsV2Input{
			Bucket: aws.String(bucket), MaxKeys: aws.Int32(j06Page), StartAfter: aws.String(listKey(n - j06Page - 1)),
		})
		if err != nil {
			return 0, fmt.Errorf("ListObjectsV2: %w", err)
		}

		if len(out.Contents) != j06Page {
			return 0, fmt.Errorf("%w: a page holds %d objects, want %d", errUnexpected, len(out.Contents), j06Page)
		}

		took = append(took, time.Since(start))
	}

	slices.Sort(took)

	return took[len(took)/2], nil
}

func restoreState(ctx context.Context, inst *servetest.Instance, state []byte) error {
	code, body, err := inst.Admin().Restore(ctx, state)
	if err != nil {
		return err
	}

	if code/100 != 2 {
		return fmt.Errorf("%w: restore: %d %s", errUnexpected, code, body)
	}

	return nil
}

// sampledSegment waits until the CloudWatch segment is larger than prev and
// has stopped growing, and returns its size.
func sampledSegment(ctx context.Context, inst *servetest.Instance, prev int) (int, error) {
	deadline := time.Now().Add(j05SampleWait)
	seen := -1

	for time.Now().Before(deadline) {
		seg, err := cloudWatchSegment(ctx, inst)
		if err != nil {
			return 0, err
		}

		if len(seg) == seen && seen > prev && strings.Contains(seg, "ApproximateNumberOfMessagesDelayed") {
			return seen, nil
		}

		seen = len(seg)

		time.Sleep(500 * time.Millisecond)
	}

	return 0, fmt.Errorf("%w: no new gauge sample within %v (segment %d bytes)", errUnexpected, j05SampleWait, seen)
}

// scaleObject creates the bucket and object the GET rows read.
func scaleObject(ctx context.Context, inst *servetest.Instance) (*s3.Client, error) {
	c := awsS3(inst)

	if _, err := c.CreateBucket(ctx, &s3.CreateBucketInput{Bucket: aws.String(scaleBucket)}); err != nil {
		return nil, fmt.Errorf("CreateBucket: %w", err)
	}

	if _, err := c.PutObject(ctx, &s3.PutObjectInput{
		Bucket: aws.String(scaleBucket), Key: aws.String(scaleObjectKey), Body: strings.NewReader("body"),
	}); err != nil {
		return nil, fmt.Errorf("PutObject: %w", err)
	}

	// Without a metrics configuration S3 publishes no request metric.
	return c, putS3MetricsConfig(ctx, c, scaleBucket, scaleFilterID, nil)
}

// timedGets reads the object n times and returns the median time of a GET.
func timedGets(ctx context.Context, c *s3.Client, n int) (time.Duration, error) {
	took := make([]time.Duration, 0, n)

	for range n {
		start := time.Now()

		out, err := c.GetObject(ctx, &s3.GetObjectInput{Bucket: aws.String(scaleBucket), Key: aws.String(scaleObjectKey)})
		if err != nil {
			return 0, fmt.Errorf("GetObject: %w", err)
		}

		if err := drain(out.Body); err != nil {
			return 0, err
		}

		took = append(took, time.Since(start))
	}

	slices.Sort(took)

	return took[n/2], nil
}

func cloudWatchSegment(ctx context.Context, inst *servetest.Instance) (string, error) {
	return exportSegment(ctx, inst, "aws", "cloudwatch")
}

func azureMonitorSegment(ctx context.Context, inst *servetest.Instance) (string, error) {
	return exportSegment(ctx, inst, "azure", "monitor")
}

func cloudMonitoringSegment(ctx context.Context, inst *servetest.Instance) (string, error) {
	return exportSegment(ctx, inst, "gcp", "cloudmonitoring")
}

// exportSegment is the section of one service of a cloud in an export, without
// indentation.
func exportSegment(ctx context.Context, inst *servetest.Instance, cloud, service string) (string, error) {
	b, err := inst.Admin().Export(ctx)
	if err != nil {
		return "", err
	}

	var doc struct {
		Providers map[string]map[string]struct {
			State json.RawMessage `json:"state"`
		} `json:"providers"`
	}

	if err := json.Unmarshal(b, &doc); err != nil {
		return "", err
	}

	for name, services := range doc.Providers {
		seg, ok := services[service]
		if !ok || !strings.HasPrefix(name, cloud) {
			continue
		}

		var v any
		if err := json.Unmarshal(seg.State, &v); err != nil {
			return "", err
		}

		out, err := json.Marshal(v)

		return string(out), err
	}

	return "", fmt.Errorf("%w: the export has no %s %s section", errUnexpected, cloud, service)
}

func awsCloudWatch(inst *servetest.Instance) *cloudwatch.Client {
	return cloudwatch.NewFromConfig(sdkconfig.AWS(inst.URL[servetest.AWS], awsRegion, "test", "test", ""))
}

// scaleSaveMemory is J08: saving a state of large objects takes little memory
// beyond the state itself.
func scaleSaveMemory(t *testing.T, inst *servetest.Instance) error {
	idle := peakRSS(t, inst)
	since := time.Now()

	size, err := putRandomObjects(t.Context(), inst)
	if err != nil {
		return err
	}

	inst.WaitSaved(since)

	return memoryWithinBudget(t, "a save", idle, peakRSS(t, inst), size)
}

const (
	j07Objects  = 2_000
	j07Workers  = 8
	j07Body     = 2 << 10
	j07Saves    = 5
	j07MaxRatio = 2
)

// scaleSaveSize is J07: with 2,000 objects, each with 2 KiB of its own, a save
// after one small write writes less than twice the segment that changed.
func scaleSaveSize(t *testing.T, inst *servetest.Instance) error {
	ctx := t.Context()
	since := time.Now()

	if err := putManyObjects(ctx, inst); err != nil {
		return err
	}

	inst.WaitSaved(since)

	segment, err := s3Segment(ctx, inst)
	if err != nil {
		return err
	}

	budget := int64(j07MaxRatio * segment)

	for i := range j07Saves {
		before, err := savedFiles(inst.StateFile)
		if err != nil {
			return err
		}

		since = time.Now()
		if err := putScaleObject(ctx, inst, "small", []byte{byte(i)}); err != nil {
			return err
		}

		inst.WaitSaved(since)

		after, err := savedFiles(inst.StateFile)
		if err != nil {
			return err
		}

		n := writtenBytes(before, after)
		t.Logf("a save after one small write: %d bytes, the S3 segment has %d", n, segment)

		if n > budget {
			return fmt.Errorf("%w: over budget: a save after one small write wrote %d bytes, want at most %d", errUnexpected, n, budget)
		}
	}

	return nil
}

func putManyObjects(ctx context.Context, inst *servetest.Instance) error {
	if _, err := awsS3(inst).CreateBucket(ctx, &s3.CreateBucketInput{Bucket: aws.String(scaleBucket)}); err != nil {
		return err
	}

	var wg sync.WaitGroup

	errs := make([]error, j07Workers)

	for w := range j07Workers {
		wg.Go(func() {
			body := make([]byte, j07Body)

			for i := w; i < j07Objects && errs[w] == nil; i += j07Workers {
				if _, errs[w] = rand.Read(body); errs[w] == nil {
					errs[w] = putScaleObject(ctx, inst, randomObjectKey(i), body)
				}
			}
		})
	}

	wg.Wait()

	return errors.Join(errs...)
}

func putScaleObject(ctx context.Context, inst *servetest.Instance, key string, body []byte) error {
	_, err := awsS3(inst).PutObject(ctx, &s3.PutObjectInput{
		Bucket: aws.String(scaleBucket), Key: aws.String(key), Body: bytes.NewReader(body),
	})

	return err
}

// s3Segment returns the size of the S3 state in a snapshot.
func s3Segment(ctx context.Context, inst *servetest.Instance) (int, error) {
	bundle, err := inst.Admin().Export(ctx)
	if err != nil {
		return 0, err
	}

	state, err := persist.ReadBundle(bytes.NewReader(bundle))
	if err != nil {
		return 0, err
	}

	return len(state.Providers[awsUSEast1]["s3"]), nil
}

// scaleRestoreMemory is J10: so does the start from the saved state.
func scaleRestoreMemory(t *testing.T, inst *servetest.Instance) error {
	idle := peakRSS(t, inst)

	size, err := putRandomObjects(t.Context(), inst)
	if err != nil {
		return err
	}

	inst.Restart(servetest.StopGraceful)

	last := aws.String(randomObjectKey(size/(j08ObjectMB*mebibyte) - 1))
	if _, err := awsS3(inst).HeadObject(t.Context(), &s3.HeadObjectInput{Bucket: aws.String(scaleBucket), Key: last}); err != nil {
		return fmt.Errorf("the last object after the restart: %w", err)
	}

	return memoryWithinBudget(t, "a restore at start", idle, peakRSS(t, inst), size)
}

func memoryWithinBudget(t *testing.T, what string, idle, peak int64, size int) error {
	t.Helper()

	budget := idle + int64(j08MaxRatio*float64(size))
	t.Logf("%s of %d MiB: peak %d MiB, idle %d MiB, budget %d MiB",
		what, size/mebibyte, peak/mebibyte, idle/mebibyte, budget/mebibyte)

	if peak > budget {
		return fmt.Errorf("%w: over budget: %s of %d MiB peaks at %d MiB, want at most %d",
			errUnexpected, what, size/mebibyte, peak/mebibyte, budget/mebibyte)
	}

	return nil
}

// peakRSS returns the peak memory of serve. It skips where there is no /proc.
func peakRSS(t *testing.T, inst *servetest.Instance) int64 {
	t.Helper()

	rss, err := inst.PeakRSS(t.Context())
	if errors.Is(err, errors.ErrUnsupported) {
		servetest.ToolUnusable(t, "procfs", "the peak memory of serve is read from /proc")
	}

	if err != nil {
		t.Fatal(err)
	}

	return rss
}

func randomObjectKey(i int) string { return fmt.Sprintf("random-%d", i) }

// putRandomObjects fills scaleBucket with objects that share no content and
// returns their total size.
func putRandomObjects(ctx context.Context, inst *servetest.Instance) (int, error) {
	c := awsS3(inst)
	if _, err := c.CreateBucket(ctx, &s3.CreateBucketInput{Bucket: aws.String(scaleBucket)}); err != nil {
		return 0, fmt.Errorf("CreateBucket: %w", err)
	}

	size := servetest.Size(j08StateMB, j08NightlyMB) * mebibyte
	body := make([]byte, j08ObjectMB*mebibyte)

	for i := range size / len(body) {
		if _, err := rand.Read(body); err != nil {
			return 0, err
		}

		if _, err := c.PutObject(ctx, &s3.PutObjectInput{
			Bucket: aws.String(scaleBucket), Key: aws.String(randomObjectKey(i)), Body: bytes.NewReader(body),
		}); err != nil {
			return 0, fmt.Errorf("PutObject: %w", err)
		}
	}

	return size, nil
}
