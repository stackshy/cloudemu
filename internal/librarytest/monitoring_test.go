package librarytest

import (
	"context"
	"encoding/json"
	"sort"
	"testing"
	"time"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	cachedriver "github.com/stackshy/cloudemu/v2/services/cache/driver"
	computedriver "github.com/stackshy/cloudemu/v2/services/compute/driver"
	crdriver "github.com/stackshy/cloudemu/v2/services/containerregistry/driver"
	"github.com/stackshy/cloudemu/v2/services/database/driver"
	ebdriver "github.com/stackshy/cloudemu/v2/services/eventbus/driver"
	loggingdriver "github.com/stackshy/cloudemu/v2/services/logging/driver"
	mqdriver "github.com/stackshy/cloudemu/v2/services/messagequeue/driver"
	mondriver "github.com/stackshy/cloudemu/v2/services/monitoring/driver"
	notifdriver "github.com/stackshy/cloudemu/v2/services/notification/driver"
	serverlessdriver "github.com/stackshy/cloudemu/v2/services/serverless/driver"
	storagedriver "github.com/stackshy/cloudemu/v2/services/storage/driver"
)

func TestAlarmAutoEvaluation(t *testing.T) {
	ctx := context.Background()
	clock := config.NewFakeClock(time.Date(2024, 1, 1, 12, 0, 0, 0, time.UTC))
	p := cloudemu.NewAWS(config.WithClock(clock))

	// Create alarm: trigger if Average CPU > 80
	if err := p.CloudWatch.CreateAlarm(ctx, mondriver.AlarmConfig{
		Name: "high-cpu", Namespace: "AWS/EC2", MetricName: "CPUUtilization",
		ComparisonOperator: "GreaterThanThreshold", Threshold: 80,
		Period: 300, EvaluationPeriods: 1, Stat: "Average",
	}); err != nil {
		t.Fatal(err)
	}

	// Verify initial state is INSUFFICIENT_DATA
	alarms, _ := p.CloudWatch.DescribeAlarms(ctx, []string{"high-cpu"})
	if alarms[0].State != "INSUFFICIENT_DATA" {
		t.Errorf("expected INSUFFICIENT_DATA, got %s", alarms[0].State)
	}

	// Push metric data below threshold
	now := clock.Now()
	if err := p.CloudWatch.PutMetricData(ctx, []mondriver.MetricDatum{
		{Namespace: "AWS/EC2", MetricName: "CPUUtilization", Value: 50, Timestamp: now},
	}); err != nil {
		t.Fatal(err)
	}

	// Alarm should transition to OK
	alarms, _ = p.CloudWatch.DescribeAlarms(ctx, []string{"high-cpu"})
	if alarms[0].State != "OK" {
		t.Errorf("expected OK after below-threshold data, got %s", alarms[0].State)
	}

	// Advance clock past the evaluation window so the old data point falls out
	clock.Advance(10 * time.Minute)
	now = clock.Now()

	// Push metric data above threshold
	if err := p.CloudWatch.PutMetricData(ctx, []mondriver.MetricDatum{
		{Namespace: "AWS/EC2", MetricName: "CPUUtilization", Value: 95, Timestamp: now},
	}); err != nil {
		t.Fatal(err)
	}

	// Alarm should transition to ALARM
	alarms, _ = p.CloudWatch.DescribeAlarms(ctx, []string{"high-cpu"})
	if alarms[0].State != "ALARM" {
		t.Errorf("expected ALARM after above-threshold data, got %s", alarms[0].State)
	}
}

func TestAutoMetricGeneration(t *testing.T) {
	ctx := context.Background()
	p := cloudemu.NewAWS()

	// Launch an instance
	_, err := p.EC2.RunInstances(ctx, computedriver.InstanceConfig{
		ImageID: "ami-test", InstanceType: "t2.micro",
	}, 1)
	if err != nil {
		t.Fatal(err)
	}

	// Verify auto-generated metrics exist in CloudWatch
	metricNames, err := p.CloudWatch.ListMetrics(ctx, "AWS/EC2")
	if err != nil {
		t.Fatal(err)
	}

	expected := []string{"CPUUtilization", "DiskReadOps", "DiskWriteOps", "NetworkIn", "NetworkOut"}
	sort.Strings(metricNames)
	if len(metricNames) != len(expected) {
		t.Fatalf("expected %d metrics, got %d: %v", len(expected), len(metricNames), metricNames)
	}
	for i, name := range expected {
		if metricNames[i] != name {
			t.Errorf("expected metric %q, got %q", name, metricNames[i])
		}
	}
}

func TestAlarmTriggeredByAutoMetrics(t *testing.T) {
	ctx := context.Background()
	clock := config.NewFakeClock(time.Date(2024, 1, 1, 12, 0, 0, 0, time.UTC))
	p := cloudemu.NewAWS(config.WithClock(clock))

	// Launch the instance first so we know its id; EC2 auto-metrics are dimensioned
	// by InstanceId, and CloudWatch matches an alarm to a metric series by its exact
	// dimension set, so a real user alarms on that instance's InstanceId.
	instances, err := p.EC2.RunInstances(ctx, computedriver.InstanceConfig{
		ImageID: "ami-test", InstanceType: "t2.micro",
	}, 1)
	if err != nil {
		t.Fatal(err)
	}
	id := instances[0].ID

	// Create alarm: CPU > 0 on that instance (auto-metrics emit 25.0).
	if err := p.CloudWatch.CreateAlarm(ctx, mondriver.AlarmConfig{
		Name: "any-cpu", Namespace: "AWS/EC2", MetricName: "CPUUtilization",
		Dimensions:         map[string]string{"InstanceId": id},
		ComparisonOperator: "GreaterThanThreshold", Threshold: 0,
		Period: 600, EvaluationPeriods: 1, Stat: "Average",
	}); err != nil {
		t.Fatal(err)
	}

	// PutMetricAlarm evaluates a new alarm at once, so the launch metrics
	// already in the window put it in ALARM. See API_PutMetricAlarm: "The
	// alarm is then evaluated and its state is set appropriately."
	alarms, _ := p.CloudWatch.DescribeAlarms(ctx, []string{"any-cpu"})
	if alarms[0].State != "ALARM" {
		t.Errorf("expected ALARM from the launch metrics, got %s", alarms[0].State)
	}

	// A lifecycle op re-emits the instance's running auto-metrics (CPU=25),
	// triggering alarm evaluation the way the next datapoint would in real AWS.
	if err := p.EC2.RebootInstances(ctx, []string{id}); err != nil {
		t.Fatal(err)
	}

	// Alarm should now be in ALARM state (CPU 25.0 > 0)
	alarms, _ = p.CloudWatch.DescribeAlarms(ctx, []string{"any-cpu"})
	if alarms[0].State != "ALARM" {
		t.Errorf("expected ALARM after auto-metrics (CPU=25 > 0), got %s", alarms[0].State)
	}
}

