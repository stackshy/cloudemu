//go:build unix

package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore/to"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/eventgrid/armeventgrid/v2"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/resources/armresources"
	"github.com/aws/aws-sdk-go-v2/aws"
	awscw "github.com/aws/aws-sdk-go-v2/service/cloudwatch"
	cwtypes "github.com/aws/aws-sdk-go-v2/service/cloudwatch/types"
	awseb "github.com/aws/aws-sdk-go-v2/service/eventbridge"
	ebtypes "github.com/aws/aws-sdk-go-v2/service/eventbridge/types"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	ocimon "github.com/oracle/oci-go-sdk/v65/monitoring"
	"google.golang.org/api/logging/v2"
	"google.golang.org/api/monitoring/v3"
	"google.golang.org/api/pubsub/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"

	"github.com/stackshy/cloudemu/v2/internal/sdkconfig"
	"github.com/stackshy/cloudemu/v2/internal/servetest"
)

// shutdownTimeout is the --shutdown-timeout of the backlog row.
const shutdownTimeout = 3 * time.Second

// k8sTickTimeout is how long a pod may take to run on the default one second
// Kubernetes tick.
const k8sTickTimeout = 30 * time.Second

// TestServeWorkers holds the background work rows: serve's own work stops
// when serve stops.
func TestServeWorkers(t *testing.T) {
	runServeRows(t, []serveRow{
		{
			Name: "serve/shutdown-with-backlog", Leg: servetest.LegAWS,
			Opts: []servetest.Option{servetest.WithFlags("--shutdown-timeout", shutdownTimeout.String(), "--latency", "500ms")},
			Run:  serveShutdownWithBacklog,
		},
		{
			Name: "serve/workers-stop-on-reset", Leg: servetest.LegAWS,
			Run: serveWorkersStopOnReset,
		},
		{
			Name: "serve/workers-stop-on-repeated-reset", Leg: servetest.LegAWS,
			Run: serveWorkersStopOnRepeatedReset,
		},
		{
			Name: "serve/workers-full-queue-counts-drops", Leg: servetest.LegAWS,
			Run: serveWorkersFullQueueCountsDrops,
		},
		{
			Name: "serve/k8s-ticks-independent", Leg: servetest.LegOther,
			Opts: []servetest.Option{
				servetest.WithProviders(servetest.AWS, servetest.K8s),
				servetest.WithFlags("--tick-interval", "0", "--k8s-progression"),
			},
			Run: serveK8sTicksIndependent,
		},
		{
			Name: "serve/oci-alarm-ticks", Leg: servetest.LegOther,
			Opts: []servetest.Option{servetest.WithProviders(servetest.OCI), servetest.WithFlags("--tick-interval", "5s")},
			Run:  serveOCIAlarmTicks,
		},
		{
			Name: "gcp/pubsub/push-after-reset", Leg: servetest.LegGCP,
			Run: pubsubPushAfterReset,
		},
		{
			Name: "azure/eventgrid/resource-event-after-reset", Leg: servetest.LegAzure,
			Run: eventGridResourceEventAfterReset,
		},
		{
			Name: "serve/cloudlogging-under-lock", Leg: servetest.LegGCP,
			Run: serveCloudLoggingUnderLock,
		},
	})
}

