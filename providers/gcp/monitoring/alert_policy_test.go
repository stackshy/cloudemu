package monitoring

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/monitoring/metricstore"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
	"github.com/stackshy/cloudemu/v2/services/monitoring/driver"
)

// policyTest drives one alert policy with a Pub/Sub channel.
type policyTest struct {
	m    *Mock
	clk  *config.FakeClock
	pub  *fakePublisher
	name string
	read int
}

// newPolicyTest creates a policy with the conditions. Each condition is the
// body of a conditionThreshold, or of a conditionAbsent when absent says so.
func newPolicyTest(t *testing.T, combiner string, extra map[string]any, conditions ...map[string]any) *policyTest {
	t.Helper()

	m, clk := newTestMock()
	pt := &policyTest{m: m, clk: clk, pub: &fakePublisher{}}
	m.SetPubSubPublisher(pt.pub)

	ch, err := m.GCPCreate(context.Background(), driver.GCPNotificationChannels, "projects/"+testProject, "", map[string]any{
		"type": "pubsub", "labels": map[string]any{"topic": "projects/" + testProject + "/topics/alerts"},
	})
	require.NoError(t, err)

	conds := make([]any, len(conditions))

	for i, c := range conditions {
		kind := condThreshold
		if _, ok := c["comparison"]; !ok {
			kind = condAbsent
		}

		conds[i] = map[string]any{"displayName": "condition " + string(rune('A'+i)), kind: c}
	}

	doc := map[string]any{
		"displayName": "the policy", "combiner": combiner, "conditions": conds, "notificationChannels": []any{ch["name"]},
	}
	for k, v := range extra {
		doc[k] = v
	}

	p, err := m.GCPCreate(context.Background(), driver.GCPAlertPolicies, "projects/"+testProject, "", doc)
	require.NoError(t, err)

	pt.name = str(p, fieldName)

	return pt
}

// over is a threshold condition on testMetric that is met above 10.
func over(duration string, extra map[string]any) map[string]any {
	c := map[string]any{"filter": testFilter, "comparison": "COMPARISON_GT", "thresholdValue": 10.0, "duration": duration}
	for k, v := range extra {
		c[k] = v
	}

	return c
}

func aligned(period, aligner, reducer string, groupBy ...any) map[string]any {
	return map[string]any{"aggregations": []any{map[string]any{
		"alignmentPeriod": period, "perSeriesAligner": aligner, "crossSeriesReducer": reducer, "groupByFields": groupBy,
	}}}
}

// messages returns what the channel got since the last call.
func (pt *policyTest) messages(t *testing.T) []incidentBody {
	t.Helper()

	pt.pub.mu.Lock()
	defer pt.pub.mu.Unlock()

	var out []incidentBody

	for _, data := range pt.pub.datas[pt.read:] {
		var env incidentEnvelope
		require.NoError(t, json.Unmarshal(data, &env))

		out = append(out, env.Incident)
	}

	pt.read = len(pt.pub.datas)

	return out
}

func (pt *policyTest) states(t *testing.T) []string {
	t.Helper()

	var out []string
	for _, i := range pt.messages(t) {
		out = append(out, i.State)
	}

	return out
}

// write writes a value now for a host, after the clock moved on.
func (pt *policyTest) write(t *testing.T, after time.Duration, v float64, host string) {
	t.Helper()
	pt.clk.Advance(after)
	writePoint(t, pt.m, pt.clk, v, host)
}

func (pt *policyTest) tick(after time.Duration) {
	pt.clk.Advance(after)
	pt.m.Tick(context.Background(), pt.clk.Now())
}