func TestLifecycleStopEmitsZeroMetrics(t *testing.T) {
	ctx := context.Background()
	clock := config.NewFakeClock(time.Date(2024, 1, 1, 12, 0, 0, 0, time.UTC))
	p := cloudemu.NewAWS(config.WithClock(clock))

	// Launch first to learn the instance id; the alarm carries that InstanceId
	// dimension so exact-match evaluation reads this instance's metric series.
	instances, err := p.EC2.RunInstances(ctx, computedriver.InstanceConfig{
		ImageID: "ami-test", InstanceType: "t2.micro",
	}, 1)
	if err != nil {
		t.Fatal(err)
	}
	id := instances[0].ID

	// Create alarm: CPU < 1 (LessThanThreshold) on that instance.
	if err := p.CloudWatch.CreateAlarm(ctx, mondriver.AlarmConfig{
		Name: "low-cpu", Namespace: "AWS/EC2", MetricName: "CPUUtilization",
		Dimensions:         map[string]string{"InstanceId": id},
		ComparisonOperator: "LessThanThreshold", Threshold: 1,
		Period: 300, EvaluationPeriods: 1, Stat: "Average",
	}); err != nil {
		t.Fatal(err)
	}

	// Reboot re-emits running auto-metrics (CPU=25) → alarm evaluates to OK (not < 1).
	if err := p.EC2.RebootInstances(ctx, []string{id}); err != nil {
		t.Fatal(err)
	}

	alarms, _ := p.CloudWatch.DescribeAlarms(ctx, []string{"low-cpu"})
	if alarms[0].State != "OK" {
		t.Errorf("expected OK after running metrics (CPU=25, not < 1), got %s", alarms[0].State)
	}

	// Advance clock past evaluation window so old datapoints fall out
	clock.Advance(11 * time.Minute)

	// StopInstances → CPU=0 → alarm fires ALARM (0 < 1)
	if err := p.EC2.StopInstances(ctx, []string{id}); err != nil {
		t.Fatal(err)
	}

	alarms, _ = p.CloudWatch.DescribeAlarms(ctx, []string{"low-cpu"})
	if alarms[0].State != "ALARM" {
		t.Errorf("expected ALARM after StopInstances (CPU=0 < 1), got %s", alarms[0].State)
	}
}

func TestLifecycleStartEmitsRunningMetrics(t *testing.T) {
	ctx := context.Background()
	clock := config.NewFakeClock(time.Date(2024, 1, 1, 12, 0, 0, 0, time.UTC))
	p := cloudemu.NewAWS(config.WithClock(clock))

	// RunInstances first to learn the id → create the dimensioned alarm → stop →
	// advance clock → start.
	instances, err := p.EC2.RunInstances(ctx, computedriver.InstanceConfig{
		ImageID: "ami-test", InstanceType: "t2.micro",
	}, 1)
	if err != nil {
		t.Fatal(err)
	}
	id := instances[0].ID

	// Create alarm: CPU > 0 on that instance.
	if err := p.CloudWatch.CreateAlarm(ctx, mondriver.AlarmConfig{
		Name: "any-cpu-start", Namespace: "AWS/EC2", MetricName: "CPUUtilization",
		Dimensions:         map[string]string{"InstanceId": id},
		ComparisonOperator: "GreaterThanThreshold", Threshold: 0,
		Period: 300, EvaluationPeriods: 1, Stat: "Average",
	}); err != nil {
		t.Fatal(err)
	}

	if err := p.EC2.StopInstances(ctx, []string{id}); err != nil {
		t.Fatal(err)
	}

	// Advance clock past evaluation window so old datapoints fall out
	clock.Advance(11 * time.Minute)

	// Stop emitted zeros, so after window expiry only zeros remain → alarm should be OK
	// But we need fresh data, so push a zero to re-evaluate
	// Actually, StopInstances already pushed zeros at t0+0. After advancing 11min,
	// those zeros are outside the 5min window. We need StartInstances to push new running data.

	// StartInstances → CPU=25 → alarm fires (25 > 0)
	if err := p.EC2.StartInstances(ctx, []string{id}); err != nil {
		t.Fatal(err)
	}

	alarms, _ := p.CloudWatch.DescribeAlarms(ctx, []string{"any-cpu-start"})
	if alarms[0].State != "ALARM" {
		t.Errorf("expected ALARM after StartInstances (CPU=25 > 0), got %s", alarms[0].State)
	}
}

// helperGetMetric is a test helper that queries a monitoring service for a single metric.
func helperGetMetric(
	t *testing.T,
	ctx context.Context,
	mon mondriver.Monitoring,
	clk *config.FakeClock,
	namespace, metricName string,
	dims map[string]string,
) float64 {
	t.Helper()

	result, err := mon.GetMetricData(ctx, mondriver.GetMetricInput{
		Namespace:  namespace,
		MetricName: metricName,
		Dimensions: dims,
		StartTime:  clk.Now().Add(-time.Minute),
		EndTime:    clk.Now().Add(time.Minute),
		Period:     60,
		Stat:       "Sum",
	})
	if err != nil {
		t.Fatalf("GetMetricData(%s/%s): %v", namespace, metricName, err)
	}

	if len(result.Values) == 0 {
		t.Fatalf("expected metric %s/%s to have values, got none", namespace, metricName)
	}

	return result.Values[0]
}

// helperGetLatestMetric sums a metric over the current minute only, skipping the
// backfilled history a resource publishes on create.
func helperGetLatestMetric(
	t *testing.T,
	ctx context.Context,
	mon mondriver.Monitoring,
	clk *config.FakeClock,
	namespace, metricName string,
	dims map[string]string,
) float64 {
	t.Helper()

	result, err := mon.GetMetricData(ctx, mondriver.GetMetricInput{
		Namespace: namespace, MetricName: metricName, Dimensions: dims,
		StartTime: clk.Now().Add(-time.Second), EndTime: clk.Now().Add(time.Minute), Period: 60, Stat: "Sum",
	})
	if err != nil || len(result.Values) == 0 {
		t.Fatalf("GetMetricData(%s/%s): %v (values %v)", namespace, metricName, err, result)
	}

	return result.Values[0]
}

