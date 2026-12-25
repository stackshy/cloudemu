package appflow_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/providers/aws/appflow"
	"github.com/stackshy/cloudemu/v2/providers/aws/cloudwatch"
	"github.com/stackshy/cloudemu/v2/services/appflow/driver"
	mondriver "github.com/stackshy/cloudemu/v2/services/monitoring/driver"
)

type publishedEvent struct {
	source, detailType string
	resources          []string
	detail             map[string]any
}

type recorder struct {
	mu        sync.Mutex
	events    []publishedEvent
	onPublish func()
}

func (r *recorder) PublishServiceEvent(_ context.Context, source, detailType string, detail any, resources []string) {
	raw, _ := json.Marshal(detail)

	var d map[string]any

	_ = json.Unmarshal(raw, &d)

	r.mu.Lock()
	r.events = append(r.events, publishedEvent{source, detailType, resources, d})
	r.mu.Unlock()

	if r.onPublish != nil {
		r.onPublish()
	}
}

func (r *recorder) types() []string {
	r.mu.Lock()
	defer r.mu.Unlock()

	out := make([]string, 0, len(r.events))
	for _, e := range r.events {
		out = append(out, e.detailType)
	}

	return out
}

const (
	startReport = "AppFlow Start Flow Run Report"
	endReport   = "AppFlow End Flow Run Report"
)

func requireException(t *testing.T, err error, want string) {
	t.Helper()

	var apiErr *driver.APIError
	if !errors.As(err, &apiErr) || apiErr.Exception != want {
		t.Fatalf("got %v, want %s", err, want)
	}
}

func fakeClock() *config.FakeClock {
	return config.NewFakeClock(time.Date(2026, 1, 2, 3, 4, 5, 678e6, time.UTC))
}

func asyncMock(t *testing.T) (*appflow.Mock, *config.FakeClock, *recorder) {
	t.Helper()

	clk := fakeClock()
	m := appflow.New(config.NewOptions(config.WithClock(clk), config.WithAsyncSettle()))
	rec := &recorder{}
	m.SetEventPublisher(rec)

	_, err := m.CreateFlow(context.Background(), &driver.CreateFlowInput{FlowName: "f1", Extra: sourceExtra()})
	requireNoError(t, err)

	return m, clk, rec
}

func start(t *testing.T, m *appflow.Mock, name string) string {
	t.Helper()

	_, id, err := m.StartFlow(context.Background(), name)
	requireNoError(t, err)

	return id
}

func records(t *testing.T, m *appflow.Mock, name string) []driver.FlowExecution {
	t.Helper()

	recs, _, err := m.DescribeFlowExecutionRecords(context.Background(), name, driver.Page{MaxResults: 1000})
	requireNoError(t, err)

	return recs
}

