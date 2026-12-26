//go:build unix

package main

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore/to"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/monitor/armmonitor"
	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/cloudwatch"
	cwtypes "github.com/aws/aws-sdk-go-v2/service/cloudwatch/types"
	"github.com/aws/aws-sdk-go-v2/service/sns"
	"github.com/aws/aws-sdk-go-v2/service/sqs"
	sqstypes "github.com/aws/aws-sdk-go-v2/service/sqs/types"
	"github.com/aws/smithy-go"
	"google.golang.org/api/googleapi"
	monitoring "google.golang.org/api/monitoring/v3"
	pubsub "google.golang.org/api/pubsub/v1"

	"github.com/stackshy/cloudemu/v2/internal/sdkconfig"
	"github.com/stackshy/cloudemu/v2/internal/servetest"
)

// alertWait is how long a delivery of a fired alert may take.
const alertWait = 10 * time.Second

// TestServeMetrics holds the metric rows: quotas of the metric write APIs, and
// alerts that fire on the write that crosses their threshold.
func TestServeMetrics(t *testing.T) {
	runServeRows(t, []serveRow{
		{Name: "serve/cloudwatch-putmetricdata-quota", Leg: servetest.LegAWS, Run: cloudWatchPutQuota},
		{Name: "serve/cloudwatch-alarm-action", Leg: servetest.LegAWS, Run: cloudWatchAlarmAction},
		{Name: "serve/azure-metric-alert-fires", Leg: servetest.LegAzure, Run: azureMetricAlertFires},
		{
			Name: "serve/gcp-alert-policy-fires", Leg: servetest.LegGCP, Run: gcpAlertPolicyFires,
			// No condition of a policy made through the API is evaluated against its metric.
			Gap: &servetest.Gap{Issues: []string{"J1"}, Symptom: "got no incident"},
		},
		{Name: "serve/gcp-createtimeseries-rate", Leg: servetest.LegGCP, Run: gcpTimeSeriesRate},
	})
}

// cloudWatchPutQuota sends one entry more than PutMetricData takes. AWS
// refuses the request and stores nothing of it.
func cloudWatchPutQuota(t *testing.T, inst *servetest.Instance) error {
	ctx := t.Context()
	cw := awsCloudWatch(inst)

	data := make([]cwtypes.MetricDatum, 1_001)
	for i := range data {
		data[i] = cwtypes.MetricDatum{MetricName: aws.String("quota"), Value: aws.Float64(1)}
	}

	in := &cloudwatch.PutMetricDataInput{Namespace: aws.String("App/Quota"), MetricData: data}

	_, err := cw.PutMetricData(ctx, in)
	if err == nil {
		return fmt.Errorf("%w: PutMetricData accepted 1001 entries", errUnexpected)
	}

	var api smithy.APIError
	if !errors.As(err, &api) || !strings.HasPrefix(api.ErrorCode(), "InvalidParameterValue") || httpStatusOf(err) != http.StatusBadRequest {
		return fmt.Errorf("%w: PutMetricData of 1001 entries: %v, want InvalidParameterValue 400", errUnexpected, err)
	}

	list, err := cw.ListMetrics(ctx, &cloudwatch.ListMetricsInput{Namespace: aws.String("App/Quota")})
	if err != nil {
		return fmt.Errorf("ListMetrics: %w", err)
	}

	if len(list.Metrics) != 0 {
		return fmt.Errorf("%w: the refused request stored %d metrics", errUnexpected, len(list.Metrics))
	}

	in.MetricData = data[:1_000]
	if _, err := cw.PutMetricData(ctx, in); err != nil {
		return fmt.Errorf("PutMetricData of 1000 entries: %w", err)
	}

	return nil
}