func TestAWSMetricsEmission(t *testing.T) {
	ctx := context.Background()
	clk := config.NewFakeClock(time.Now())
	p := cloudemu.NewAWS(config.WithClock(clk))
	mon := p.CloudWatch

	t.Run("S3", func(t *testing.T) {
		if err := p.S3.CreateBucket(ctx, "m-bucket"); err != nil {
			t.Fatalf("CreateBucket: %v", err)
		}

		if err := p.S3.PutBucketMetricsConfiguration(ctx, "m-bucket", "all", storagedriver.MetricsConfiguration{ID: "all"}); err != nil {
			t.Fatalf("PutBucketMetricsConfiguration: %v", err)
		}

		dims := map[string]string{"BucketName": "m-bucket", "FilterId": "all"}

		p.S3.RecordRequestMetrics(ctx, "m-bucket", "f.txt", "PutObject", storagedriver.RequestResult{Status: 200, BytesReceived: 5})

		for name, want := range map[string]float64{"PutRequests": 1, "BytesUploaded": 5, "AllRequests": 1} {
			if v := helperGetMetric(t, ctx, mon, clk, "AWS/S3", name, dims); v != want {
				t.Errorf("%s: expected %v, got %v", name, want, v)
			}
		}

		p.S3.RecordRequestMetrics(ctx, "m-bucket", "f.txt", "GetObject", storagedriver.RequestResult{Status: 200, BytesSent: 5})

		for name, want := range map[string]float64{"GetRequests": 1, "BytesDownloaded": 5} {
			if v := helperGetMetric(t, ctx, mon, clk, "AWS/S3", name, dims); v != want {
				t.Errorf("%s: expected %v, got %v", name, want, v)
			}
		}
	})

	t.Run("DynamoDB", func(t *testing.T) {
		if err := p.DynamoDB.CreateTable(ctx, driver.TableConfig{
			Name: "m-tbl", PartitionKey: "pk",
		}); err != nil {
			t.Fatalf("CreateTable: %v", err)
		}

		if err := p.DynamoDB.PutItem(ctx, "m-tbl", map[string]any{"pk": "k1", "val": "v1"}); err != nil {
			t.Fatalf("PutItem: %v", err)
		}

		dims := map[string]string{"TableName": "m-tbl"}
		ns := "AWS/DynamoDB"

		v := helperGetMetric(t, ctx, mon, clk, ns, "ConsumedWriteCapacityUnits", dims)
		if v != 1.0 {
			t.Errorf("ConsumedWriteCapacityUnits: expected 1, got %v", v)
		}

		lat, err := mon.GetMetricData(ctx, mondriver.GetMetricInput{
			Namespace: ns, MetricName: "SuccessfulRequestLatency",
			Dimensions: map[string]string{"TableName": "m-tbl", "Operation": "PutItem"},
			StartTime:  clk.Now().Add(-time.Minute), EndTime: clk.Now().Add(time.Minute),
			Period: 60, Stat: "SampleCount",
		})
		if err != nil || len(lat.Values) == 0 || lat.Values[0] < 1 || lat.Unit != "Milliseconds" {
			t.Errorf("SuccessfulRequestLatency{PutItem}: got %+v, err %v", lat, err)
		}

		_, err = p.DynamoDB.GetItem(ctx, "m-tbl", map[string]any{"pk": "k1"})
		if err != nil {
			t.Fatalf("GetItem: %v", err)
		}

		v = helperGetMetric(t, ctx, mon, clk, ns, "ConsumedReadCapacityUnits", dims)
		if v != 1.0 {
			t.Errorf("ConsumedReadCapacityUnits: expected 1, got %v", v)
		}
	})

	t.Run("Lambda", func(t *testing.T) {
		_, err := p.Lambda.CreateFunction(ctx, serverlessdriver.FunctionConfig{
			Name: "m-fn", Runtime: "go1.x", Handler: "main",
		})
		if err != nil {
			t.Fatalf("CreateFunction: %v", err)
		}

		p.Lambda.RegisterHandler("m-fn", func(_ context.Context, payload []byte) ([]byte, error) {
			return []byte("ok"), nil
		})

		_, err = p.Lambda.Invoke(ctx, serverlessdriver.InvokeInput{
			FunctionName: "m-fn", Payload: []byte("{}"),
		})
		if err != nil {
			t.Fatalf("Invoke: %v", err)
		}

		dims := map[string]string{"FunctionName": "m-fn"}
		ns := "AWS/Lambda"

		v := helperGetMetric(t, ctx, mon, clk, ns, "Invocations", dims)
		if v != 1.0 {
			t.Errorf("Invocations: expected 1, got %v", v)
		}

		// Duration is the measured run time on the FakeClock (0ms here), so
		// assert one Milliseconds sample rather than a value.
		dur, derr := mon.GetMetricData(ctx, mondriver.GetMetricInput{
			Namespace: ns, MetricName: "Duration", Dimensions: dims,
			StartTime: clk.Now().Add(-time.Minute), EndTime: clk.Now().Add(time.Minute),
			Period: 60, Stat: "SampleCount",
		})
		if derr != nil || len(dur.Values) != 1 || dur.Values[0] != 1 || dur.Unit != "Milliseconds" {
			t.Errorf("Duration: got %+v, err %v; want one Milliseconds sample", dur, derr)
		}

		v = helperGetMetric(t, ctx, mon, clk, ns, "ConcurrentExecutions", dims)
		if v != 1.0 {
			t.Errorf("ConcurrentExecutions: expected 1, got %v", v)
		}
	})

	t.Run("SQS", func(t *testing.T) {
		qi, err := p.SQS.CreateQueue(ctx, mqdriver.QueueConfig{Name: "m-q"})
		if err != nil {
			t.Fatalf("CreateQueue: %v", err)
		}

		_, err = p.SQS.SendMessage(ctx, mqdriver.SendMessageInput{
			QueueURL: qi.URL, Body: "hello-sqs",
		})
		if err != nil {
			t.Fatalf("SendMessage: %v", err)
		}

		dims := map[string]string{"QueueName": "m-q"}
		ns := "AWS/SQS"

		v := helperGetMetric(t, ctx, mon, clk, ns, "NumberOfMessagesSent", dims)
		if v != 1.0 {
			t.Errorf("NumberOfMessagesSent: expected 1, got %v", v)
		}

		v = helperGetMetric(t, ctx, mon, clk, ns, "SentMessageSize", dims)
		if v != 9.0 {
			t.Errorf("SentMessageSize: expected 9, got %v", v)
		}
	})

	t.Run("ElastiCache", func(t *testing.T) {
		_, err := p.ElastiCache.CreateCache(ctx, cachedriver.CacheConfig{
			Name: "m-cache", Engine: "redis", NodeType: "cache.t2.micro",
		})
		if err != nil {
			t.Fatalf("CreateCache: %v", err)
		}

		if err := p.ElastiCache.Set(ctx, "m-cache", "key1", []byte("val1"), 0); err != nil {
			t.Fatalf("Set: %v", err)
		}

		_, err = p.ElastiCache.Get(ctx, "m-cache", "key1")
		if err != nil {
			t.Fatalf("Get: %v", err)
		}

		dims := map[string]string{"CacheClusterId": "m-cache", "CacheNodeId": "0001"}
		ns := "AWS/ElastiCache"

		// Create publishes the real node metric set; the data plane adds hits,
		// misses and the item count. No command-name metrics are published.
		for _, name := range []string{"CPUUtilization", "EngineCPUUtilization", "CurrConnections", "Evictions", "BytesUsedForCache"} {
			helperGetMetric(t, ctx, mon, clk, ns, name, dims)
		}

		v := helperGetLatestMetric(t, ctx, mon, clk, ns, "CacheHits", dims)
		if v != 1.0 {
			t.Errorf("CacheHits: expected 1, got %v", v)
		}

		v = helperGetLatestMetric(t, ctx, mon, clk, ns, "CurrItems", dims)
		if v != 1.0 {
			t.Errorf("CurrItems: expected 1, got %v", v)
		}

		// Get a missing key to trigger CacheMisses
		_, _ = p.ElastiCache.Get(ctx, "m-cache", "no-key")

		v = helperGetLatestMetric(t, ctx, mon, clk, ns, "CacheMisses", dims)
		if v < 1.0 {
			t.Errorf("CacheMisses: expected >=1, got %v", v)
		}
	})

	t.Run("CloudWatchLogs", func(t *testing.T) {
		_, err := p.CloudWatchLogs.CreateLogGroup(ctx, loggingdriver.LogGroupConfig{Name: "m-lg"})
		if err != nil {
			t.Fatalf("CreateLogGroup: %v", err)
		}

		_, err = p.CloudWatchLogs.CreateLogStream(ctx, "m-lg", "m-stream")
		if err != nil {
			t.Fatalf("CreateLogStream: %v", err)
		}

		err = p.CloudWatchLogs.PutLogEvents(ctx, "m-lg", "m-stream", []loggingdriver.LogEvent{
			{Timestamp: clk.Now(), Message: "test log message"},
		})
		if err != nil {
			t.Fatalf("PutLogEvents: %v", err)
		}

		dims := map[string]string{"LogGroupName": "m-lg"}
		ns := "AWS/Logs"

		v := helperGetMetric(t, ctx, mon, clk, ns, "IncomingLogEvents", dims)
		if v != 1.0 {
			t.Errorf("IncomingLogEvents: expected 1, got %v", v)
		}

		v = helperGetMetric(t, ctx, mon, clk, ns, "IncomingBytes", dims)
		if v != 16.0 {
			t.Errorf("IncomingBytes: expected 16, got %v", v)
		}
	})

	t.Run("SNS", func(t *testing.T) {
		_, err := p.SNS.CreateTopic(ctx, notifdriver.TopicConfig{Name: "m-topic"})
		if err != nil {
			t.Fatalf("CreateTopic: %v", err)
		}

		_, err = p.SNS.Publish(ctx, notifdriver.PublishInput{
			TopicID: "m-topic", Message: "hello-sns",
		})
		if err != nil {
			t.Fatalf("Publish: %v", err)
		}

		dims := map[string]string{"TopicName": "m-topic"}
		ns := "AWS/SNS"

		v := helperGetMetric(t, ctx, mon, clk, ns, "NumberOfMessagesPublished", dims)
		if v != 1.0 {
			t.Errorf("NumberOfMessagesPublished: expected 1, got %v", v)
		}

		v = helperGetMetric(t, ctx, mon, clk, ns, "PublishSize", dims)
		if v != 9.0 {
			t.Errorf("PublishSize: expected 9, got %v", v)
		}
	})

	t.Run("ECR", func(t *testing.T) {
		_, err := p.ECR.CreateRepository(ctx, crdriver.RepositoryConfig{Name: "m-repo"})
		if err != nil {
			t.Fatalf("CreateRepository: %v", err)
		}

		_, err = p.ECR.PutImage(ctx, &crdriver.ImageManifest{
			Repository: "m-repo", Tag: "latest", Digest: "sha256:abc123",
			MediaType: "application/vnd.docker.distribution.manifest.v2+json",
			SizeBytes: 1024,
		})
		if err != nil {
			t.Fatalf("PutImage: %v", err)
		}

		_, err = p.ECR.GetImage(ctx, "m-repo", "latest")
		if err != nil {
			t.Fatalf("GetImage: %v", err)
		}

		dims := map[string]string{"RepositoryName": "m-repo"}
		ns := "AWS/ECR"

		// Real ECR publishes only RepositoryPullCount; a push emits nothing.
		v := helperGetMetric(t, ctx, mon, clk, ns, "RepositoryPullCount", dims)
		if v != 1.0 {
			t.Errorf("RepositoryPullCount: expected 1, got %v", v)
		}

		names, err := mon.ListMetrics(ctx, ns)
		if err != nil || len(names) != 1 || names[0] != "RepositoryPullCount" {
			t.Errorf("AWS/ECR metrics = %v (err %v), want [RepositoryPullCount]", names, err)
		}
	})

	t.Run("EventBridge", func(t *testing.T) {
		_, err := p.EventBridge.CreateEventBus(ctx, ebdriver.EventBusConfig{Name: "m-bus"})
		if err != nil {
			t.Fatalf("CreateEventBus: %v", err)
		}

		_, err = p.EventBridge.PutRule(ctx, &ebdriver.RuleConfig{
			Name:         "m-rule",
			EventBus:     "m-bus",
			EventPattern: `{"source":["my.app"]}`,
			State:        "ENABLED",
		})
		if err != nil {
			t.Fatalf("PutRule: %v", err)
		}

		_, err = p.EventBridge.PutEvents(ctx, []ebdriver.Event{
			{Source: "my.app", DetailType: "test", Detail: `{"key":"val"}`, EventBus: "m-bus"},
		})
		if err != nil {
			t.Fatalf("PutEvents: %v", err)
		}

		dims := map[string]string{"EventBusName": "m-bus"}
		ns := "AWS/Events"

		v := helperGetMetric(t, ctx, mon, clk, ns, "PutEventsRequestCount", dims)
		if v != 1.0 {
			t.Errorf("PutEventsRequestCount: expected 1, got %v", v)
		}

		v = helperGetMetric(t, ctx, mon, clk, ns, "MatchedEvents", dims)
		if v != 1.0 {
			t.Errorf("MatchedEvents: expected 1, got %v", v)
		}
	})
}

