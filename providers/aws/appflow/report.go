package appflow

import (
	"context"
	"encoding/json"
	"strconv"
	"strings"
	"time"

	"github.com/stackshy/cloudemu/v2/internal/awsevents"
	"github.com/stackshy/cloudemu/v2/services/appflow/driver"
	mondriver "github.com/stackshy/cloudemu/v2/services/monitoring/driver"
)

// EventBridge identity of AppFlow's flow run events. See "Flow notifications" in
// the AppFlow user guide.
const (
	eventSource   = "aws.appflow"
	eventRunStart = "AppFlow Start Flow Run Report"
	eventRunEnd   = "AppFlow End Flow Run Report"

	runStatusSuccessful = "Execution Successful"

	// eventTimeLayout is the timestamp form of the event detail, for example
	// 2021-08-24T09:02:47.643Z[UTC].
	eventTimeLayout = "2006-01-02T15:04:05.000Z[UTC]"
)

// AWS/AppFlow metrics, published on the FlowName dimension.
const (
	metricsNamespace = "AWS/AppFlow"
	unitCount        = "Count"
	unitMilliseconds = "Milliseconds"
)

// runEventDetail is the detail of a flow run event. The end fields are absent
// from the start event. Counts are strings, as in the real event.
type runEventDetail struct {
	FlowName          string `json:"flow-name"`
	CreatedBy         string `json:"created-by"`
	FlowArn           string `json:"flow-arn"`
	Source            string `json:"source"`
	Destination       string `json:"destination"`
	SourceObject      string `json:"source-object"`
	DestinationObject string `json:"destination-object"`
	TriggerType       string `json:"trigger-type"`
	StartTime         string `json:"start-time"`

	ExecutionID      string `json:"execution-id,omitempty"`
	EndTime          string `json:"end-time,omitempty"`
	RecordsProcessed string `json:"num-of-records-processed,omitempty"`
	RecordFailures   string `json:"num-of-record-failures,omitempty"`
	DataProcessed    string `json:"data-processed,omitempty"`
	Status           string `json:"status,omitempty"`
}

// SetEventPublisher wires the EventBridge default bus that flow run events are
// published to. Safe to leave unset: no events are emitted.
func (m *Mock) SetEventPublisher(p awsevents.Publisher) {
	m.events.SetPublisher(p)
}

// SetMonitoring wires the CloudWatch backend that receives the AWS/AppFlow
// metrics. Nil-safe: with no backend wired nothing is published.
func (m *Mock) SetMonitoring(mon mondriver.Monitoring) {
	m.monitoring = mon
}

// reportRunStarted publishes the event and metric of a run that just started. The
// caller must not hold runMu: a rule target may call back into AppFlow.
func (m *Mock) reportRunStarted(ctx context.Context, f *driver.Flow, run *executionRecord) {
	m.putMetrics(ctx, f.FlowName, run.StartedAt, mondriver.MetricDatum{
		MetricName: "FlowExecutionsStarted", Value: 1, Unit: unitCount,
	})
	m.events.Emit(ctx, eventSource, eventRunStart, newRunEventDetail(f, run), f.FlowArn)
}

// reportRunEnded publishes the event and metrics of a run that completed. Runs
// always succeed, because no data is moved that could fail.
func (m *Mock) reportRunEnded(ctx context.Context, f *driver.Flow, run *executionRecord) {
	elapsed := run.LastUpdatedAt.Sub(run.StartedAt)

	m.putMetrics(ctx, f.FlowName, run.LastUpdatedAt,
		mondriver.MetricDatum{MetricName: "FlowExecutionsSucceeded", Value: 1, Unit: unitCount},
		mondriver.MetricDatum{MetricName: "FlowExecutionTime", Value: float64(elapsed.Milliseconds()), Unit: unitMilliseconds},
		mondriver.MetricDatum{MetricName: "FlowExecutionRecordsProcessed", Value: float64(run.RecordsProcessed), Unit: unitCount},
	)

	d := newRunEventDetail(f, run)
	d.ExecutionID = run.ExecutionID
	d.EndTime = run.LastUpdatedAt.UTC().Format(eventTimeLayout)
	d.RecordsProcessed = strconv.FormatInt(run.RecordsProcessed, 10)
	d.RecordFailures = "0"
	d.DataProcessed = strconv.FormatInt(run.BytesProcessed, 10)
	d.Status = runStatusSuccessful

	m.events.Emit(ctx, eventSource, eventRunEnd, d, f.FlowArn)
}

func (m *Mock) putMetrics(ctx context.Context, flowName string, at time.Time, data ...mondriver.MetricDatum) {
	if m.monitoring == nil {
		return
	}

	for i := range data {
		data[i].Namespace = metricsNamespace
		data[i].Dimensions = map[string]string{"FlowName": flowName}
		data[i].Timestamp = at
	}

	_ = m.monitoring.PutMetricData(ctx, data)
}

func newRunEventDetail(f *driver.Flow, run *executionRecord) runEventDetail {
	var (
		src struct {
			endpoint
			Properties map[string]objectProperties `json:"sourceConnectorProperties"`
		}
		dst []struct {
			endpoint
			Properties map[string]objectProperties `json:"destinationConnectorProperties"`
		}
	)

	// The blocks are stored as sent; one that does not parse is left blank.
	_ = json.Unmarshal(f.Extra["sourceFlowConfig"], &src)
	_ = json.Unmarshal(f.Extra["destinationFlowConfigList"], &dst)

	d := runEventDetail{
		FlowName: f.FlowName, CreatedBy: f.CreatedBy, FlowArn: f.FlowArn,
		Source: src.String(), SourceObject: objectName(src.Properties),
		TriggerType: strings.ToUpper(f.TriggerType),
		StartTime:   run.StartedAt.UTC().Format(eventTimeLayout),
	}

	if len(dst) > 0 {
		d.Destination, d.DestinationObject = dst[0].String(), objectName(dst[0].Properties)
	}

	return d
}

// endpoint is the connector and profile on one side of a flow.
type endpoint struct {
	ConnectorType        string `json:"connectorType"`
	ConnectorProfileName string `json:"connectorProfileName"`
}

// String renders the endpoint as events do: TYPE, or TYPE/profile.
func (e endpoint) String() string {
	s := strings.ToUpper(e.ConnectorType)
	if e.ConnectorProfileName != "" {
		s += "/" + e.ConnectorProfileName
	}

	return s
}

// objectProperties are the properties that name the object a connector transfers.
type objectProperties struct {
	Object     string `json:"object"`
	ObjectPath string `json:"objectPath"`
	EntityName string `json:"entityName"`
	BucketName string `json:"bucketName"`
}

// objectName returns the object named by a connector properties union.
func objectName(union map[string]objectProperties) string {
	for _, p := range union {
		switch {
		case p.Object != "":
			return p.Object
		case p.ObjectPath != "":
			return p.ObjectPath
		case p.EntityName != "":
			return p.EntityName
		case p.BucketName != "":
			return "s3://" + p.BucketName
		}
	}

	return ""
}