// serveCloudLoggingUnderLock is W06: a log write fires an alert whose webhook
// channel is slow. The same log can be listed meanwhile.
func serveCloudLoggingUnderLock(t *testing.T, inst *servetest.Instance) error {
	inst.SkipInDocker(t, "the webhook listens on the test's 127.0.0.1")

	const (
		project   = "projects/" + defaultProject
		logName   = project + "/logs/w06"
		listLimit = time.Second
	)

	ctx := t.Context()
	sink := newSlowSink(t, sinkHoldShort)

	mon, err := gcpClient(ctx, inst, "/", monitoring.NewService)
	if err != nil {
		return err
	}

	lg, err := gcpClient(ctx, inst, "/", logging.NewService)
	if err != nil {
		return err
	}

	channel, err := mon.Projects.NotificationChannels.Create(project, &monitoring.NotificationChannel{
		Type: "webhook_tokenauth", Labels: map[string]string{"url": sink.url()},
	}).Context(ctx).Do()
	if err != nil {
		return fmt.Errorf("notification channel: %w", err)
	}

	if err := errors.Join(
		gcpDo(mon.Projects.AlertPolicies.Create(project, &monitoring.AlertPolicy{
			DisplayName: "log writes", Combiner: "OR", NotificationChannels: []string{channel.Name},
			Conditions: []*monitoring.Condition{{DisplayName: "any write", ConditionThreshold: &monitoring.MetricThreshold{
				Filter:     `metric.type="logging.googleapis.com/api/request_count" AND resource.type="global"`,
				Comparison: "COMPARISON_GT", ThresholdValue: 0, Duration: "0s", ForceSendFields: []string{"ThresholdValue"},
			}}},
		}).Context(ctx).Do),
		gcpDo(lg.Entries.Write(&logging.WriteLogEntriesRequest{
			LogName: logName, Resource: &logging.MonitoredResource{Type: "global"},
			Entries: []*logging.LogEntry{{TextPayload: "hi"}},
		}).Context(ctx).Do),
	); err != nil {
		return err
	}

	if err := sink.waitArrival(firstArrivalWait); err != nil {
		return err
	}

	began := time.Now()

	list, err := lg.Entries.List(&logging.ListLogEntriesRequest{
		ResourceNames: []string{project}, Filter: `logName="` + logName + `"`,
	}).Context(ctx).Do()
	if err != nil {
		return fmt.Errorf("list: %w", err)
	}

	if took := time.Since(began); took > listLimit || len(list.Entries) != 1 {
		return fmt.Errorf("%w: list took %v and found %d entries", errUnexpected, took, len(list.Entries))
	}

	return nil
}

// The OCI alarm row: how long the alarm may take to fire after its one minute
// of pending time, and how often its status is read.
const (
	ociAlarmPending = time.Minute
	ociAlarmTimeout = 90 * time.Second
	ociAlarmPoll    = 2 * time.Second
)

// serveOCIAlarmTicks is W08: an OCI alarm with a pending duration of one
// minute gets one breaching datapoint and nothing after it. The alarm waits its
// pending duration and then fires, because serve evaluates it on every tick.
func serveOCIAlarmTicks(t *testing.T, inst *servetest.Instance) error {
	ctx := t.Context()

	c, err := ociMonitoring(inst)
	if err != nil {
		return err
	}

	if err := ociCreateAlarm(ctx, &c, "w08", "PT1M"); err != nil {
		return fmt.Errorf("CreateAlarm: %w", err)
	}

	start := time.Now()

	if err := ociPostMetric(ctx, inst, 95); err != nil {
		return fmt.Errorf("PostMetricData: %w", err)
	}

	var status ocimon.AlarmStatusSummaryStatusEnum

	for time.Since(start) < ociAlarmTimeout {
		if status, err = ociAlarmStatus(ctx, &c, "w08"); err != nil {
			return err
		}

		if status == ocimon.AlarmStatusSummaryStatusFiring {
			if took := time.Since(start); took < ociAlarmPending {
				return fmt.Errorf("%w: the alarm fired after %v, before its pending duration", errUnexpected, took)
			}

			return nil
		}

		time.Sleep(ociAlarmPoll)
	}

	return fmt.Errorf("%w: the alarm is %s after %v, not FIRING", errUnexpected, status, ociAlarmTimeout)
}