// A threshold condition opens one incident per time series on the write that
// crosses it, and closes the same incident on the write that goes back.
func TestAlertPolicyOpensAndClosesIncidents(t *testing.T) {
	pt := newPolicyTest(t, "OR", nil, over("0s", nil))
	opened := pt.clk.Now().Add(time.Minute)

	pt.write(t, 0, 10, "a")
	assert.Empty(t, pt.messages(t), "10 is not over 10")
	assert.Equal(t, "OK", policyState(t, pt.m, lastSegment(pt.name)))

	pt.write(t, time.Minute, 11, "a")

	got := pt.messages(t)
	require.Len(t, got, 1)
	assert.Equal(t, "open", got[0].State)
	assert.Equal(t, "the policy", got[0].PolicyName)
	assert.Equal(t, "condition A", got[0].ConditionName)
	assert.Equal(t, opened.Unix(), got[0].StartedAt)
	assert.Nil(t, got[0].EndedAt)
	assert.Equal(t, "ALARM", policyState(t, pt.m, lastSegment(pt.name)))

	pt.write(t, time.Minute, 50, "a")
	assert.Empty(t, pt.messages(t), "the incident is already open")

	pt.write(t, 0, 99, "b")

	other := pt.messages(t)
	require.Len(t, other, 1)
	assert.NotEqual(t, got[0].IncidentID, other[0].IncidentID)

	pt.write(t, time.Minute, 1, "a")

	closed := pt.messages(t)
	require.Len(t, closed, 1)
	assert.Equal(t, "closed", closed[0].State)
	assert.Equal(t, got[0].IncidentID, closed[0].IncidentID)
	assert.Equal(t, got[0].StartedAt, closed[0].StartedAt)
	require.NotNil(t, closed[0].EndedAt)
	assert.Equal(t, pt.clk.Now().Unix(), *closed[0].EndedAt)
	assert.Equal(t, "ALARM", policyState(t, pt.m, lastSegment(pt.name)), "series b is still over")
}

// Only the series the filter selects count.
func TestAlertPolicyFilter(t *testing.T) {
	pt := newPolicyTest(t, "OR", nil, over("0s", map[string]any{"filter": testFilter + ` AND metric.labels.host=starts_with("web")`}))

	pt.write(t, 0, 99, "db-1")
	assert.Empty(t, pt.messages(t))

	pt.write(t, 0, 99, "web-1")
	assert.Equal(t, []string{"open"}, pt.states(t))

	// A metric type that is not named in full is evaluated too.
	pt = newPolicyTest(t, "OR", nil, over("0s", map[string]any{
		"filter": `metric.type=starts_with("custom.googleapis.com/app") AND resource.type="global"`,
	}))
	pt.write(t, 0, 99, "a")
	assert.Equal(t, []string{"open"}, pt.states(t))
}

// COMPARISON_LT is met below the threshold.
func TestAlertPolicyLessThan(t *testing.T) {
	pt := newPolicyTest(t, "OR", nil, over("0s", map[string]any{"comparison": "COMPARISON_LT"}))

	pt.write(t, 0, 10, "a")
	assert.Empty(t, pt.messages(t))
	pt.write(t, time.Minute, 9, "a")
	assert.Equal(t, []string{"open"}, pt.states(t))
}

// A condition with a duration is met once the series violated it for that long
// without a break, with and without an aligner.
func TestAlertPolicyDuration(t *testing.T) {
	for name, tc := range map[string]struct {
		extra  map[string]any
		openAt int
	}{
		// The value is over from minute 5 on.
		"raw":                        {nil, 8},
		"aligned":                    {aligned("60s", "ALIGN_MEAN", ""), 8},
		"windows skip the start":     {aligned("120s", "ALIGN_MIN", ""), 9},
		"window longer than the run": {aligned("300s", "ALIGN_MIN", ""), 12},
	} {
		t.Run(name, func(t *testing.T) {
			pt := newPolicyTest(t, "OR", nil, over("180s", tc.extra))

			for minute, v := range []float64{20, 20, 20, 1, 1, 20, 20, 20, 20, 20, 20, 20, 20} {
				pt.write(t, time.Minute, v, "a")

				if minute == tc.openAt {
					assert.Equal(t, []string{"open"}, pt.states(t))
				} else {
					assert.Empty(t, pt.messages(t), "in minute %d", minute)
				}
			}
		})
	}
}

// An aligner and a reducer are applied before the comparison: no single host is
// over the threshold, but their sum is.
func TestAlertPolicyAggregation(t *testing.T) {
	pt := newPolicyTest(t, "OR", nil, over("0s", aligned("60s", "ALIGN_MEAN", "REDUCE_SUM", "resource.labels.project_id")))

	pt.write(t, 0, 6, "a")
	assert.Empty(t, pt.messages(t))
	pt.write(t, 0, 6, "b")
	assert.Equal(t, []string{"open"}, pt.states(t))
	pt.write(t, 30*time.Second, 0, "b")
	assert.Equal(t, []string{"closed"}, pt.states(t))
}

// The metrics the emulator sends itself drive a policy.
func TestAlertPolicyOnServiceMetric(t *testing.T) {
	pt := newPolicyTest(t, "OR", nil, over("0s", map[string]any{
		"filter": `metric.type="storage.googleapis.com/api/request_count" AND resource.type="gcs_bucket"`,
	}))

	for i := range 11 {
		require.NoError(t, pt.m.AutoMetrics().PutMetricData(context.Background(), []driver.MetricDatum{{
			Namespace: "storage.googleapis.com", MetricName: "api/request_count", Value: 1,
			Dimensions: map[string]string{"bucket_name": "b"},
		}}))

		if i < 10 {
			assert.Empty(t, pt.messages(t), "after %d requests", i+1)
		}
	}

	assert.Equal(t, []string{"open"}, pt.states(t))
}

