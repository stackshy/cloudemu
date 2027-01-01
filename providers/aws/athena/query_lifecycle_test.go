package athena

import (
	"context"
	"testing"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/providers/aws/cloudwatch"
	"github.com/stackshy/cloudemu/v2/services/athena/driver"
	mondriver "github.com/stackshy/cloudemu/v2/services/monitoring/driver"
)

var lifecycleStart = time.Unix(1_700_000_000, 0)

func newSettleMock(t *testing.T) (*Mock, *config.FakeClock) {
	t.Helper()

	clk := config.NewFakeClock(lifecycleStart)

	return New(config.NewOptions(config.WithClock(clk), config.WithAsyncSettle())), clk
}

func startQuery(t *testing.T, m *Mock, q string) string {
	t.Helper()

	id, err := m.StartQueryExecution(context.Background(), driver.StartQueryExecutionInput{
		QueryString:         q,
		ResultConfiguration: &driver.ResultConfiguration{OutputLocation: "s3://out/"},
	})
	requireNoError(t, err, "StartQueryExecution")

	return id
}

func stateOf(t *testing.T, m *Mock, id string) *driver.QueryExecution {
	t.Helper()

	qe, err := m.GetQueryExecution(context.Background(), id)
	requireNoError(t, err, "GetQueryExecution")

	return qe
}

func TestQueryProgressesQueuedRunningSucceeded(t *testing.T) {
	m, clk := newSettleMock(t)
	id := startQuery(t, m, "SELECT 1")

	qe := stateOf(t, m, id)
	if qe.Status.State != driver.QueryStateQueued || !qe.Status.CompletionDateTime.IsZero() {
		t.Fatalf("at submit: state %q completion %v, want QUEUED with no completion", qe.Status.State, qe.Status.CompletionDateTime)
	}

	clk.Advance(settleQuery/queueShare + time.Millisecond)

	if got := stateOf(t, m, id).Status.State; got != driver.QueryStateRunning {
		t.Fatalf("after queue time: state %q, want RUNNING", got)
	}

	clk.Advance(settleQuery)

	qe = stateOf(t, m, id)
	if qe.Status.State != driver.QueryStateSucceeded {
		t.Fatalf("after window: state %q, want SUCCEEDED", qe.Status.State)
	}

	st := qe.Statistics
	if st.TotalExecutionTimeInMillis != settleQuery.Milliseconds() || st.QueryQueueTimeInMillis == 0 || st.EngineExecutionTimeInMillis == 0 {
		t.Fatalf("statistics not filled: %+v", st)
	}

	if want := qe.Status.SubmissionDateTime.Add(settleQuery); !qe.Status.CompletionDateTime.Equal(want) {
		t.Fatalf("completion = %v, want submission+window %v", qe.Status.CompletionDateTime, want)
	}
}

func TestQuerySynchronousByDefault(t *testing.T) {
	m := newMock(t)
	qe := stateOf(t, m, startQuery(t, m, "SELECT 1"))

	if qe.Status.State != driver.QueryStateSucceeded || qe.Statistics.TotalExecutionTimeInMillis != 0 ||
		!qe.Status.CompletionDateTime.Equal(qe.Status.SubmissionDateTime) {
		t.Fatalf("default mode changed: %+v %+v", qe.Status, qe.Statistics)
	}
}

func TestQueryFailureOutcomeSurfacesAfterWindow(t *testing.T) {
	m, clk := newSettleMock(t)
	startQuery(t, m, "CREATE DATABASE d1")
	id := startQuery(t, m, "CREATE DATABASE d1")

	if got := stateOf(t, m, id).Status.State; got != driver.QueryStateQueued {
		t.Fatalf("state %q, want QUEUED", got)
	}

	clk.Advance(settleQuery)

	qe := stateOf(t, m, id)
	if qe.Status.State != driver.QueryStateFailed || qe.Status.StateChangeReason == "" {
		t.Fatalf("got %+v, want FAILED with a reason", qe.Status)
	}
}

func TestStopCancelsActiveQuery(t *testing.T) {
	m, clk := newSettleMock(t)
	ctx := context.Background()

	queued := startQuery(t, m, "SELECT 1")
	requireNoError(t, m.StopQueryExecution(ctx, queued), "stop queued")

	if got := stateOf(t, m, queued); got.Status.State != driver.QueryStateCancelled || got.Status.CompletionDateTime.IsZero() {
		t.Fatalf("queued stop: %+v", got.Status)
	}

	running := startQuery(t, m, "SELECT 1")

	clk.Advance(settleQuery/queueShare + time.Millisecond)
	requireNoError(t, m.StopQueryExecution(ctx, running), "stop running")

	if got := stateOf(t, m, running).Status.State; got != driver.QueryStateCancelled {
		t.Fatalf("running stop: %q", got)
	}

	// Stopping again, or stopping a finished query, changes nothing.
	requireNoError(t, m.StopQueryExecution(ctx, running), "stop cancelled")

	done := startQuery(t, m, "SELECT 1")

	clk.Advance(settleQuery)
	requireNoError(t, m.StopQueryExecution(ctx, done), "stop finished")

	if got := stateOf(t, m, done).Status.State; got != driver.QueryStateSucceeded {
		t.Fatalf("finished stop: %q", got)
	}
}