// serveK8sTicksIndependent runs serve with the service ticks off: a pod made
// with client-go starts Pending and still reaches Running, because the
// Kubernetes data plane ticks on its own interval.
func serveK8sTicksIndependent(t *testing.T, inst *servetest.Instance) error {
	ctx := t.Context()

	cfg, err := eksCluster(ctx, inst, "ticks")
	if err != nil {
		return err
	}

	cs, err := kubernetes.NewForConfig(cfg)
	if err != nil {
		return err
	}

	pods := cs.CoreV1().Pods(metav1.NamespaceDefault)

	pod, err := pods.Create(ctx, &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: "ticked"},
		Spec:       corev1.PodSpec{Containers: []corev1.Container{{Name: "app", Image: "nginx"}}},
	}, metav1.CreateOptions{})
	if err != nil {
		return err
	}

	if pod.Status.Phase != corev1.PodPending {
		return fmt.Errorf("%w: a new pod is %s, want Pending", errUnexpected, pod.Status.Phase)
	}

	for deadline := time.Now().Add(k8sTickTimeout); time.Now().Before(deadline); time.Sleep(podsPoll) {
		if pod, err = pods.Get(ctx, "ticked", metav1.GetOptions{}); err != nil {
			return err
		}

		if pod.Status.Phase == corev1.PodRunning {
			return nil
		}
	}

	return fmt.Errorf("%w: the pod is still %s after %v", errUnexpected, pod.Status.Phase, k8sTickTimeout)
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

// Worker row sizes. maxSinkConcurrency is how many API destination calls one
// EventBridge may have open at once.
const (
	workerEvents       = 300
	repeatedResets     = 5
	repeatedEvents     = 100
	eventsPerPut       = 10
	maxSinkConcurrency = 64
	sinkHoldShort      = time.Second
	sinkHoldLong       = 4 * time.Second
	afterResetWait     = 2 * time.Second
	resetGrace         = 250 * time.Millisecond
	firstArrivalWait   = 10 * time.Second
)

// serveWorkersStopOnReset is W01: an EventBridge API destination whose
// endpoint answers after 1 s gets 300 events, then /_cloudemu/reset. No call
// reaches the endpoint after the reset, and the endpoint never sees more
// calls at once than one EventBridge makes.
func serveWorkersStopOnReset(t *testing.T, inst *servetest.Instance) error {
	inst.SkipInDocker(t, "the API destination endpoint listens on the test's 127.0.0.1")

	ctx := t.Context()
	sink := newSlowSink(t, sinkHoldShort)
	eb := awsEventBridge(inst)

	if err := putToAPIDestination(ctx, eb, sink.url(), workerEvents); err != nil {
		return err
	}

	if err := sink.waitArrival(firstArrivalWait); err != nil {
		return err
	}

	if err := inst.Admin().Reset(ctx); err != nil {
		return fmt.Errorf("reset: %w", err)
	}

	resetAt := time.Now()

	time.Sleep(afterResetWait)

	if n := sink.arrivedAfter(resetAt.Add(resetGrace)); n > 0 {
		return fmt.Errorf("%w: %d deliveries reached the sink after reset", errUnexpected, n)
	}

	return sink.checkPeak()
}

// serveWorkersStopOnRepeatedReset resets five times, each time with 100
// events in flight to an endpoint that holds every call for 4 s. Within 2 s of
// each reset no call is still open at the endpoint, so the work of the old
// state does not pile up, and no call arrives after the last reset.
func serveWorkersStopOnRepeatedReset(t *testing.T, inst *servetest.Instance) error {
	inst.SkipInDocker(t, "the API destination endpoint listens on the test's 127.0.0.1")

	ctx := t.Context()
	sink := newSlowSink(t, sinkHoldLong)
	eb := awsEventBridge(inst)

	var resetAt time.Time

	for round := range repeatedResets {
		since := time.Now()

		if err := putToAPIDestination(ctx, eb, sink.url(), repeatedEvents); err != nil {
			return fmt.Errorf("round %d: %w", round, err)
		}

		if err := sink.waitArrivalSince(since, firstArrivalWait); err != nil {
			return fmt.Errorf("round %d: %w", round, err)
		}

		if err := inst.Admin().Reset(ctx); err != nil {
			return fmt.Errorf("round %d: reset: %w", round, err)
		}

		resetAt = time.Now()

		if open := sink.waitIdle(afterResetWait); open > 0 {
			return fmt.Errorf("%w: round %d: %d deliveries still open at the sink %v after reset",
				errUnexpected, round, open, afterResetWait)
		}
	}

	if n := sink.arrivedAfter(resetAt.Add(resetGrace)); n > 0 {
		return fmt.Errorf("%w: %d deliveries reached the sink after reset", errUnexpected, n)
	}

	return sink.checkPeak()
}