func TestAzureMetricsEmission(t *testing.T) {
	ctx := context.Background()
	clk := config.NewFakeClock(time.Now())
	p := cloudemu.NewAzure(config.WithClock(clk))
	mon := p.Monitor

	t.Run("BlobStorage", func(t *testing.T) {
		if err := p.BlobStorage.CreateBucket(ctx, "m-container"); err != nil {
			t.Fatalf("CreateBucket: %v", err)
		}

		if err := p.BlobStorage.PutObject(ctx, "m-container", "f.txt", []byte("hello"), "text/plain", nil); err != nil {
			t.Fatalf("PutObject: %v", err)
		}

		dims := map[string]string{"containerName": "m-container"}
		ns := "Microsoft.Storage/storageAccounts"

		v := helperGetMetric(t, ctx, mon, clk, ns, "Transactions", dims)
		if v != 1.0 {
			t.Errorf("Transactions: expected 1, got %v", v)
		}

		v = helperGetMetric(t, ctx, mon, clk, ns, "Ingress", dims)
		if v != 5.0 {
			t.Errorf("Ingress: expected 5, got %v", v)
		}

		_, err := p.BlobStorage.GetObject(ctx, "m-container", "f.txt")
		if err != nil {
			t.Fatalf("GetObject: %v", err)
		}

		v = helperGetMetric(t, ctx, mon, clk, ns, "Egress", dims)
		if v != 5.0 {
			t.Errorf("Egress: expected 5, got %v", v)
		}
	})

	t.Run("CosmosDB", func(t *testing.T) {
		if err := p.CosmosDB.CreateTable(ctx, driver.TableConfig{
			Name: "m-coll", PartitionKey: "pk",
		}); err != nil {
			t.Fatalf("CreateTable: %v", err)
		}

		if err := p.CosmosDB.PutItem(ctx, "m-coll", map[string]any{"pk": "k1", "val": "v1"}); err != nil {
			t.Fatalf("PutItem: %v", err)
		}

		dims := map[string]string{"containerName": "m-coll"}
		ns := "Microsoft.DocumentDB/databaseAccounts"

		v := helperGetMetric(t, ctx, mon, clk, ns, "TotalRequests", dims)
		if v < 1.0 {
			t.Errorf("TotalRequests: expected >=1, got %v", v)
		}

		v = helperGetMetric(t, ctx, mon, clk, ns, "TotalRequestUnits", dims)
		if v < 1.0 {
			t.Errorf("TotalRequestUnits: expected >=1, got %v", v)
		}
	})

	t.Run("Functions", func(t *testing.T) {
		_, err := p.Functions.CreateFunction(ctx, serverlessdriver.FunctionConfig{
			Name: "m-fn", Runtime: "dotnet6", Handler: "main",
		})
		if err != nil {
			t.Fatalf("CreateFunction: %v", err)
		}

		p.Functions.RegisterHandler("m-fn", func(_ context.Context, payload []byte) ([]byte, error) {
			return []byte("ok"), nil
		})

		_, err = p.Functions.Invoke(ctx, serverlessdriver.InvokeInput{
			FunctionName: "m-fn", Payload: []byte("{}"),
		})
		if err != nil {
			t.Fatalf("Invoke: %v", err)
		}

		dims := map[string]string{"functionName": "m-fn"}
		ns := "Microsoft.Web/sites"

		v := helperGetMetric(t, ctx, mon, clk, ns, "FunctionExecutionCount", dims)
		if v != 1.0 {
			t.Errorf("FunctionExecutionCount: expected 1, got %v", v)
		}

		v = helperGetMetric(t, ctx, mon, clk, ns, "FunctionExecutionUnits", dims)
		if v != 1.0 {
			t.Errorf("FunctionExecutionUnits: expected 1, got %v", v)
		}
	})

	t.Run("ServiceBus", func(t *testing.T) {
		qi, err := p.ServiceBus.CreateQueue(ctx, mqdriver.QueueConfig{Name: "m-q"})
		if err != nil {
			t.Fatalf("CreateQueue: %v", err)
		}

		_, err = p.ServiceBus.SendMessage(ctx, mqdriver.SendMessageInput{
			QueueURL: qi.URL, Body: "hello-bus",
		})
		if err != nil {
			t.Fatalf("SendMessage: %v", err)
		}

		dims := map[string]string{"queueName": "m-q"}
		ns := "Microsoft.ServiceBus/namespaces"

		v := helperGetMetric(t, ctx, mon, clk, ns, "IncomingMessages", dims)
		if v != 1.0 {
			t.Errorf("IncomingMessages: expected 1, got %v", v)
		}

		v = helperGetMetric(t, ctx, mon, clk, ns, "Size", dims)
		if v != 9.0 {
			t.Errorf("Size: expected 9, got %v", v)
		}
	})

	t.Run("AzureCache", func(t *testing.T) {
		_, err := p.Cache.CreateCache(ctx, cachedriver.CacheConfig{
			Name: "m-cache", Engine: "redis", NodeType: "Standard_C1",
		})
		if err != nil {
			t.Fatalf("CreateCache: %v", err)
		}

		if err := p.Cache.Set(ctx, "m-cache", "key1", []byte("val1"), 0); err != nil {
			t.Fatalf("Set: %v", err)
		}

		_, err = p.Cache.Get(ctx, "m-cache", "key1")
		if err != nil {
			t.Fatalf("Get: %v", err)
		}

		dims := map[string]string{"cacheName": "m-cache"}
		ns := "Microsoft.Cache/redis"

		v := helperGetMetric(t, ctx, mon, clk, ns, "SetCommands", dims)
		if v != 1.0 {
			t.Errorf("SetCommands: expected 1, got %v", v)
		}

		v = helperGetMetric(t, ctx, mon, clk, ns, "CacheHits", dims)
		if v != 1.0 {
			t.Errorf("CacheHits: expected 1, got %v", v)
		}

		v = helperGetMetric(t, ctx, mon, clk, ns, "TotalCommandsProcessed", dims)
		if v >= 2.0 {
			// Set + Get should yield at least 2
		} else {
			t.Errorf("TotalCommandsProcessed: expected >=2, got %v", v)
		}

		_, _ = p.Cache.Get(ctx, "m-cache", "no-key")

		v = helperGetLatestMetric(t, ctx, mon, clk, ns, "CacheMisses", dims)
		if v < 1.0 {
			t.Errorf("CacheMisses: expected >=1, got %v", v)
		}
	})

	t.Run("LogAnalytics", func(t *testing.T) {
		_, err := p.LogAnalytics.CreateLogGroup(ctx, loggingdriver.LogGroupConfig{Name: "m-lg"})
		if err != nil {
			t.Fatalf("CreateLogGroup: %v", err)
		}

		_, err = p.LogAnalytics.CreateLogStream(ctx, "m-lg", "m-stream")
		if err != nil {
			t.Fatalf("CreateLogStream: %v", err)
		}

		err = p.LogAnalytics.PutLogEvents(ctx, "m-lg", "m-stream", []loggingdriver.LogEvent{
			{Timestamp: clk.Now(), Message: "azure log msg"},
		})
		if err != nil {
			t.Fatalf("PutLogEvents: %v", err)
		}

		dims := map[string]string{"logGroupName": "m-lg"}
		ns := "Microsoft.OperationalInsights/workspaces"

		v := helperGetMetric(t, ctx, mon, clk, ns, "IngestedEvents", dims)
		if v != 1.0 {
			t.Errorf("IngestedEvents: expected 1, got %v", v)
		}

		v = helperGetMetric(t, ctx, mon, clk, ns, "IngestedBytes", dims)
		if v != 13.0 {
			t.Errorf("IngestedBytes: expected 13, got %v", v)
		}
	})

	t.Run("NotificationHubs", func(t *testing.T) {
		_, err := p.NotificationHubs.CreateTopic(ctx, notifdriver.TopicConfig{Name: "m-topic"})
		if err != nil {
			t.Fatalf("CreateTopic: %v", err)
		}

		_, err = p.NotificationHubs.Publish(ctx, notifdriver.PublishInput{
			TopicID: "m-topic", Message: "hello-nh",
		})
		if err != nil {
			t.Fatalf("Publish: %v", err)
		}

		dims := map[string]string{"topicName": "m-topic"}
		ns := "Microsoft.NotificationHubs/namespaces"

		v := helperGetMetric(t, ctx, mon, clk, ns, "OutgoingNotifications", dims)
		if v != 1.0 {
			t.Errorf("OutgoingNotifications: expected 1, got %v", v)
		}
	})

	t.Run("ACR", func(t *testing.T) {
		_, err := p.ACR.CreateRepository(ctx, crdriver.RepositoryConfig{Name: "m-repo"})
		if err != nil {
			t.Fatalf("CreateRepository: %v", err)
		}

		_, err = p.ACR.PutImage(ctx, &crdriver.ImageManifest{
			Repository: "m-repo", Tag: "latest", Digest: "sha256:def456",
			MediaType: "application/vnd.docker.distribution.manifest.v2+json",
			SizeBytes: 2048,
		})
		if err != nil {
			t.Fatalf("PutImage: %v", err)
		}

		_, err = p.ACR.GetImage(ctx, "m-repo", "latest")
		if err != nil {
			t.Fatalf("GetImage: %v", err)
		}

		dims := map[string]string{"repositoryName": "m-repo"}
		ns := "Microsoft.ContainerRegistry/registries"

		v := helperGetMetric(t, ctx, mon, clk, ns, "ImagePushCount", dims)
		if v != 1.0 {
			t.Errorf("ImagePushCount: expected 1, got %v", v)
		}

		v = helperGetMetric(t, ctx, mon, clk, ns, "ImagePullCount", dims)
		if v != 1.0 {
			t.Errorf("ImagePullCount: expected 1, got %v", v)
		}
	})

	t.Run("EventGrid", func(t *testing.T) {
		_, err := p.EventGrid.CreateEventBus(ctx, ebdriver.EventBusConfig{Name: "m-topic"})
		if err != nil {
			t.Fatalf("CreateEventBus: %v", err)
		}

		_, err = p.EventGrid.PutRule(ctx, &ebdriver.RuleConfig{
			Name:         "m-rule",
			EventBus:     "m-topic",
			EventPattern: `{"source":["my.app"]}`,
			State:        "ENABLED",
		})
		if err != nil {
			t.Fatalf("PutRule: %v", err)
		}

		_, err = p.EventGrid.PutEvents(ctx, []ebdriver.Event{
			{Source: "my.app", DetailType: "test", Detail: `{"k":"v"}`, EventBus: "m-topic"},
		})
		if err != nil {
			t.Fatalf("PutEvents: %v", err)
		}

		dims := map[string]string{"topicName": "m-topic"}
		ns := "Microsoft.EventGrid/topics"

		v := helperGetMetric(t, ctx, mon, clk, ns, "PublishedEvents", dims)
		if v != 1.0 {
			t.Errorf("PublishedEvents: expected 1, got %v", v)
		}

		v = helperGetMetric(t, ctx, mon, clk, ns, "MatchedEvents", dims)
		if v != 1.0 {
			t.Errorf("MatchedEvents: expected 1, got %v", v)
		}
	})
}