func TestStopAtWindowBoundary(t *testing.T) {
	m, clk := newSettleMock(t)
	ctx := context.Background()

	justBefore := startQuery(t, m, "SELECT 1")

	clk.Advance(settleQuery - time.Nanosecond)
	requireNoError(t, m.StopQueryExecution(ctx, justBefore), "stop")

	if got := stateOf(t, m, justBefore).Status.State; got != driver.QueryStateCancelled {
		t.Fatalf("1ns before the window: %q, want CANCELLED", got)
	}

	onBoundary := startQuery(t, m, "SELECT 1")

	clk.Advance(settleQuery)
	requireNoError(t, m.StopQueryExecution(ctx, onBoundary), "stop")

	if got := stateOf(t, m, onBoundary).Status.State; got != driver.QueryStateSucceeded {
		t.Fatalf("on the window boundary: %q, want SUCCEEDED", got)
	}
}

func TestGetQueryResultsRequiresFinishedQuery(t *testing.T) {
	m, clk := newSettleMock(t)
	ctx := context.Background()
	id := startQuery(t, m, "SELECT 1")

	_, err := m.GetQueryResults(ctx, id, driver.Pagination{})
	requireException(t, err, driver.ExInvalidRequest)

	clk.Advance(settleQuery)

	res, err := m.GetQueryResults(ctx, id, driver.Pagination{})
	requireNoError(t, err, "results after success")

	if len(res.Rows) != 2 {
		t.Fatalf("SELECT 1 rows = %d, want header + 1", len(res.Rows))
	}

	cancelled := startQuery(t, m, "SELECT 1")
	requireNoError(t, m.StopQueryExecution(ctx, cancelled), "stop")

	_, err = m.GetQueryResults(ctx, cancelled, driver.Pagination{})
	requireException(t, err, driver.ExInvalidRequest)
}

func TestRuntimeStatistics(t *testing.T) {
	m, clk := newSettleMock(t)
	ctx := context.Background()
	id := startQuery(t, m, "SELECT 1")

	early, err := m.GetQueryRuntimeStatistics(ctx, id)
	requireNoError(t, err, "unfinished")

	if early.OutputStage != nil || early.Timeline.TotalExecutionTimeInMillis != 0 {
		t.Fatalf("unfinished query has final stats: %+v", early)
	}

	clk.Advance(settleQuery)

	st, err := m.GetQueryRuntimeStatistics(ctx, id)
	requireNoError(t, err, "finished")

	if st.Timeline.TotalExecutionTimeInMillis != settleQuery.Milliseconds() || st.Rows.OutputRows != 1 ||
		st.OutputStage == nil || st.OutputStage.State != driver.QueryStateSucceeded {
		t.Fatalf("runtime statistics = %+v stage %+v", st, st.OutputStage)
	}

	_, err = m.GetQueryRuntimeStatistics(ctx, "nope")
	requireException(t, err, driver.ExInvalidRequest)
}

// TestTerminalMetricsEmittedOnceWithoutReads pins that the ticker settles a query
// and publishes its metrics exactly once, with the real terminal state, even when
// nothing reads the execution.
func TestTerminalMetricsEmittedOnceWithoutReads(t *testing.T) {
	clk := config.NewFakeClock(lifecycleStart)
	opts := config.NewOptions(config.WithClock(clk), config.WithAsyncSettle())
	m := New(opts)
	cw := cloudwatch.New(opts)
	m.SetMonitoring(cw)

	done := startQuery(t, m, "SELECT 1")
	cancelled := startQuery(t, m, "SELECT 2")

	requireNoError(t, m.StopQueryExecution(context.Background(), cancelled), "stop")

	count := func(state string) int {
		res, err := cw.GetMetricData(context.Background(), mondriver.GetMetricInput{
			Namespace: "AWS/Athena", MetricName: "TotalExecutionTime",
			Dimensions: map[string]string{"QueryState": state, "QueryType": "DML", "WorkGroup": "primary"},
			StartTime:  lifecycleStart.Add(-time.Minute), EndTime: lifecycleStart.Add(time.Hour),
			Period: 3600, Stat: "SampleCount",
		})
		requireNoError(t, err, "GetMetricData")

		n := 0
		for _, v := range res.Values {
			n += int(v)
		}

		return n
	}

	if count("SUCCEEDED") != 0 || count("CANCELLED") != 1 {
		t.Fatalf("before the window: SUCCEEDED=%d CANCELLED=%d", count("SUCCEEDED"), count("CANCELLED"))
	}

	clk.Advance(settleQuery)

	if !m.Tick(context.Background(), clk.Now()) {
		t.Fatal("Tick reported no change")
	}

	m.Tick(context.Background(), clk.Now())

	_ = stateOf(t, m, done)

	if count("SUCCEEDED") != 1 || count("CANCELLED") != 1 {
		t.Fatalf("after tick: SUCCEEDED=%d CANCELLED=%d, want 1 each", count("SUCCEEDED"), count("CANCELLED"))
	}
}