// resourceEventWrites is how many resource group writes the resource event row
// makes: more than Event Grid delivers at once, so some of their events still
// wait when the reset comes.
const resourceEventWrites = 200

// eventGridResourceEventAfterReset subscribes an endpoint that answers after
// 1 s to the write events of a resource group, writes the group 200 times and
// resets. No event reaches the endpoint after the reset.
func eventGridResourceEventAfterReset(t *testing.T, inst *servetest.Instance) error {
	inst.SkipInDocker(t, "the webhook listens on the test's 127.0.0.1")

	const group = "w-resource-events"

	ctx := t.Context()
	sink := newSlowSink(t, sinkHoldShort)

	if err := azGroup(ctx, inst, group, nil); err != nil {
		return fmt.Errorf("create resource group: %w", err)
	}

	if err := subscribeGroupWrites(ctx, inst, group, sink.url()); err != nil {
		return err
	}

	groups, err := armresources.NewResourceGroupsClient(azureSubscription, sdkCred(), azureOpts(inst))
	if err != nil {
		return err
	}

	for i := range resourceEventWrites {
		in := armresources.ResourceGroup{Location: to.Ptr(azLocation), Tags: map[string]*string{"n": to.Ptr(strconv.Itoa(i))}}
		if _, err := groups.CreateOrUpdate(ctx, group, in, nil); err != nil {
			return fmt.Errorf("write resource group: %w", err)
		}
	}

	if err := sink.waitArrival(firstArrivalWait); err != nil {
		return err
	}

	if err := inst.Admin().Reset(ctx); err != nil {
		return fmt.Errorf("reset: %w", err)
	}

	resetAt := time.Now()

	time.Sleep(afterResetWait)

	if n := sink.arrivedAfter(resetAt.Add(resetGrace)); n > 0 {
		return fmt.Errorf("%w: delivery after reset: %d events reached the sink", errUnexpected, n)
	}

	if n := sink.arrivedAfter(time.Time{}); n >= resourceEventWrites {
		return fmt.Errorf("%w: all %d events were delivered before the reset, so the row proves nothing", errUnexpected, n)
	}

	return nil
}

// subscribeGroupWrites sends the resource write events of a resource group to
// the webhook url.
func subscribeGroupWrites(ctx context.Context, inst *servetest.Instance, group, url string) error {
	subs, err := armeventgrid.NewEventSubscriptionsClient(azureSubscription, sdkCred(), azureOpts(inst))
	if err != nil {
		return err
	}

	p, err := subs.BeginCreateOrUpdate(ctx, azGroupID(group), "hook", armeventgrid.EventSubscription{
		Properties: &armeventgrid.EventSubscriptionProperties{
			Destination: &armeventgrid.WebHookEventSubscriptionDestination{
				EndpointType: to.Ptr(armeventgrid.EndpointTypeWebHook),
				Properties:   &armeventgrid.WebHookEventSubscriptionDestinationProperties{EndpointURL: to.Ptr(url)},
			},
			Filter: &armeventgrid.EventSubscriptionFilter{
				IncludedEventTypes: []*string{to.Ptr("Microsoft.Resources.ResourceWriteSuccess")},
			},
		},
	}, nil)
	if err != nil {
		return fmt.Errorf("create event subscription: %w", err)
	}

	if _, err := p.PollUntilDone(ctx, azPollOpts()); err != nil {
		return fmt.Errorf("create event subscription: %w", err)
	}

	return nil
}