// AND needs every condition, AND_WITH_MATCHING_RESOURCE on the same resource.
func TestAlertPolicyCombiner(t *testing.T) {
	filter := func(name string) map[string]any {
		return map[string]any{"filter": `metric.type="custom.googleapis.com/` + name + `" AND resource.type="generic_node"`}
	}

	write := func(pt *policyTest, name, node string, v float64) {
		pt.clk.Advance(time.Minute)
		require.NoError(t, pt.m.GCPWriteTimeSeries(context.Background(), testProject, []driver.GCPTimeSeries{{
			MetricType: "custom.googleapis.com/" + name, ResourceType: "generic_node", ResourceLabels: map[string]string{"node_id": node},
			Points: []driver.GCPPoint{{EndTime: pt.clk.Now(), Value: driver.GCPValue{Double: &v}}},
		}}))
	}

	pt := newPolicyTest(t, "AND", nil, over("0s", filter("cpu")), over("0s", filter("mem")))
	write(pt, "cpu", "n1", 99)
	assert.Empty(t, pt.messages(t))
	write(pt, "mem", "n2", 99)
	assert.Equal(t, []string{"open", "open"}, pt.states(t))
	write(pt, "mem", "n2", 1)
	assert.Equal(t, []string{"closed", "closed"}, pt.states(t))

	pt = newPolicyTest(t, combineSameResource, nil, over("0s", filter("cpu")), over("0s", filter("mem")))
	write(pt, "cpu", "n1", 99)
	write(pt, "mem", "n2", 99)
	assert.Empty(t, pt.messages(t))
	write(pt, "mem", "n1", 99)
	assert.Equal(t, []string{"open", "open"}, pt.states(t))
}

// A trigger asks for a number or a share of the series.
func TestAlertPolicyTrigger(t *testing.T) {
	for name, trigger := range map[string]map[string]any{"count": {"count": 2.0}, "percent": {"percent": 50.0}} {
		t.Run(name, func(t *testing.T) {
			pt := newPolicyTest(t, "OR", nil, over("0s", map[string]any{"trigger": trigger}))

			for _, host := range []string{"a", "b", "c"} {
				pt.write(t, 0, 1, host)
			}

			pt.write(t, time.Minute, 99, "a")
			assert.Empty(t, pt.messages(t))
			pt.write(t, 0, 99, "b")
			assert.Equal(t, []string{"open", "open"}, pt.states(t))
		})
	}
}

// When data stops, an open incident stays until autoClose, or as
// evaluationMissingData says.
func TestAlertPolicyMissingData(t *testing.T) {
	missing := func(v string) map[string]any { return map[string]any{"evaluationMissingData": v} }
	autoClose := map[string]any{"alertStrategy": map[string]any{"autoClose": "1800s"}}

	pt := newPolicyTest(t, "OR", autoClose, over("0s", nil))
	pt.write(t, 0, 99, "a")
	assert.Equal(t, []string{"open"}, pt.states(t))
	pt.tick(29 * time.Minute)
	assert.Empty(t, pt.messages(t))
	pt.tick(time.Minute)
	assert.Equal(t, []string{"closed"}, pt.states(t))

	pt = newPolicyTest(t, "OR", nil, over("60s", missing(missingInactive)))
	pt.write(t, 0, 99, "a")
	pt.write(t, time.Minute, 99, "a")
	assert.Equal(t, []string{"open"}, pt.states(t))
	pt.tick(11 * time.Minute)
	assert.Equal(t, []string{"closed"}, pt.states(t))

	pt = newPolicyTest(t, "OR", nil, over("60s", missing(missingActive)))
	pt.write(t, 0, 1, "a")
	assert.Empty(t, pt.messages(t))
	pt.tick(11 * time.Minute)
	assert.Equal(t, []string{"open"}, pt.states(t))
}