func TestRunEventsAndMetrics(t *testing.T) {
	ctx := context.Background()
	clk := fakeClock()
	opts := config.NewOptions(config.WithClock(clk))
	m := appflow.New(opts)
	cw := cloudwatch.New(opts)
	rec := &recorder{}

	m.SetMonitoring(cw)
	m.SetEventPublisher(rec)

	// A rule target that calls back into AppFlow must not deadlock.
	rec.onPublish = func() { records(t, m, "f1") }

	extra := sourceExtra()
	extra["sourceFlowConfig"] = json.RawMessage(
		`{"connectorType":"Veeva","connectorProfileName":"p","sourceConnectorProperties":{"Veeva":{"object":"documents/types/x"}}}`)
	extra["destinationFlowConfigList"] = json.RawMessage(
		`[{"connectorType":"S3","destinationConnectorProperties":{"S3":{"bucketName":"b"}}}]`)

	f, err := m.CreateFlow(ctx, &driver.CreateFlowInput{FlowName: "f1", Extra: extra})
	requireNoError(t, err)

	id := start(t, m, "f1")

	if got := rec.types(); !slices.Equal(got, []string{startReport, endReport}) {
		t.Fatalf("events = %v", got)
	}

	want := map[string]any{
		"flow-name": "f1", "created-by": f.CreatedBy, "flow-arn": f.FlowArn, "source": "VEEVA/p", "destination": "S3",
		"source-object": "documents/types/x", "destination-object": "s3://b", "trigger-type": "ONDEMAND",
		"start-time": "2026-01-02T03:04:05.678Z[UTC]", "end-time": "2026-01-02T03:04:05.678Z[UTC]", "execution-id": id,
		"num-of-records-processed": "0", "num-of-record-failures": "0", "data-processed": "0", "status": "Execution Successful",
	}

	end := rec.events[1]
	if end.source != "aws.appflow" || !slices.Equal(end.resources, []string{f.FlowArn}) {
		t.Fatalf("envelope = %+v", end)
	}

	for k, v := range want {
		if end.detail[k] != v {
			t.Errorf("end detail[%s] = %v, want %v", k, end.detail[k], v)
		}
	}

	if _, ok := rec.events[0].detail["status"]; ok {
		t.Error("start event carries a status")
	}

	for name, value := range map[string]float64{
		"FlowExecutionsStarted": 1, "FlowExecutionsSucceeded": 1, "FlowExecutionTime": 0, "FlowExecutionRecordsProcessed": 0,
	} {
		res, err := cw.GetMetricData(ctx, mondriver.GetMetricInput{
			Namespace: "AWS/AppFlow", MetricName: name, Dimensions: map[string]string{"FlowName": "f1"},
			StartTime: clk.Now().Add(-time.Hour), EndTime: clk.Now().Add(time.Hour), Period: 60, Stat: "Sum",
		})
		requireNoError(t, err)

		if len(res.Values) != 1 || res.Values[0] != value {
			t.Errorf("%s = %v, want [%v]", name, res.Values, value)
		}
	}
}

func TestActivatingScheduledFlowReportsNoRun(t *testing.T) {
	m, _, rec := asyncMock(t)

	extra := sourceExtra()
	extra["triggerConfig"] = json.RawMessage(`{"triggerType":"Scheduled"}`)

	_, err := m.CreateFlow(context.Background(), &driver.CreateFlowInput{FlowName: "sch", Extra: extra})
	requireNoError(t, err)

	if id := start(t, m, "sch"); id != "" || len(rec.types()) != 0 {
		t.Fatalf("id = %q, events = %v; want none", id, rec.types())
	}
}

func TestAsyncRunSettlesAndReportsOnce(t *testing.T) {
	ctx := context.Background()
	m, clk, rec := asyncMock(t)
	started := clk.Now()

	start(t, m, "f1")

	if got := records(t, m, "f1")[0]; got.ExecutionStatus != driver.ExecutionStatusInProgress || !got.LastUpdatedAt.Equal(started) {
		t.Fatalf("fresh run = %+v", got)
	}

	requireException(t, m.DeleteFlow(ctx, "f1", false), driver.ExConflict)

	if m.Tick(context.Background(), clk.Now()) {
		t.Fatal("Tick reported an unfinished run")
	}

	clk.Advance(5 * time.Second)

	if !m.Tick(context.Background(), clk.Now()) || m.Tick(context.Background(), clk.Now()) {
		t.Fatal("the end of the run must be reported exactly once")
	}

	f, err := m.DescribeFlow(ctx, "f1")
	requireNoError(t, err)

	if f.LastRun == nil || f.LastRun.Status != driver.ExecutionStatusSuccessful || !f.LastRun.Time.Equal(started) {
		t.Fatalf("last run = %+v", f.LastRun)
	}

	if got := rec.types(); !slices.Equal(got, []string{startReport, endReport}) {
		t.Fatalf("events = %v", got)
	}

	requireNoError(t, m.DeleteFlow(ctx, "f1", false))
}