// The full queue row: every event has overflowTargets API destination targets,
// so overflowEvents of them ask for more calls than the 64 workers and the
// queue of 10,000 hold.
const (
	overflowRules   = 2
	overflowTargets = 10
	overflowEvents  = 1200
)

// serveWorkersFullQueueCountsDrops sends more API destination calls than the
// bounded queue holds, to an endpoint that answers after 4 s. The calls that
// find the queue full count as FailedInvocations of their rule, and the
// endpoint never sees more than 64 calls at once.
func serveWorkersFullQueueCountsDrops(t *testing.T, inst *servetest.Instance) error {
	inst.SkipInDocker(t, "the API destination endpoint listens on the test's 127.0.0.1")

	ctx := t.Context()
	sink := newSlowSink(t, sinkHoldLong)
	eb := awsEventBridge(inst)

	dest, err := createAPIDestination(ctx, eb, sink.url())
	if err != nil {
		return err
	}

	for r := range overflowRules {
		if err := putAPIDestinationRule(ctx, eb, fmt.Sprintf("w01-%d", r), dest, overflowTargets/overflowRules); err != nil {
			return err
		}
	}

	if err := putWorkerEvents(ctx, eb, overflowEvents); err != nil {
		return err
	}

	failed, err := failedInvocations(ctx, inst, "w01-0", "w01-1")
	if err != nil {
		return err
	}

	// At most two rounds of 64 calls finish while the events are sent.
	if want := overflowEvents*overflowTargets - 10_000 - 3*maxSinkConcurrency; failed < float64(want) {
		return fmt.Errorf("%w: %v FailedInvocations for %d calls, want at least %d", errUnexpected, failed,
			overflowEvents*overflowTargets, want)
	}

	return sink.checkPeak()
}

// Pub/Sub push row: the messages one publish sends and how long the endpoint
// holds each.
const (
	pushTopic    = "projects/" + gcpProject + "/topics/push-reset"
	pushSub      = "projects/" + gcpProject + "/subscriptions/push-reset-sub"
	pushMessages = 40
)

// pubsubPushAfterReset pushes to an endpoint on 127.0.0.1: the first message
// arrives. A second publish has most of its messages waiting when
// /_cloudemu/reset runs, and none of them reaches the endpoint after it.
func pubsubPushAfterReset(t *testing.T, inst *servetest.Instance) error {
	inst.SkipInDocker(t, "the push endpoint listens on the test's 127.0.0.1")

	ctx := t.Context()
	sink := newSlowSink(t, sinkHoldShort)

	svc, err := pubsub.NewService(ctx, gcpOpts(inst, "/")...)
	if err != nil {
		return err
	}

	if _, err := svc.Projects.Topics.Create(pushTopic, &pubsub.Topic{}).Context(ctx).Do(); err != nil {
		return fmt.Errorf("create topic: %w", err)
	}

	if _, err := svc.Projects.Subscriptions.Create(pushSub, &pubsub.Subscription{
		Topic: pushTopic, PushConfig: &pubsub.PushConfig{PushEndpoint: sink.url()},
	}).Context(ctx).Do(); err != nil {
		return fmt.Errorf("create push subscription: %w", err)
	}

	if err := pubsubPublish(ctx, svc, pushTopic, "first"); err != nil {
		return fmt.Errorf("publish: %w", err)
	}

	if err := sink.waitArrival(firstArrivalWait); err != nil {
		return err
	}

	backlog := &pubsub.PublishRequest{}
	for range pushMessages {
		backlog.Messages = append(backlog.Messages, &pubsub.PubsubMessage{Data: "YmFja2xvZw=="})
	}

	since := time.Now()

	// The publish may still run when the reset comes, so its answer is not checked.
	var wg sync.WaitGroup
	defer wg.Wait()

	wg.Go(func() { _, _ = svc.Projects.Topics.Publish(pushTopic, backlog).Context(ctx).Do() })

	if err := sink.waitArrivalSince(since, firstArrivalWait); err != nil {
		return err
	}

	if err := inst.Admin().Reset(ctx); err != nil {
		return fmt.Errorf("reset: %w", err)
	}

	resetAt := time.Now()

	time.Sleep(afterResetWait)

	if n := sink.arrivedAfter(resetAt.Add(resetGrace)); n > 0 {
		return fmt.Errorf("%w: delivery after reset: %d messages reached the endpoint", errUnexpected, n)
	}

	return nil
}