// An absence condition is met when a series had data and then none for the
// duration.
func TestAlertPolicyAbsence(t *testing.T) {
	pt := newPolicyTest(t, "OR", nil, map[string]any{"filter": testFilter, "duration": "300s"})

	pt.tick(10 * time.Minute)
	assert.Empty(t, pt.messages(t), "a series that never had data is not absent")

	pt.write(t, 0, 1, "a")
	pt.tick(4 * time.Minute)
	assert.Empty(t, pt.messages(t))
	pt.tick(time.Minute)
	assert.Equal(t, []string{"open"}, pt.states(t))
	pt.write(t, time.Minute, 1, "a")
	assert.Equal(t, []string{"closed"}, pt.states(t))
}

// A disabled policy opens nothing, and a snoozed one only after the snooze.
func TestAlertPolicyDisabledAndSnoozed(t *testing.T) {
	ctx := context.Background()

	pt := newPolicyTest(t, "OR", map[string]any{"enabled": false}, over("0s", nil))
	pt.write(t, 0, 99, "a")
	assert.Empty(t, pt.messages(t))

	_, err := pt.m.GCPUpdate(ctx, driver.GCPAlertPolicies, pt.name, map[string]any{"enabled": true}, []string{"enabled"})
	require.NoError(t, err)
	pt.tick(time.Minute)
	assert.Equal(t, []string{"open"}, pt.states(t))

	pt = newPolicyTest(t, "OR", nil, over("0s", nil))
	now := pt.clk.Now()

	_, err = pt.m.GCPCreate(ctx, driver.GCPSnoozes, "projects/"+testProject, "", map[string]any{
		"displayName": "quiet", "criteria": map[string]any{"policies": []any{pt.name}},
		"interval": map[string]any{"startTime": now.Format(timeLayout), "endTime": now.Add(5 * time.Minute).Format(timeLayout)},
	})
	require.NoError(t, err)

	pt.write(t, 0, 99, "a")
	pt.tick(4 * time.Minute)
	assert.Empty(t, pt.messages(t))
	pt.tick(time.Minute)
	assert.Equal(t, []string{"open"}, pt.states(t))
}

// A changed threshold and a deleted policy take effect.
func TestAlertPolicyUpdateAndDelete(t *testing.T) {
	ctx := context.Background()
	pt := newPolicyTest(t, "OR", nil, over("0s", nil))
	pt.write(t, 0, 20, "a")
	assert.Equal(t, []string{"open"}, pt.states(t))

	doc, err := pt.m.GCPGet(ctx, driver.GCPAlertPolicies, pt.name)
	require.NoError(t, err)

	obj(list(doc, "conditions")[0].(map[string]any), condThreshold)["thresholdValue"] = 30.0

	_, err = pt.m.GCPUpdate(ctx, driver.GCPAlertPolicies, pt.name, doc, nil)
	require.NoError(t, err)
	pt.write(t, time.Minute, 20, "a")
	assert.Equal(t, []string{"closed"}, pt.states(t))

	alarms, err := pt.m.DescribeAlarms(ctx, []string{lastSegment(pt.name)})
	require.NoError(t, err)
	require.Len(t, alarms, 1)
	assert.InDelta(t, 30, alarms[0].Threshold, 0)
	assert.Equal(t, "app/requests", alarms[0].MetricName)

	require.NoError(t, pt.m.GCPDelete(ctx, driver.GCPAlertPolicies, pt.name, false))
	pt.write(t, time.Minute, 99, "a")
	assert.Empty(t, pt.messages(t))
	assert.Empty(t, pt.m.metrics.Watchers(map[metricstore.Metric]bool{{Namespace: "custom.googleapis.com", Name: "app/requests"}: true}))
}

// An open incident survives a restore and closes under its own id.
func TestAlertPolicyIncidentSurvivesRestore(t *testing.T) {
	ctx := context.Background()
	pt := newPolicyTest(t, "OR", nil, over("0s", nil))
	pt.write(t, 0, 99, "a")

	opened := pt.messages(t)
	require.Len(t, opened, 1)

	seg, err := snapshottest.Take(ctx, pt.m, snapshot.Options{})
	require.NoError(t, err)

	pt.m = New(config.NewOptions(config.WithClock(pt.clk), config.WithProjectID(testProject)))
	pt.m.SetPubSubPublisher(pt.pub)
	require.NoError(t, pt.m.Restore(ctx, seg))

	pt.write(t, time.Minute, 99, "a")
	assert.Empty(t, pt.messages(t))
	pt.write(t, time.Minute, 1, "a")

	closed := pt.messages(t)
	require.Len(t, closed, 1)
	assert.Equal(t, opened[0].IncidentID, closed[0].IncidentID)
	assert.Equal(t, "closed", closed[0].State)
}