func TestGCPMetricsEmission(t *testing.T) {
	ctx := context.Background()
	clk := config.NewFakeClock(time.Now())
	p := cloudemu.NewGCP(config.WithClock(clk))
	mon := p.CloudMonitoring

	t.Run("GCS", func(t *testing.T) {
		if err := p.GCS.CreateBucket(ctx, "m-bucket"); err != nil {
			t.Fatalf("CreateBucket: %v", err)
		}

		if err := p.GCS.PutObject(ctx, "m-bucket", "f.txt", []byte("hello"), "text/plain", nil); err != nil {
			t.Fatalf("PutObject: %v", err)
		}

		dims := map[string]string{"bucket_name": "m-bucket"}
		ns := "storage.googleapis.com"

		v := helperGetMetric(t, ctx, mon, clk, ns, "api/request_count", dims)
		if v != 1.0 {
			t.Errorf("api/request_count: expected 1, got %v", v)
		}

		v = helperGetMetric(t, ctx, mon, clk, ns, "network/received_bytes_count", dims)
		if v != 5.0 {
			t.Errorf("network/received_bytes_count: expected 5, got %v", v)
		}

		_, err := p.GCS.GetObject(ctx, "m-bucket", "f.txt")
		if err != nil {
			t.Fatalf("GetObject: %v", err)
		}

		v = helperGetMetric(t, ctx, mon, clk, ns, "network/sent_bytes_count", dims)
		if v != 5.0 {
			t.Errorf("network/sent_bytes_count: expected 5, got %v", v)
		}
	})

	t.Run("Firestore", func(t *testing.T) {
		if err := p.Firestore.CreateTable(ctx, driver.TableConfig{
			Name: "m-coll", PartitionKey: "pk",
		}); err != nil {
			t.Fatalf("CreateTable: %v", err)
		}

		if err := p.Firestore.PutItem(ctx, "m-coll", map[string]any{"pk": "k1", "val": "v1"}); err != nil {
			t.Fatalf("PutItem: %v", err)
		}

		dims := map[string]string{"collection_id": "m-coll"}
		ns := "firestore.googleapis.com"

		v := helperGetMetric(t, ctx, mon, clk, ns, "document/write_count", dims)
		if v != 1.0 {
			t.Errorf("document/write_count: expected 1, got %v", v)
		}

		_, err := p.Firestore.GetItem(ctx, "m-coll", map[string]any{"pk": "k1"})
		if err != nil {
			t.Fatalf("GetItem: %v", err)
		}

		v = helperGetMetric(t, ctx, mon, clk, ns, "document/read_count", dims)
		if v != 1.0 {
			t.Errorf("document/read_count: expected 1, got %v", v)
		}

		if err := p.Firestore.DeleteItem(ctx, "m-coll", map[string]any{"pk": "k1"}); err != nil {
			t.Fatalf("DeleteItem: %v", err)
		}

		v = helperGetMetric(t, ctx, mon, clk, ns, "document/delete_count", dims)
		if v != 1.0 {
			t.Errorf("document/delete_count: expected 1, got %v", v)
		}
	})

	t.Run("CloudFunctions", func(t *testing.T) {
		_, err := p.CloudFunctions.CreateFunction(ctx, serverlessdriver.FunctionConfig{
			Name: "m-fn", Runtime: "go121", Handler: "main",
		})
		if err != nil {
			t.Fatalf("CreateFunction: %v", err)
		}

		p.CloudFunctions.RegisterHandler("m-fn", func(_ context.Context, payload []byte) ([]byte, error) {
			return []byte("ok"), nil
		})

		_, err = p.CloudFunctions.Invoke(ctx, serverlessdriver.InvokeInput{
			FunctionName: "m-fn", Payload: []byte("{}"),
		})
		if err != nil {
			t.Fatalf("Invoke: %v", err)
		}

		dims := map[string]string{"function_name": "m-fn"}
		ns := "cloudfunctions.googleapis.com"

		v := helperGetMetric(t, ctx, mon, clk, ns, "function/execution_count", dims)
		if v != 1.0 {
			t.Errorf("function/execution_count: expected 1, got %v", v)
		}

		v = helperGetMetric(t, ctx, mon, clk, ns, "function/execution_times", dims)
		if v != 1.0 {
			t.Errorf("function/execution_times: expected 1, got %v", v)
		}
	})

	t.Run("PubSub", func(t *testing.T) {
		qi, err := p.PubSub.CreateQueue(ctx, mqdriver.QueueConfig{Name: "m-q"})
		if err != nil {
			t.Fatalf("CreateQueue: %v", err)
		}

		_, err = p.PubSub.SendMessage(ctx, mqdriver.SendMessageInput{
			QueueURL: qi.URL, Body: "hello-pub",
		})
		if err != nil {
			t.Fatalf("SendMessage: %v", err)
		}

		dims := map[string]string{"topic_id": "m-q"}
		ns := "pubsub.googleapis.com"

		v := helperGetMetric(t, ctx, mon, clk, ns, "topic/send_message_operation_count", dims)
		if v != 1.0 {
			t.Errorf("topic/send_message_operation_count: expected 1, got %v", v)
		}

		v = helperGetMetric(t, ctx, mon, clk, ns, "topic/byte_cost", dims)
		if v != 9.0 {
			t.Errorf("topic/byte_cost: expected 9, got %v", v)
		}
	})

	t.Run("Memorystore", func(t *testing.T) {
		_, err := p.Memorystore.CreateCache(ctx, cachedriver.CacheConfig{
			Name: "m-cache", Engine: "redis", NodeType: "BASIC",
		})
		if err != nil {
			t.Fatalf("CreateCache: %v", err)
		}

		if err := p.Memorystore.Set(ctx, "m-cache", "key1", []byte("val1"), 0); err != nil {
			t.Fatalf("Set: %v", err)
		}

		_, err = p.Memorystore.Get(ctx, "m-cache", "key1")
		if err != nil {
			t.Fatalf("Get: %v", err)
		}

		dims := map[string]string{"instance_id": "m-cache"}
		ns := "redis.googleapis.com"

		v := helperGetMetric(t, ctx, mon, clk, ns, "commands/set", dims)
		if v != 1.0 {
			t.Errorf("commands/set: expected 1, got %v", v)
		}

		v = helperGetMetric(t, ctx, mon, clk, ns, "stats/cache_hit_count", dims)
		if v != 1.0 {
			t.Errorf("stats/cache_hit_count: expected 1, got %v", v)
		}

		v = helperGetMetric(t, ctx, mon, clk, ns, "commands/get", dims)
		if v != 1.0 {
			t.Errorf("commands/get: expected 1, got %v", v)
		}

		_, _ = p.Memorystore.Get(ctx, "m-cache", "no-key")

		v = helperGetMetric(t, ctx, mon, clk, ns, "stats/cache_miss_count", dims)
		if v < 1.0 {
			t.Errorf("stats/cache_miss_count: expected >=1, got %v", v)
		}
	})

	t.Run("CloudLogging", func(t *testing.T) {
		_, err := p.CloudLogging.CreateLogGroup(ctx, loggingdriver.LogGroupConfig{Name: "m-lg"})
		if err != nil {
			t.Fatalf("CreateLogGroup: %v", err)
		}

		_, err = p.CloudLogging.CreateLogStream(ctx, "m-lg", "m-stream")
		if err != nil {
			t.Fatalf("CreateLogStream: %v", err)
		}

		err = p.CloudLogging.PutLogEvents(ctx, "m-lg", "m-stream", []loggingdriver.LogEvent{
			{Timestamp: clk.Now(), Message: "gcp log msg"},
		})
		if err != nil {
			t.Fatalf("PutLogEvents: %v", err)
		}

		dims := map[string]string{"log_group": "m-lg"}
		ns := "logging.googleapis.com"

		v := helperGetMetric(t, ctx, mon, clk, ns, "api/request_count", dims)
		if v != 1.0 {
			t.Errorf("api/request_count: expected 1, got %v", v)
		}

		v = helperGetMetric(t, ctx, mon, clk, ns, "byte_count", dims)
		if v != 11.0 {
			t.Errorf("byte_count: expected 11, got %v", v)
		}
	})

	t.Run("FCM", func(t *testing.T) {
		_, err := p.FCM.CreateTopic(ctx, notifdriver.TopicConfig{Name: "m-topic"})
		if err != nil {
			t.Fatalf("CreateTopic: %v", err)
		}

		_, err = p.FCM.Publish(ctx, notifdriver.PublishInput{
			TopicID: "m-topic", Message: "hello-fcm",
		})
		if err != nil {
			t.Fatalf("Publish: %v", err)
		}

		dims := map[string]string{"topic_name": "m-topic"}
		ns := "fcm.googleapis.com"

		v := helperGetMetric(t, ctx, mon, clk, ns, "message_count", dims)
		if v != 1.0 {
			t.Errorf("message_count: expected 1, got %v", v)
		}
	})

	t.Run("ArtifactRegistry", func(t *testing.T) {
		_, err := p.ArtifactRegistry.CreateRepository(ctx, crdriver.RepositoryConfig{Name: "m-repo"})
		if err != nil {
			t.Fatalf("CreateRepository: %v", err)
		}

		_, err = p.ArtifactRegistry.PutImage(ctx, &crdriver.ImageManifest{
			Repository: "m-repo", Tag: "latest", Digest: "sha256:ghi789",
			MediaType: "application/vnd.docker.distribution.manifest.v2+json",
			SizeBytes: 4096,
		})
		if err != nil {
			t.Fatalf("PutImage: %v", err)
		}

		_, err = p.ArtifactRegistry.GetImage(ctx, "m-repo", "latest")
		if err != nil {
			t.Fatalf("GetImage: %v", err)
		}

		dims := map[string]string{"repository_name": "m-repo"}
		ns := "artifactregistry.googleapis.com"

		v := helperGetMetric(t, ctx, mon, clk, ns, "push_request_count", dims)
		if v != 1.0 {
			t.Errorf("push_request_count: expected 1, got %v", v)
		}

		v = helperGetMetric(t, ctx, mon, clk, ns, "pull_request_count", dims)
		if v != 1.0 {
			t.Errorf("pull_request_count: expected 1, got %v", v)
		}
	})

	t.Run("Eventarc", func(t *testing.T) {
		_, err := p.Eventarc.CreateEventBus(ctx, ebdriver.EventBusConfig{Name: "m-channel"})
		if err != nil {
			t.Fatalf("CreateEventBus: %v", err)
		}

		_, err = p.Eventarc.PutRule(ctx, &ebdriver.RuleConfig{
			Name:         "m-rule",
			EventBus:     "m-channel",
			EventPattern: `{"source":["my.app"]}`,
			State:        "ENABLED",
		})
		if err != nil {
			t.Fatalf("PutRule: %v", err)
		}

		_, err = p.Eventarc.PutEvents(ctx, []ebdriver.Event{
			{Source: "my.app", DetailType: "test", Detail: `{"k":"v"}`, EventBus: "m-channel"},
		})
		if err != nil {
			t.Fatalf("PutEvents: %v", err)
		}

		dims := map[string]string{"channel_name": "m-channel"}
		ns := "eventarc.googleapis.com"

		v := helperGetMetric(t, ctx, mon, clk, ns, "event_count", dims)
		if v != 1.0 {
			t.Errorf("event_count: expected 1, got %v", v)
		}

		v = helperGetMetric(t, ctx, mon, clk, ns, "matched_event_count", dims)
		if v != 1.0 {
			t.Errorf("matched_event_count: expected 1, got %v", v)
		}
	})
}