// failedInvocations sums the AWS/Events FailedInvocations metric of the rules.
func failedInvocations(ctx context.Context, inst *servetest.Instance, rules ...string) (float64, error) {
	cw := awscw.NewFromConfig(sdkconfig.AWS(inst.URL[servetest.AWS], "us-east-1", "test", "test", ""))
	sum := 0.0

	for _, rule := range rules {
		out, err := cw.GetMetricStatistics(ctx, &awscw.GetMetricStatisticsInput{
			Namespace: aws.String("AWS/Events"), MetricName: aws.String("FailedInvocations"),
			Dimensions: []cwtypes.Dimension{
				{Name: aws.String("RuleName"), Value: aws.String(rule)},
				{Name: aws.String("EventBusName"), Value: aws.String("default")},
			},
			StartTime: aws.Time(time.Now().Add(-time.Hour)), EndTime: aws.Time(time.Now().Add(time.Hour)),
			Period: aws.Int32(3600), Statistics: []cwtypes.Statistic{cwtypes.StatisticSum},
		})
		if err != nil {
			return 0, fmt.Errorf("GetMetricStatistics: %w", err)
		}

		for i := range out.Datapoints {
			sum += aws.ToFloat64(out.Datapoints[i].Sum)
		}
	}

	return sum, nil
}

func awsEventBridge(inst *servetest.Instance) *awseb.Client {
	return awseb.NewFromConfig(sdkconfig.AWS(inst.URL[servetest.AWS], "us-east-1", "test", "test", ""))
}

// putToAPIDestination creates an API destination for url, a rule and its
// target, then puts n matching events.
func putToAPIDestination(ctx context.Context, eb *awseb.Client, url string, n int) error {
	dest, err := createAPIDestination(ctx, eb, url)
	if err != nil {
		return err
	}

	if err := putAPIDestinationRule(ctx, eb, "w01", dest, 1); err != nil {
		return err
	}

	return putWorkerEvents(ctx, eb, n)
}

// createAPIDestination creates an API key connection and an API destination
// for url, and returns the destination's ARN.
func createAPIDestination(ctx context.Context, eb *awseb.Client, url string) (string, error) {
	conn, err := eb.CreateConnection(ctx, &awseb.CreateConnectionInput{
		Name: aws.String("w01"), AuthorizationType: ebtypes.ConnectionAuthorizationTypeApiKey,
		AuthParameters: &ebtypes.CreateConnectionAuthRequestParameters{
			ApiKeyAuthParameters: &ebtypes.CreateConnectionApiKeyAuthRequestParameters{
				ApiKeyName: aws.String("x-api-key"), ApiKeyValue: aws.String("w01"),
			},
		},
	})
	if err != nil {
		return "", fmt.Errorf("CreateConnection: %w", err)
	}

	dest, err := eb.CreateApiDestination(ctx, &awseb.CreateApiDestinationInput{
		Name: aws.String("w01"), ConnectionArn: conn.ConnectionArn,
		InvocationEndpoint: aws.String(url), HttpMethod: ebtypes.ApiDestinationHttpMethodPost,
	})
	if err != nil {
		return "", fmt.Errorf("CreateApiDestination: %w", err)
	}

	return aws.ToString(dest.ApiDestinationArn), nil
}