// cloudWatchAlarmAction puts a value over an alarm's threshold: the alarm goes
// to ALARM on that put, and its SNS action reaches an SQS queue.
func cloudWatchAlarmAction(t *testing.T, inst *servetest.Instance) error {
	ctx := t.Context()
	cw, notify, queues := awsCloudWatch(inst), awsSNS(inst), awsSQS(inst)

	queueURL, topicARN, err := topicToQueue(ctx, notify, queues)
	if err != nil {
		return err
	}

	if _, err := cw.PutMetricAlarm(ctx, &cloudwatch.PutMetricAlarmInput{
		AlarmName: aws.String("errors-high"), Namespace: aws.String("App/Alarm"), MetricName: aws.String("Errors"),
		Statistic: cwtypes.StatisticMaximum, Period: aws.Int32(60), EvaluationPeriods: aws.Int32(1), Threshold: aws.Float64(10),
		ComparisonOperator: cwtypes.ComparisonOperatorGreaterThanThreshold, AlarmActions: []string{topicARN},
	}); err != nil {
		return fmt.Errorf("PutMetricAlarm: %w", err)
	}

	if _, err := cw.PutMetricData(ctx, &cloudwatch.PutMetricDataInput{
		Namespace: aws.String("App/Alarm"), MetricData: []cwtypes.MetricDatum{{MetricName: aws.String("Errors"), Value: aws.Float64(99)}},
	}); err != nil {
		return fmt.Errorf("PutMetricData: %w", err)
	}

	alarms, err := cw.DescribeAlarms(ctx, &cloudwatch.DescribeAlarmsInput{AlarmNames: []string{"errors-high"}})
	if err != nil || len(alarms.MetricAlarms) != 1 {
		return fmt.Errorf("%w: DescribeAlarms: %v %+v", errUnexpected, err, alarms)
	}

	if got := alarms.MetricAlarms[0].StateValue; got != cwtypes.StateValueAlarm {
		return fmt.Errorf("%w: the alarm is %s after the put, want ALARM", errUnexpected, got)
	}

	msgs, err := queues.ReceiveMessage(ctx, &sqs.ReceiveMessageInput{QueueUrl: aws.String(queueURL), WaitTimeSeconds: int32(alertWait / time.Second)})
	if err != nil {
		return fmt.Errorf("ReceiveMessage: %w", err)
	}

	if len(msgs.Messages) != 1 || !strings.Contains(aws.ToString(msgs.Messages[0].Body), "errors-high") {
		return fmt.Errorf("%w: the queue holds %d messages, want the notification of errors-high", errUnexpected, len(msgs.Messages))
	}

	return nil
}

// topicToQueue creates an SNS topic with an SQS queue subscribed to it.
func topicToQueue(ctx context.Context, notify *sns.Client, queues *sqs.Client) (queueURL, topicARN string, err error) {
	topic, err := notify.CreateTopic(ctx, &sns.CreateTopicInput{Name: aws.String("metric-alarms")})
	if err != nil {
		return "", "", fmt.Errorf("CreateTopic: %w", err)
	}

	q, err := queues.CreateQueue(ctx, &sqs.CreateQueueInput{QueueName: aws.String("metric-alarms")})
	if err != nil {
		return "", "", fmt.Errorf("CreateQueue: %w", err)
	}

	attrs, err := queues.GetQueueAttributes(ctx, &sqs.GetQueueAttributesInput{
		QueueUrl: q.QueueUrl, AttributeNames: []sqstypes.QueueAttributeName{sqstypes.QueueAttributeNameQueueArn},
	})
	if err != nil {
		return "", "", fmt.Errorf("GetQueueAttributes: %w", err)
	}

	if _, err := notify.Subscribe(ctx, &sns.SubscribeInput{
		TopicArn: topic.TopicArn, Protocol: aws.String("sqs"), Endpoint: aws.String(attrs.Attributes["QueueArn"]),
	}); err != nil {
		return "", "", fmt.Errorf("Subscribe: %w", err)
	}

	return aws.ToString(q.QueueUrl), aws.ToString(topic.TopicArn), nil
}

// azureMetricAlertFires creates a metric alert on a VM's Percentage CPU with a
// webhook action group, then restarts the VM: the metrics the restart emits
// cross the threshold and the webhook gets the alert.
func azureMetricAlertFires(t *testing.T, inst *servetest.Instance) error {
	inst.SkipInDocker(t, "serve posts the alert to a webhook of the test process")

	ctx := t.Context()

	vms, err := createAzureVM(ctx, inst, "alert-rg", "alert-vm")
	if err != nil {
		return err
	}

	hits := make(chan struct{}, 1)

	hook := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		select {
		case hits <- struct{}{}:
		default:
		}

		w.WriteHeader(http.StatusOK)
	}))
	defer hook.Close()

	vm, err := vms.Get(ctx, "alert-rg", "alert-vm", nil)
	if err != nil {
		return fmt.Errorf("get the VM: %w", err)
	}

	if err := azureCPUAlert(ctx, inst, to.Ptr(hook.URL), vm.ID); err != nil {
		return err
	}

	poller, err := vms.BeginRestart(ctx, "alert-rg", "alert-vm", nil)
	if err != nil {
		return fmt.Errorf("restart: %w", err)
	}

	if _, err := poller.PollUntilDone(ctx, nil); err != nil {
		return fmt.Errorf("restart: %w", err)
	}

	select {
	case <-hits:
		return nil
	case <-time.After(alertWait):
		return fmt.Errorf("%w: the webhook got no alert within %v", errUnexpected, alertWait)
	}
}