// Legacy alert policies written before stricter filter and duration checks keep
// their evaluation meaning across snapshot restore instead of being dropped.
func TestAlertPolicyLegacySnapshotPreserved(t *testing.T) {
	ctx := context.Background()
	pt := newPolicyTest(t, "AND", nil, over("60s", aligned("60s", "ALIGN_MEAN", "")))

	seg, err := snapshottest.Take(ctx, pt.m, snapshot.Options{})
	require.NoError(t, err)

	legacy := strings.ReplaceAll(string(seg.State), ` AND `, ` and `)
	legacy = strings.ReplaceAll(legacy, `"duration":"60s"`, `"duration":"1m"`)
	legacy = strings.ReplaceAll(legacy, `"alignmentPeriod":"60s"`, `"alignmentPeriod":"1m"`)
	legacy = strings.ReplaceAll(legacy, `"combiner":"AND"`, `"combiner":"AND","alertStrategy":{"autoClose":"1h"}`)
	seg.State = []byte(legacy)

	dst := New(config.NewOptions(config.WithClock(pt.clk), config.WithProjectID(testProject)))
	dst.SetPubSubPublisher(pt.pub)
	require.NoError(t, dst.Restore(ctx, seg))

	alarm, ok := dst.alarms.Get(lastSegment(pt.name))
	require.True(t, ok)

	p := dst.policyOf(alarm)
	require.NotNil(t, p)
	require.Len(t, p.conditions, 1)
	assert.Equal(t, time.Hour, p.autoClose)
	assert.Equal(t, time.Minute, p.conditions[0].duration)
	require.NotNil(t, p.conditions[0].primary)
	assert.Equal(t, time.Minute, p.conditions[0].primary.AlignmentPeriod)

	for _, tc := range []struct {
		in   string
		want time.Duration
	}{
		{"060s", time.Minute},
		{"01s", time.Second},
		{"1.0000000001s", time.Second},
		{"1m", time.Minute},
	} {
		got, err := parseStoredDuration(tc.in)
		require.NoError(t, err, tc.in)
		assert.Equal(t, tc.want, got, tc.in)
	}

	// New values are still checked, in an update and in a create.
	refused := func(err error, contains string) {
		t.Helper()
		require.Error(t, err)
		assert.True(t, cerrors.IsInvalidArgument(err), err)
		assert.Contains(t, err.Error(), contains)
	}
	condition := func(filter, duration string) []any {
		return []any{map[string]any{
			"displayName": "c",
			condThreshold: map[string]any{
				"filter": filter, "comparison": "COMPARISON_GT", "thresholdValue": 1.0, "duration": duration,
			},
		}}
	}

	const (
		upper = `metric.type="custom.googleapis.com/app/requests" AND resource.type="global"`
		lower = `metric.type="custom.googleapis.com/app/requests" and resource.type="global"`
	)

	for _, tc := range []struct{ filter, duration, contains string }{
		{upper, "1m", "duration"},
		{lower, "60s", "parse"},
	} {
		_, err = dst.GCPCreate(ctx, driver.GCPAlertPolicies, "projects/"+testProject, "", map[string]any{
			"displayName": "strict", "combiner": "OR", "conditions": condition(tc.filter, tc.duration),
		})
		refused(err, tc.contains)

		_, err = dst.GCPUpdate(ctx, driver.GCPAlertPolicies, pt.name,
			map[string]any{"conditions": condition(tc.filter, tc.duration)}, []string{"conditions"})
		refused(err, tc.contains)
	}

	_, err = pt.m.GCPUpdate(ctx, driver.GCPAlertPolicies, pt.name,
		map[string]any{"alertStrategy": map[string]any{"autoClose": "2h"}}, []string{"alert_strategy"})
	refused(err, "auto_close")

	// An update checks the whole policy, so the stored old forms have to be
	// sent in the current form with it.
	rename := map[string]any{"displayName": "renamed"}
	_, err = dst.GCPUpdate(ctx, driver.GCPAlertPolicies, pt.name, rename, []string{"display_name"})
	refused(err, "parse")

	rename["conditions"] = condition(upper, "60s")
	_, err = dst.GCPUpdate(ctx, driver.GCPAlertPolicies, pt.name, rename, []string{"display_name", "conditions"})
	refused(err, "auto_close")

	rename["alertStrategy"] = map[string]any{"autoClose": "3600s"}
	got, err := dst.GCPUpdate(ctx, driver.GCPAlertPolicies, pt.name, rename,
		[]string{"display_name", "conditions", "alert_strategy"})
	require.NoError(t, err)
	assert.Equal(t, "renamed", got["displayName"])
}