// putAPIDestinationRule creates a rule for the worker events with n targets
// that all call the API destination dest.
func putAPIDestinationRule(ctx context.Context, eb *awseb.Client, name, dest string, n int) error {
	if _, err := eb.PutRule(ctx, &awseb.PutRuleInput{Name: aws.String(name), EventPattern: aws.String(`{"source":["w01"]}`)}); err != nil {
		return fmt.Errorf("PutRule: %w", err)
	}

	targets := make([]ebtypes.Target, n)
	for i := range targets {
		targets[i] = ebtypes.Target{Id: aws.String(fmt.Sprintf("d%d", i)), Arn: aws.String(dest)}
	}

	if _, err := eb.PutTargets(ctx, &awseb.PutTargetsInput{Rule: aws.String(name), Targets: targets}); err != nil {
		return fmt.Errorf("PutTargets: %w", err)
	}

	return nil
}

// putWorkerEvents puts n events that match the worker rules.
func putWorkerEvents(ctx context.Context, eb *awseb.Client, n int) error {
	entries := make([]ebtypes.PutEventsRequestEntry, eventsPerPut)
	for i := range entries {
		entries[i] = ebtypes.PutEventsRequestEntry{Source: aws.String("w01"), DetailType: aws.String("t"), Detail: aws.String(`{}`)}
	}

	for range n / eventsPerPut {
		if _, err := eb.PutEvents(ctx, &awseb.PutEventsInput{Entries: entries}); err != nil {
			return fmt.Errorf("PutEvents: %w", err)
		}
	}

	return nil
}

// slowSink is a user endpoint on 127.0.0.1 that holds every call
// for hold, or until the caller gives up. It records when each call arrived
// and the most calls it had open at once.
type slowSink struct {
	srv  *httptest.Server
	hold time.Duration
	done chan struct{}

	mu       sync.Mutex
	arrivals []time.Time
	open     int
	peak     int
}

func newSlowSink(t *testing.T, hold time.Duration) *slowSink {
	t.Helper()

	s := &slowSink{hold: hold, done: make(chan struct{})}
	s.srv = httptest.NewServer(http.HandlerFunc(s.serve))

	t.Cleanup(func() {
		close(s.done)
		s.srv.Close()
	})

	return s
}

func (s *slowSink) url() string { return s.srv.URL + "/w01" }

func (s *slowSink) serve(w http.ResponseWriter, r *http.Request) {
	// Read the body first: the server sees the caller hang up only then.
	_, _ = io.Copy(io.Discard, r.Body)

	s.mu.Lock()
	s.arrivals = append(s.arrivals, time.Now())
	s.open++
	s.peak = max(s.peak, s.open)
	s.mu.Unlock()

	defer func() {
		s.mu.Lock()
		s.open--
		s.mu.Unlock()
	}()

	select {
	case <-time.After(s.hold):
	case <-r.Context().Done():
		return
	case <-s.done:
	}

	w.WriteHeader(http.StatusOK)
}

func (s *slowSink) waitArrival(limit time.Duration) error {
	return s.waitArrivalSince(time.Time{}, limit)
}

// waitArrivalSince waits until a call arrived after since.
func (s *slowSink) waitArrivalSince(since time.Time, limit time.Duration) error {
	for deadline := time.Now().Add(limit); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		if s.arrivedAfter(since) > 0 {
			return nil
		}
	}

	return fmt.Errorf("%w: no call reached the sink within %v", errUnexpected, limit)
}

// waitIdle waits up to limit for the sink to have no open call and returns
// how many are still open.
func (s *slowSink) waitIdle(limit time.Duration) int {
	for deadline := time.Now().Add(limit); ; time.Sleep(20 * time.Millisecond) {
		s.mu.Lock()
		open := s.open
		s.mu.Unlock()

		if open == 0 || time.Now().After(deadline) {
			return open
		}
	}
}

func (s *slowSink) arrivedAfter(at time.Time) int {
	s.mu.Lock()
	defer s.mu.Unlock()

	n := 0

	for _, a := range s.arrivals {
		if a.After(at) {
			n++
		}
	}

	return n
}

func (s *slowSink) checkPeak() error {
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.peak > maxSinkConcurrency {
		return fmt.Errorf("%w: %d API destination calls were open at once, want at most %d", errUnexpected, s.peak, maxSinkConcurrency)
	}

	return nil
}