// azureCPUAlert creates an action group that posts to hook, and an alert on
// the average Percentage CPU of vmID that runs it.
func azureCPUAlert(ctx context.Context, inst *servetest.Instance, hook, vmID *string) error {
	groups, err := armmonitor.NewActionGroupsClient(azureSub, sdkconfig.AzureCredential(), azureOpts(inst))
	if err != nil {
		return err
	}

	alerts, err := armmonitor.NewMetricAlertsClient(azureSub, sdkconfig.AzureCredential(), azureOpts(inst))
	if err != nil {
		return err
	}

	group, err := groups.CreateOrUpdate(ctx, "alert-rg", "alert-ag", armmonitor.ActionGroupResource{
		Location: to.Ptr("global"),
		Properties: &armmonitor.ActionGroup{
			GroupShortName: to.Ptr("alert"), Enabled: to.Ptr(true),
			WebhookReceivers: []*armmonitor.WebhookReceiver{{Name: to.Ptr("hook"), ServiceURI: hook}},
		},
	}, nil)
	if err != nil {
		return fmt.Errorf("action group: %w", err)
	}

	if _, err := alerts.CreateOrUpdate(ctx, "alert-rg", "alert-cpu", armmonitor.MetricAlertResource{
		Location: to.Ptr("global"),
		Properties: &armmonitor.MetricAlertProperties{
			Severity: to.Ptr[int32](3), Enabled: to.Ptr(true), Scopes: []*string{vmID},
			EvaluationFrequency: to.Ptr("PT1M"), WindowSize: to.Ptr("PT5M"),
			Actions: []*armmonitor.MetricAlertAction{{ActionGroupID: group.ID}},
			Criteria: &armmonitor.MetricAlertSingleResourceMultipleMetricCriteria{
				ODataType: to.Ptr(armmonitor.OdatatypeMicrosoftAzureMonitorSingleResourceMultipleMetricCriteria),
				AllOf: []*armmonitor.MetricCriteria{{
					CriterionType: to.Ptr(armmonitor.CriterionTypeStaticThresholdCriterion),
					Name:          to.Ptr("cpu"), MetricName: to.Ptr("Percentage CPU"),
					MetricNamespace: to.Ptr("Microsoft.Compute/virtualMachines"), Operator: to.Ptr(armmonitor.OperatorGreaterThan),
					Threshold: to.Ptr(5.0), TimeAggregation: to.Ptr(armmonitor.AggregationTypeEnumAverage),
				}},
			},
		},
	}, nil); err != nil {
		return fmt.Errorf("metric alert: %w", err)
	}

	return nil
}