func testAlarmActions(
	t *testing.T,
	label string,
	createChannel func(ctx context.Context, cfg mondriver.NotificationChannelConfig) (*mondriver.NotificationChannelInfo, error),
	deleteChannel func(ctx context.Context, id string) error,
	getChannel func(ctx context.Context, id string) (*mondriver.NotificationChannelInfo, error),
	listChannels func(ctx context.Context) ([]mondriver.NotificationChannelInfo, error),
	createAlarm func(ctx context.Context, cfg mondriver.AlarmConfig) error,
	describeAlarms func(ctx context.Context, names []string) ([]mondriver.AlarmInfo, error),
	putMetricData func(ctx context.Context, data []mondriver.MetricDatum) error,
	getHistory func(ctx context.Context, alarmName string, limit int) ([]mondriver.AlarmHistoryEntry, error),
	clock *config.FakeClock,
) {
	t.Helper()

	ctx := context.Background()

	// 1. Create notification channel.
	ch, err := createChannel(ctx, mondriver.NotificationChannelConfig{
		Name: "ops-email", Type: "email", Endpoint: "ops@example.com",
		Tags: map[string]string{"team": "ops"},
	})
	if err != nil {
		t.Fatalf("[%s] CreateNotificationChannel: %v", label, err)
	}

	if ch.Name != "ops-email" {
		t.Errorf("[%s] expected channel name 'ops-email', got %q", label, ch.Name)
	}

	if ch.Type != "email" {
		t.Errorf("[%s] expected channel type 'email', got %q", label, ch.Type)
	}

	if ch.Endpoint != "ops@example.com" {
		t.Errorf("[%s] expected endpoint 'ops@example.com', got %q", label, ch.Endpoint)
	}

	if ch.ID == "" {
		t.Fatalf("[%s] expected non-empty channel ID", label)
	}

	// 2. Get notification channel.
	got, err := getChannel(ctx, ch.ID)
	if err != nil {
		t.Fatalf("[%s] GetNotificationChannel: %v", label, err)
	}

	if got.Name != "ops-email" {
		t.Errorf("[%s] get channel name mismatch: got %q", label, got.Name)
	}

	// 3. List notification channels.
	channels, err := listChannels(ctx)
	if err != nil {
		t.Fatalf("[%s] ListNotificationChannels: %v", label, err)
	}

	if len(channels) != 1 {
		t.Errorf("[%s] expected 1 channel, got %d", label, len(channels))
	}

	// 4. Create alarm with actions referencing the channel.
	if err := createAlarm(ctx, mondriver.AlarmConfig{
		Name: "high-cpu-actions", Namespace: "TestNS", MetricName: "CPU",
		ComparisonOperator: "GreaterThanThreshold", Threshold: 80,
		Period: 300, EvaluationPeriods: 1, Stat: "Average",
		AlarmActions: []string{ch.ID},
		OKActions:    []string{ch.ID},
	}); err != nil {
		t.Fatalf("[%s] CreateAlarm: %v", label, err)
	}

	// 5. Verify initial state.
	alarms, err := describeAlarms(ctx, []string{"high-cpu-actions"})
	if err != nil {
		t.Fatalf("[%s] DescribeAlarms: %v", label, err)
	}

	if len(alarms) != 1 {
		t.Fatalf("[%s] expected 1 alarm, got %d", label, len(alarms))
	}

	if alarms[0].State != "INSUFFICIENT_DATA" {
		t.Errorf("[%s] expected INSUFFICIENT_DATA, got %s", label, alarms[0].State)
	}

	// 6. Push metric below threshold -> state transitions to OK.
	now := clock.Now()
	if err := putMetricData(ctx, []mondriver.MetricDatum{
		{Namespace: "TestNS", MetricName: "CPU", Value: 50, Timestamp: now},
	}); err != nil {
		t.Fatalf("[%s] PutMetricData: %v", label, err)
	}

	alarms, _ = describeAlarms(ctx, []string{"high-cpu-actions"})
	if alarms[0].State != "OK" {
		t.Errorf("[%s] expected OK, got %s", label, alarms[0].State)
	}

	// 7. Advance clock and push metric above threshold -> state transitions to ALARM.
	clock.Advance(10 * time.Minute)
	now = clock.Now()

	if err := putMetricData(ctx, []mondriver.MetricDatum{
		{Namespace: "TestNS", MetricName: "CPU", Value: 95, Timestamp: now},
	}); err != nil {
		t.Fatalf("[%s] PutMetricData: %v", label, err)
	}

	alarms, _ = describeAlarms(ctx, []string{"high-cpu-actions"})
	if alarms[0].State != "ALARM" {
		t.Errorf("[%s] expected ALARM, got %s", label, alarms[0].State)
	}

	// 8. Verify alarm history has entries.
	history, err := getHistory(ctx, "high-cpu-actions", 10)
	if err != nil {
		t.Fatalf("[%s] GetAlarmHistory: %v", label, err)
	}

	// Two transitions, returned newest-first (CloudWatch's default
	// TimestampDescending order): OK->ALARM then INSUFFICIENT_DATA->OK.
	if len(history) != 2 {
		t.Fatalf("[%s] expected 2 history entries, got %d", label, len(history))
	}

	if history[0].OldState != "OK" || history[0].NewState != "ALARM" {
		t.Errorf("[%s] history[0]: expected OK->ALARM (newest), got %s->%s", label, history[0].OldState, history[0].NewState)
	}

	if history[1].OldState != "INSUFFICIENT_DATA" || history[1].NewState != "OK" {
		t.Errorf("[%s] history[1]: expected INSUFFICIENT_DATA->OK, got %s->%s", label, history[1].OldState, history[1].NewState)
	}

	// 9. Verify history limit works.
	limited, err := getHistory(ctx, "high-cpu-actions", 1)
	if err != nil {
		t.Fatalf("[%s] GetAlarmHistory (limited): %v", label, err)
	}

	if len(limited) != 1 {
		t.Errorf("[%s] expected 1 limited history entry, got %d", label, len(limited))
	}

	// 10. Delete notification channel.
	if err := deleteChannel(ctx, ch.ID); err != nil {
		t.Fatalf("[%s] DeleteNotificationChannel: %v", label, err)
	}

	// 11. Get deleted channel should fail.
	_, err = getChannel(ctx, ch.ID)
	if !cerrors.IsNotFound(err) {
		t.Errorf("[%s] expected NotFound after delete, got %v", label, err)
	}

	// 12. List should be empty.
	channels, err = listChannels(ctx)
	if err != nil {
		t.Fatalf("[%s] ListNotificationChannels after delete: %v", label, err)
	}

	if len(channels) != 0 {
		t.Errorf("[%s] expected 0 channels after delete, got %d", label, len(channels))
	}
}