func TestCancelFlowExecutions(t *testing.T) {
	ctx := context.Background()
	m, clk, rec := asyncMock(t)

	done := start(t, m, "f1")

	clk.Advance(5 * time.Second)

	first, second := start(t, m, "f1"), start(t, m, "f1")

	invalid, err := m.CancelFlowExecutions(ctx, "f1", []string{first, done, "unknown"})
	requireNoError(t, err)

	if !slices.Equal(invalid, []string{done, "unknown"}) {
		t.Fatalf("invalid = %v", invalid)
	}

	statuses := func() []string {
		var out []string
		for _, r := range records(t, m, "f1") {
			out = append(out, r.ExecutionStatus)
		}

		return out
	}

	if got := statuses(); !slices.Equal(got, []string{"InProgress", "CancelStarted", "Successful"}) {
		t.Fatalf("after cancel: %v", got)
	}

	// Canceling again cannot affect a run that is already being canceled.
	invalid, err = m.CancelFlowExecutions(ctx, "f1", []string{first})
	requireNoError(t, err)

	if !slices.Equal(invalid, []string{first}) {
		t.Fatalf("second cancel invalid = %v", invalid)
	}

	// Without ids every active run is canceled.
	invalid, err = m.CancelFlowExecutions(ctx, "f1", nil)
	requireNoError(t, err)

	if len(invalid) != 0 {
		t.Fatalf("cancel all invalid = %v (second run %s)", invalid, second)
	}

	clk.Advance(10 * time.Second)

	if got := statuses(); !slices.Equal(got, []string{"Canceled", "Canceled", "Successful"}) {
		t.Fatalf("settled: %v", got)
	}

	if got := rec.types(); !slices.Equal(got, []string{startReport, endReport, startReport, startReport}) {
		t.Fatalf("events = %v; a canceled run must not report success", got)
	}

	_, err = m.CancelFlowExecutions(ctx, "missing", nil)
	requireException(t, err, driver.ExResourceNotFound)

	_, err = m.CancelFlowExecutions(ctx, "f1", make([]string, 101))
	requireException(t, err, driver.ExValidation)
}

func TestSchemaVersion(t *testing.T) {
	ctx := context.Background()
	m := newMock()

	const (
		mapID   = `{"taskType":"Map","sourceFields":["id"],"destinationField":"id"}`
		mapName = `{"taskType":"Map","sourceFields":["name"],"destinationField":"name"}`
		filter  = `{"taskType":"Filter","sourceFields":["id"]}`
	)

	extra := sourceExtra()
	extra["tasks"] = json.RawMessage("[" + mapID + "," + mapName + "]")

	f, err := m.CreateFlow(ctx, &driver.CreateFlowInput{FlowName: "f1", Extra: extra})
	requireNoError(t, err)

	if f.SchemaVersion != 1 {
		t.Fatalf("initial schemaVersion = %d", f.SchemaVersion)
	}

	for _, step := range []struct {
		name, tasks string
		want        int64
	}{
		{"reordered", "[" + mapName + "," + mapID + "]", 1},
		{"filter added", "[" + mapID + "," + mapName + "," + filter + "]", 1},
		{"mapping removed", "[" + mapID + "]", 2},
		{"data type changed", `[{"taskType":"Map","sourceFields":["id"],"destinationField":"id","taskProperties":{"SOURCE_DATA_TYPE":"int"}}]`, 3},
	} {
		extra["tasks"] = json.RawMessage(step.tasks)

		f, err = m.UpdateFlow(ctx, &driver.UpdateFlowInput{FlowName: "f1", Extra: extra})
		requireNoError(t, err)

		if f.SchemaVersion != step.want {
			t.Errorf("%s: schemaVersion = %d, want %d", step.name, f.SchemaVersion, step.want)
		}
	}
}