// gcpAlertPolicyFires writes a custom metric over an alert policy's threshold:
// the incident reaches the policy's Pub/Sub notification channel.
func gcpAlertPolicyFires(t *testing.T, inst *servetest.Instance) error {
	ctx := t.Context()

	const (
		project    = "projects/" + defaultProject
		topic      = project + "/topics/alerts"
		sub        = project + "/subscriptions/alerts"
		metricType = "custom.googleapis.com/app/errors"
	)

	ps, err := pubsub.NewService(ctx, sdkconfig.GCP(inst.URL[servetest.GCP]+"/", nil, "")...)
	if err != nil {
		return err
	}

	if _, err := ps.Projects.Topics.Create(topic, &pubsub.Topic{}).Do(); err != nil {
		return fmt.Errorf("topic: %w", err)
	}

	if _, err := ps.Projects.Subscriptions.Create(sub, &pubsub.Subscription{Topic: topic}).Do(); err != nil {
		return fmt.Errorf("subscription: %w", err)
	}

	mon, err := monitoring.NewService(ctx, sdkconfig.GCP(inst.URL[servetest.GCP]+"/", nil, "")...)
	if err != nil {
		return err
	}

	channel, err := mon.Projects.NotificationChannels.Create(project, &monitoring.NotificationChannel{
		Type: "pubsub", Labels: map[string]string{"topic": topic},
	}).Do()
	if err != nil {
		return fmt.Errorf("notification channel: %w", err)
	}

	if _, err := mon.Projects.AlertPolicies.Create(project, &monitoring.AlertPolicy{
		DisplayName: "errors", Combiner: "OR", NotificationChannels: []string{channel.Name},
		Conditions: []*monitoring.Condition{{DisplayName: "errors > 10", ConditionThreshold: &monitoring.MetricThreshold{
			Filter:     `metric.type="` + metricType + `" AND resource.type="global"`,
			Comparison: "COMPARISON_GT", ThresholdValue: 10, Duration: "0s",
		}}},
	}).Do(); err != nil {
		return fmt.Errorf("alert policy: %w", err)
	}

	if err := gcpWritePoint(mon, metricType, 99, time.Now()); err != nil {
		return fmt.Errorf("timeSeries.create: %w", err)
	}

	deadline := time.Now().Add(alertWait)

	for time.Now().Before(deadline) {
		res, err := ps.Projects.Subscriptions.Pull(sub, &pubsub.PullRequest{MaxMessages: 1, ReturnImmediately: true}).Do()
		if err != nil {
			return fmt.Errorf("pull: %w", err)
		}

		if len(res.ReceivedMessages) == 0 {
			time.Sleep(100 * time.Millisecond)

			continue
		}

		body, err := base64.StdEncoding.DecodeString(res.ReceivedMessages[0].Message.Data)
		if err != nil {
			return err
		}

		if !strings.Contains(string(body), `"state":"open"`) {
			return fmt.Errorf("%w: the notification is not an open incident: %s", errUnexpected, body)
		}

		return nil
	}

	return fmt.Errorf("%w: the notification channel got no incident within %v", errUnexpected, alertWait)
}

// gcpWritePoint writes one point of a custom metric on the global resource.
func gcpWritePoint(mon *monitoring.Service, metricType string, value float64, at time.Time) error {
	_, err := mon.Projects.TimeSeries.Create("projects/"+defaultProject, &monitoring.CreateTimeSeriesRequest{TimeSeries: []*monitoring.TimeSeries{{
		Metric: &monitoring.Metric{Type: metricType}, Resource: &monitoring.MonitoredResource{Type: "global"},
		Points: []*monitoring.Point{{
			Interval: &monitoring.TimeInterval{EndTime: at.UTC().Format(time.RFC3339)},
			Value:    &monitoring.TypedValue{DoubleValue: &value},
		}},
	}}}).Do()

	return err
}

// gcpTimeSeriesRate writes two points of one custom series a second apart.
// Cloud Monitoring takes one point per series in 5 seconds and refuses the
// second.
func gcpTimeSeriesRate(t *testing.T, inst *servetest.Instance) error {
	const metricType = "custom.googleapis.com/app/rate"

	mon, err := monitoring.NewService(t.Context(), sdkconfig.GCP(inst.URL[servetest.GCP]+"/", nil, "")...)
	if err != nil {
		return err
	}

	at := time.Now().Add(-time.Minute)
	if err := gcpWritePoint(mon, metricType, 1, at); err != nil {
		return fmt.Errorf("first point: %w", err)
	}

	err = gcpWritePoint(mon, metricType, 2, at.Add(time.Second))
	if err == nil {
		return fmt.Errorf("%w: second point accepted a second after the first", errUnexpected)
	}

	var api *googleapi.Error
	if !errors.As(err, &api) || api.Code != http.StatusBadRequest || !strings.Contains(api.Body, "INVALID_ARGUMENT") {
		return fmt.Errorf("%w: second point: %v, want INVALID_ARGUMENT 400", errUnexpected, err)
	}

	if err := gcpWritePoint(mon, metricType, 3, at.Add(5*time.Second)); err != nil {
		return fmt.Errorf("point after 5 seconds: %w", err)
	}

	return nil
}