func TestAlarmActionsAWS(t *testing.T) {
	clock := config.NewFakeClock(time.Date(2024, 1, 1, 12, 0, 0, 0, time.UTC))
	p := cloudemu.NewAWS(config.WithClock(clock))
	testAlarmActions(t, "AWS",
		p.CloudWatch.CreateNotificationChannel,
		p.CloudWatch.DeleteNotificationChannel,
		p.CloudWatch.GetNotificationChannel,
		p.CloudWatch.ListNotificationChannels,
		p.CloudWatch.CreateAlarm,
		p.CloudWatch.DescribeAlarms,
		p.CloudWatch.PutMetricData,
		p.CloudWatch.GetAlarmHistory,
		clock,
	)
}

func TestAlarmActionsAzure(t *testing.T) {
	clock := config.NewFakeClock(time.Date(2024, 1, 1, 12, 0, 0, 0, time.UTC))
	p := cloudemu.NewAzure(config.WithClock(clock))
	testAlarmActions(t, "Azure",
		p.Monitor.CreateNotificationChannel,
		p.Monitor.DeleteNotificationChannel,
		p.Monitor.GetNotificationChannel,
		p.Monitor.ListNotificationChannels,
		p.Monitor.CreateAlarm,
		p.Monitor.DescribeAlarms,
		p.Monitor.PutMetricData,
		p.Monitor.GetAlarmHistory,
		clock,
	)
}