func TestListEnginesAndExecutors(t *testing.T) {
	m := newMock(t)
	ctx := context.Background()

	all, next, err := m.ListEngineVersions(ctx, driver.Pagination{})
	requireNoError(t, err, "ListEngineVersions")

	if len(all) != 2 || next != "" || all[0].SelectedEngineVersion != driver.EngineVersionAuto {
		t.Fatalf("engine versions = %+v next %q", all, next)
	}

	page, next, err := m.ListEngineVersions(ctx, driver.Pagination{MaxResults: 1})
	requireNoError(t, err, "paged")

	if len(page) != 1 || next == "" {
		t.Fatalf("page = %+v next %q", page, next)
	}

	_, _, err = m.ListExecutors(ctx, "sess-1", driver.Pagination{})
	requireException(t, err, driver.ExResourceNotFound)
}

func TestFederatedCatalogSettlesAndCanBeDeletedInProgress(t *testing.T) {
	m, clk := newSettleMock(t)
	ctx := context.Background()
	props := map[string]string{"connection-type": "MYSQL", "connection-properties": "{}"}

	for _, name := range []string{"fed1", "fed2"} {
		dc, err := m.CreateDataCatalog(ctx, driver.CreateDataCatalogInput{Name: name, Type: "FEDERATED", Parameters: props})
		requireNoError(t, err, "create")

		if dc.Status != driver.DataCatalogStatusCreateInProgress {
			t.Fatalf("%s created as %q, want CREATE_IN_PROGRESS", name, dc.Status)
		}
	}

	out, err := m.DeleteDataCatalog(ctx, "fed2", false)
	requireNoError(t, err, "delete in progress")

	if out.Status != driver.DataCatalogStatusDeleteComplete {
		t.Fatalf("delete status %q", out.Status)
	}

	clk.Advance(settleCatalog)

	dc, err := m.GetDataCatalog(ctx, "fed1")
	requireNoError(t, err, "get")

	if dc.Status != driver.DataCatalogStatusCreateComplete {
		t.Fatalf("settled status %q", dc.Status)
	}
}

func TestLambdaCatalogRequiresFunctionARNShape(t *testing.T) {
	m := newMock(t)
	ctx := context.Background()

	_, err := m.CreateDataCatalog(ctx, driver.CreateDataCatalogInput{
		Name: "bad", Type: "LAMBDA", Parameters: map[string]string{"function": "not-an-arn"},
	})
	requireException(t, err, driver.ExInvalidRequest)

	// A well-formed ARN is accepted even when no such function exists: real
	// Athena resolves it when a query runs.
	_, err = m.CreateDataCatalog(ctx, driver.CreateDataCatalogInput{
		Name: "ok", Type: "LAMBDA", Parameters: map[string]string{"function": "arn:aws:lambda:us-east-1:123456789012:function:ghost"},
	})
	requireNoError(t, err, "well-formed ARN")
}

func TestDDLAppliesAtSucceededTransitionNotBefore(t *testing.T) {
	m, clk := newSettleMock(t)
	ctx := context.Background()
	hasDB := func(name string) bool {
		_, err := m.GetDatabase(ctx, driver.DefaultDataCatalog, name)

		return err == nil
	}

	queued := startQuery(t, m, "CREATE DATABASE later")
	if hasDB("later") {
		t.Fatal("database exists while the CREATE DATABASE query is still QUEUED")
	}

	cancelled := startQuery(t, m, "CREATE DATABASE never")
	requireNoError(t, m.StopQueryExecution(ctx, cancelled), "stop")

	clk.Advance(settleQuery)

	if got := stateOf(t, m, queued).Status.State; got != driver.QueryStateSucceeded {
		t.Fatalf("state %q, want SUCCEEDED", got)
	}

	if !hasDB("later") {
		t.Fatal("database missing after the query succeeded")
	}

	if hasDB("never") {
		t.Fatal("a cancelled CREATE DATABASE query created the database")
	}
}