func TestSnapshotKeepsUnfinishedRunAndConnectors(t *testing.T) {
	ctx := context.Background()
	src, clk, _ := asyncMock(t)

	start(t, src, "f1")

	arn, err := src.RegisterConnector(ctx, &driver.RegisterConnectorInput{ConnectorLabel: "c1", LambdaArn: connectorLambda})
	requireNoError(t, err)

	raw, err := src.Snapshot(ctx, true)
	requireNoError(t, err)

	dst := appflow.New(config.NewOptions(config.WithClock(clk)))
	rec := &recorder{}
	dst.SetEventPublisher(rec)
	requireNoError(t, dst.Restore(ctx, raw))

	c, err := dst.DescribeConnector(ctx, driver.ConnectorTypeCustom, "c1")
	requireNoError(t, err)

	if c.ConnectorArn != arn || !c.RegisteredAt.Equal(clk.Now()) || c.ProvisioningConfig.Lambda.LambdaArn != connectorLambda {
		t.Fatalf("restored connector = %+v", c)
	}

	if got := records(t, dst, "f1")[0].ExecutionStatus; got != driver.ExecutionStatusInProgress {
		t.Fatalf("restored run = %s", got)
	}

	clk.Advance(time.Minute)
	dst.Tick(context.Background(), clk.Now())

	if got := rec.types(); !slices.Equal(got, []string{endReport}) {
		t.Fatalf("events after restore = %v", got)
	}
}

// TestRestoreOlderSnapshot loads the shape written before schema versions,
// settling runs and connectors existed.
func TestRestoreOlderSnapshot(t *testing.T) {
	m := newMock()
	rec := &recorder{}
	m.SetEventPublisher(rec)

	requireNoError(t, m.Restore(context.Background(), json.RawMessage(`{"flows":{"old":{"FlowName":"old","FlowStatus":"Active",
		"TriggerType":"OnDemand"}},"executions":{"old":[{"ExecutionID":"e1","ExecutionStatus":"Successful",
		"StartedAt":"2026-01-01T00:00:00Z","LastUpdatedAt":"2026-01-01T00:00:01Z"}]}}`)))

	f, err := m.DescribeFlow(context.Background(), "old")
	requireNoError(t, err)

	if f.SchemaVersion != 1 || f.LastRun == nil || f.LastRun.Status != driver.ExecutionStatusSuccessful {
		t.Fatalf("restored flow = %+v", f)
	}

	if got := records(t, m, "old"); len(got) != 1 || got[0].ExecutionID != "e1" || len(rec.types()) != 0 {
		t.Fatalf("records = %+v, events = %v", got, rec.types())
	}
}

func TestConcurrentUse(t *testing.T) {
	ctx := context.Background()
	m, clk, _ := asyncMock(t)
	f, err := m.DescribeFlow(ctx, "f1")
	requireNoError(t, err)

	var (
		wg      sync.WaitGroup
		created sync.Map
	)

	for i := range 8 {
		wg.Add(1)

		go func() {
			defer wg.Done()

			for range 20 {
				_, _, _ = m.StartFlow(ctx, "f1")
				_ = m.TagResource(ctx, f.FlowArn, map[string]string{fmt.Sprint(i): "x"})
				_, _ = m.DescribeFlow(ctx, "f1")
				_, _ = m.CancelFlowExecutions(ctx, "f1", nil)
				m.Tick(context.Background(), clk.Now())
			}

			if _, err := m.CreateFlow(ctx, &driver.CreateFlowInput{FlowName: "same", Extra: sourceExtra()}); err == nil {
				created.Store(i, true)
			}
		}()
	}

	wg.Wait()

	if n := len(records(t, m, "f1")); n != 160 {
		t.Fatalf("runs = %d, want 160", n)
	}

	winners := 0

	created.Range(func(any, any) bool { winners++; return true })

	if winners != 1 {
		t.Fatalf("%d creates of one name succeeded, want 1", winners)
	}
}