func TestAlarmActionsGCP(t *testing.T) {
	clock := config.NewFakeClock(time.Date(2024, 1, 1, 12, 0, 0, 0, time.UTC))
	p := cloudemu.NewGCP(config.WithClock(clock))
	testAlarmActions(t, "GCP",
		p.CloudMonitoring.CreateNotificationChannel,
		p.CloudMonitoring.DeleteNotificationChannel,
		p.CloudMonitoring.GetNotificationChannel,
		p.CloudMonitoring.ListNotificationChannels,
		p.CloudMonitoring.CreateAlarm,
		p.CloudMonitoring.DescribeAlarms,
		p.CloudMonitoring.PutMetricData,
		p.CloudMonitoring.GetAlarmHistory,
		clock,
	)
}

// TestAlarmStateChangeEventToSQS pins that an alarm transition reaches an SQS
// queue through a default-bus EventBridge rule, as on AWS.
func TestAlarmStateChangeEventToSQS(t *testing.T) {
	ctx := context.Background()
	p := cloudemu.NewAWS()

	q, err := p.SQS.CreateQueue(ctx, mqdriver.QueueConfig{Name: "alarm-events"})
	if err != nil {
		t.Fatal(err)
	}

	if _, err := p.EventBridge.PutRule(ctx, &ebdriver.RuleConfig{
		Name: "alarms", EventPattern: `{"source":["aws.cloudwatch"],"detail-type":["CloudWatch Alarm State Change"]}`,
	}); err != nil {
		t.Fatal(err)
	}

	if err := p.EventBridge.PutTargets(ctx, "", "alarms", []ebdriver.Target{{ID: "q", ARN: q.ARN}}); err != nil {
		t.Fatal(err)
	}

	if err := p.CloudWatch.CreateAlarm(ctx, mondriver.AlarmConfig{
		Name: "late", Namespace: "App", MetricName: "Latency", ComparisonOperator: "GreaterThanThreshold",
		Threshold: 1, Period: 300, EvaluationPeriods: 1, Stat: "Average",
	}); err != nil {
		t.Fatal(err)
	}

	if err := p.CloudWatch.SetAlarmState(ctx, "late", "ALARM", "e2e"); err != nil {
		t.Fatal(err)
	}

	msgs, err := p.SQS.ReceiveMessages(ctx, mqdriver.ReceiveMessageInput{QueueURL: q.URL, MaxMessages: 10})
	if err != nil {
		t.Fatal(err)
	}

	if len(msgs) != 1 {
		t.Fatalf("got %d messages, want 1", len(msgs))
	}

	var ev struct {
		Source     string   `json:"source"`
		DetailType string   `json:"detail-type"`
		Resources  []string `json:"resources"`
		Detail     struct {
			AlarmName     string            `json:"alarmName"`
			State         map[string]string `json:"state"`
			PreviousState map[string]string `json:"previousState"`
		} `json:"detail"`
	}

	if err := json.Unmarshal([]byte(msgs[0].Body), &ev); err != nil {
		t.Fatal(err)
	}

	if ev.Source != "aws.cloudwatch" || ev.DetailType != "CloudWatch Alarm State Change" || ev.Detail.AlarmName != "late" {
		t.Fatalf("unexpected event: %s", msgs[0].Body)
	}

	if ev.Detail.State["value"] != "ALARM" || ev.Detail.PreviousState["value"] != "INSUFFICIENT_DATA" || len(ev.Resources) != 1 {
		t.Fatalf("unexpected detail: %s", msgs[0].Body)
	}
}
