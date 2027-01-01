package monitoring_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	monitoring "google.golang.org/api/monitoring/v3"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/config"
	gcpserver "github.com/stackshy/cloudemu/v2/server/gcp"
)

// policyID extracts the opaque id from an alert policy's canonical name
// (projects/{p}/alertPolicies/{id}).
func policyID(t *testing.T, created map[string]any) string {
	t.Helper()

	name, ok := created["name"].(string)
	if !ok || name == "" {
		t.Fatal("create response missing canonical name")
	}

	return name[strings.LastIndex(name, "/")+1:]
}

// HTTP-level test for the GCP Cloud Monitoring handler. Real
// cloud.google.com/go/monitoring uses gRPC by default; the REST surface here
// covers HTTP-level wire-format validation.
func TestMonitoringAlertPolicyCRUD(t *testing.T) {
	cloudP := cloudemu.NewGCP(config.WithGCPProjects("p1"))
	srv := gcpserver.New(gcpserver.Drivers{Monitoring: cloudP.CloudMonitoring})

	ts := httptest.NewServer(srv)
	t.Cleanup(ts.Close)

	const collURL = "/v3/projects/p1/alertPolicies"

	body := bytes.NewBufferString(`{
		"displayName": "high-cpu",
		"combiner": "OR",
		"enabled": true,
		"conditions": [{"displayName": "c", "conditionMatchedLog": {"filter": "severity>=ERROR"}}]
	}`)

	resp, err := ts.Client().Post(ts.URL+collURL, "application/json", body)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		t.Errorf("create status=%d", resp.StatusCode)
	}

	var got map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&got)

	if got["displayName"] != "high-cpu" {
		t.Errorf("displayName=%v", got["displayName"])
	}

	canonical, ok := got["name"].(string)
	if !ok || canonical == "" {
		t.Fatal("missing canonical name in response")
	}

	// Real Cloud Monitoring addresses a policy by its opaque numeric id, not by
	// displayName. Extract the id assigned on create.
	id := canonical[strings.LastIndex(canonical, "/")+1:]

	// List
	listResp, err := ts.Client().Get(ts.URL + collURL)
	if err != nil {
		t.Fatal(err)
	}
	defer listResp.Body.Close()

	var list struct {
		AlertPolicies []map[string]any `json:"alertPolicies"`
	}

	_ = json.NewDecoder(listResp.Body).Decode(&list)

	if len(list.AlertPolicies) == 0 {
		t.Error("list returned no policies")
	}

	// Get
	getResp, err := ts.Client().Get(ts.URL + collURL + "/" + id)
	if err != nil {
		t.Fatal(err)
	}
	defer getResp.Body.Close()

	if getResp.StatusCode != http.StatusOK {
		t.Errorf("get status=%d", getResp.StatusCode)
	}

	// Delete
	delReq, _ := http.NewRequest(http.MethodDelete, ts.URL+collURL+"/"+id, http.NoBody)

	delResp, err := ts.Client().Do(delReq)
	if err != nil {
		t.Fatal(err)
	}
	defer delResp.Body.Close()

	if delResp.StatusCode != http.StatusOK {
		t.Errorf("delete status=%d", delResp.StatusCode)
	}
}

// TestMonitoringAlertPolicySemantics guards the #321 fix: a policy's
// conditions/combiner/enabled/userLabels must round-trip on Get (not be
// dropped for a hardcoded skeleton), and PATCH must apply.
func TestMonitoringAlertPolicySemantics(t *testing.T) {
	cloudP := cloudemu.NewGCP(config.WithGCPProjects("p1"))
	srv := gcpserver.New(gcpserver.Drivers{Monitoring: cloudP.CloudMonitoring})

	ts := httptest.NewServer(srv)
	t.Cleanup(ts.Close)

	const collURL = "/v3/projects/p1/alertPolicies"

	create := bytes.NewBufferString(`{
		"displayName": "cpu-alert",
		"combiner": "AND",
		"enabled": true,
		"userLabels": {"team": "sre"},
		"conditions": [{"displayName": "cpu>80", "conditionThreshold": {"filter": "metric.type=\"compute.googleapis.com/instance/cpu/utilization\" resource.type=\"gce_instance\"", "comparison": "COMPARISON_GT", "duration": "60s"}}]
	}`)

	resp, err := ts.Client().Post(ts.URL+collURL, "application/json", create)
	if err != nil {
		t.Fatal(err)
	}

	var created map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&created)
	resp.Body.Close()

	id := policyID(t, created)

	// Get must reflect what was created.
	getResp, err := ts.Client().Get(ts.URL + collURL + "/" + id)
	if err != nil {
		t.Fatal(err)
	}
	defer getResp.Body.Close()

	var got map[string]any
	_ = json.NewDecoder(getResp.Body).Decode(&got)

	if got["combiner"] != "AND" {
		t.Errorf("combiner=%v want AND (dropped on read)", got["combiner"])
	}

	if got["enabled"] != true {
		t.Errorf("enabled=%v want true", got["enabled"])
	}

	if ul, _ := got["userLabels"].(map[string]any); ul["team"] != "sre" {
		t.Errorf("userLabels=%v want team=sre", got["userLabels"])
	}

	if conds, _ := got["conditions"].([]any); len(conds) != 1 {
		t.Errorf("conditions=%v want 1", got["conditions"])
	}

	// PATCH updates the combiner but omits enabled. A partial patch must not
	// silently disable the policy (regression guard for the omitted-field bug).
	patch := bytes.NewBufferString(`{"combiner": "OR"}`)
	patchReq, _ := http.NewRequest(http.MethodPatch, ts.URL+collURL+"/"+id+"?updateMask=combiner", patch)
	patchReq.Header.Set("Content-Type", "application/json")

	patchResp, err := ts.Client().Do(patchReq)
	if err != nil {
		t.Fatal(err)
	}
	defer patchResp.Body.Close()

	var patched map[string]any
	_ = json.NewDecoder(patchResp.Body).Decode(&patched)

	if patched["combiner"] != "OR" {
		t.Errorf("after PATCH combiner=%v want OR", patched["combiner"])
	}

	if patched["enabled"] != true {
		t.Errorf("after PATCH omitting enabled, enabled=%v want true (must not silently disable)", patched["enabled"])
	}
}

// TestMonitoringNonThresholdCondition guards that a non-threshold condition
// (conditionAbsent) round-trips instead of being dropped.
func TestMonitoringNonThresholdCondition(t *testing.T) {
	cloudP := cloudemu.NewGCP(config.WithGCPProjects("p1"))
	srv := gcpserver.New(gcpserver.Drivers{Monitoring: cloudP.CloudMonitoring})

	ts := httptest.NewServer(srv)
	t.Cleanup(ts.Close)

	const collURL = "/v3/projects/p1/alertPolicies"

	create := bytes.NewBufferString(`{
		"displayName": "absent-alert",
		"combiner": "OR",
		"conditions": [{"displayName": "no data", "conditionAbsent": {"duration": "300s", "filter": "metric.type=\"custom.googleapis.com/x\" resource.type=\"global\""}}]
	}`)

	resp, err := ts.Client().Post(ts.URL+collURL, "application/json", create)
	if err != nil {
		t.Fatal(err)
	}

	var created map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&created)
	resp.Body.Close()

	getResp, err := ts.Client().Get(ts.URL + collURL + "/" + policyID(t, created))
	if err != nil {
		t.Fatal(err)
	}
	defer getResp.Body.Close()

	var got map[string]any
	_ = json.NewDecoder(getResp.Body).Decode(&got)

	conds, _ := got["conditions"].([]any)
	if len(conds) != 1 {
		t.Fatalf("conditions=%v want 1", got["conditions"])
	}

	c0, _ := conds[0].(map[string]any)
	if _, ok := c0["conditionAbsent"]; !ok {
		t.Errorf("conditionAbsent dropped on round-trip: %+v", c0)
	}
}

// TestMonitoringErrorMessagesOmitCodePrefix guards writeErr (server/gcp/monitoring)
// against baking cloudemu's internal cerrors code name (e.g. "NotFound: ...")
// into the wire error message an SDK caller sees. Real Cloud Monitoring never
// prefixes its error messages with an internal error-taxonomy name.
func TestMonitoringErrorMessagesOmitCodePrefix(t *testing.T) {
	cloudP := cloudemu.NewGCP(config.WithGCPProjects("p1"))
	srv := gcpserver.New(gcpserver.Drivers{Monitoring: cloudP.CloudMonitoring})

	ts := httptest.NewServer(srv)
	t.Cleanup(ts.Close)

	const collURL = "/v3/projects/p1/alertPolicies"

	t.Run("NotFound Get missing policy", func(t *testing.T) {
		resp, err := ts.Client().Get(ts.URL + collURL + "/does-not-exist")
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()

		if resp.StatusCode != http.StatusNotFound {
			t.Errorf("status=%d, want 404", resp.StatusCode)
		}

		assertMonitoringErrorHasNoCodePrefix(t, resp.Body)
	})

	t.Run("NotFound Delete missing policy", func(t *testing.T) {
		delReq, _ := http.NewRequest(http.MethodDelete, ts.URL+collURL+"/does-not-exist", http.NoBody)

		resp, err := ts.Client().Do(delReq)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()

		if resp.StatusCode != http.StatusNotFound {
			t.Errorf("status=%d, want 404", resp.StatusCode)
		}

		assertMonitoringErrorHasNoCodePrefix(t, resp.Body)
	})
}

// assertMonitoringErrorHasNoCodePrefix decodes a Cloud Monitoring error
// envelope and fails if its message contains one of cloudemu's internal
// canonical error-code names followed by a colon, the shape err.Error()
// produces for a *cerrors.Error, as opposed to cerrors.Message(err).
func assertMonitoringErrorHasNoCodePrefix(t *testing.T, body io.Reader) {
	t.Helper()

	var out struct {
		Error struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.NewDecoder(body).Decode(&out); err != nil {
		t.Fatalf("decode error envelope: %v", err)
	}

	for _, prefix := range []string{"NotFound:", "AlreadyExists:", "InvalidArgument:", "FailedPrecondition:", "Internal:"} {
		if strings.Contains(out.Error.Message, prefix) {
			t.Errorf("wire error message %q leaks internal code prefix %q", out.Error.Message, prefix)
		}
	}
}

// TestDurationsAreProtoJSON checks that Duration fields take decimal seconds
// with an "s" suffix only, and that alert conditions refuse a negative one.
func TestDurationsAreProtoJSON(t *testing.T) {
	clk := config.NewFakeClock(time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC))
	svc := newScopedClient(t, config.WithClock(clk))
	now := clk.Now()

	for _, at := range []time.Time{now.Add(-90 * time.Second), now.Add(-30 * time.Second)} {
		if err := write(svc, intSeries(at, 1, "a")); err != nil {
			t.Fatal(err)
		}
	}

	policy := func(edit func(*monitoring.AlertPolicy)) func() error {
		return func() error {
			p := &monitoring.AlertPolicy{
				DisplayName: "p", Combiner: "OR", Conditions: []*monitoring.Condition{testCondition()},
				AlertStrategy: &monitoring.AlertStrategy{},
			}
			edit(p)
			got, err := svc.Projects.AlertPolicies.Create(parent, p).Do()
			if err != nil {
				return err
			}

			return keeps(p, got)
		}
	}
	threshold := func(d string) func() error {
		return policy(func(p *monitoring.AlertPolicy) { p.Conditions[0].ConditionThreshold.Duration = d })
	}
	alignment := func(d string) func() error {
		return policy(func(p *monitoring.AlertPolicy) {
			p.Conditions[0].ConditionThreshold.Aggregations = []*monitoring.Aggregation{{AlignmentPeriod: d}}
		})
	}
	promQL := func(d, interval string) func() error {
		return policy(func(p *monitoring.AlertPolicy) {
			p.Conditions = []*monitoring.Condition{{
				DisplayName: "c",
				ConditionPrometheusQueryLanguage: &monitoring.PrometheusQueryLanguageCondition{
					Query: "up == 0", Duration: d, EvaluationInterval: interval,
				},
			}}
		})
	}
	autoClose := func(d string) func() error {
		return policy(func(p *monitoring.AlertPolicy) { p.AlertStrategy.AutoClose = d })
	}
	renotify := func(d string) func() error {
		return policy(func(p *monitoring.AlertPolicy) {
			p.AlertStrategy.NotificationChannelStrategy = []*monitoring.NotificationChannelStrategy{{RenotifyInterval: d}}
		})
	}
	rateLimit := func(d string) func() error {
		return policy(func(p *monitoring.AlertPolicy) {
			p.AlertStrategy.NotificationRateLimit = &monitoring.NotificationRateLimit{Period: d}
		})
	}
	forecast := func(d string) func() error {
		return policy(func(p *monitoring.AlertPolicy) {
			p.Conditions[0].ConditionThreshold.ForecastOptions = &monitoring.ForecastOptions{ForecastHorizon: d}
		})
	}
	uptime := func(d string) func() error {
		return func() error {
			got, err := svc.Projects.UptimeCheckConfigs.Create(parent, &monitoring.UptimeCheckConfig{
				DisplayName: "u", Timeout: d, HttpCheck: &monitoring.HttpCheck{},
				MonitoredResource: &monitoring.MonitoredResource{Type: "uptime_url"},
			}).Do()
			if err != nil {
				return err
			}

			return keeps(&monitoring.UptimeCheckConfig{Timeout: d}, got)
		}
	}
	align := func(d string) func() error {
		return func() error {
			out, err := svc.Projects.TimeSeries.List(parent).Filter(`metric.type="` + custom + `"`).
				IntervalStartTime(rfc(now.Add(-2 * time.Minute))).IntervalEndTime(rfc(now)).
				AggregationAlignmentPeriod(d).AggregationPerSeriesAligner("ALIGN_MEAN").Do()
			if err != nil {
				return err
			}

			var ends []string

			for _, series := range out.TimeSeries {
				for _, p := range series.Points {
					ends = append(ends, p.Interval.EndTime)
				}
			}

			if want := []string{rfc(now), rfc(now.Add(-time.Minute))}; !slices.Equal(ends, want) {
				return fmt.Errorf("points end at %v, want %v", ends, want)
			}

			return nil
		}
	}

	if _, err := svc.Services.Create(parent, &monitoring.MService{Custom: &monitoring.Custom{}}).ServiceId("s").Do(); err != nil {
		t.Fatal(err)
	}

	objective := func(sent *monitoring.ServiceLevelObjective) error {
		got, err := svc.Services.ServiceLevelObjectives.Create(parent+"/services/s", sent).Do()
		if err != nil {
			return err
		}

		return keeps(sent, got)
	}
	rolling := func(d string) func() error {
		return func() error {
			return objective(&monitoring.ServiceLevelObjective{
				Goal: 0.9, RollingPeriod: d,
				ServiceLevelIndicator: &monitoring.ServiceLevelIndicator{BasicSli: &monitoring.BasicSli{}},
			})
		}
	}
	windowPeriod := func(d string) func() error {
		return func() error {
			return objective(&monitoring.ServiceLevelObjective{
				Goal: 0.9, RollingPeriod: "86400s",
				ServiceLevelIndicator: &monitoring.ServiceLevelIndicator{
					WindowsBased: &monitoring.WindowsBasedSli{WindowPeriod: d},
				},
			})
		}
	}

	refused := []struct {
		name, contains string
		call           func() error
	}{
		{"threshold 1m", `duration had an invalid value: "1m"`, threshold("1m")},
		{"threshold without suffix", `duration had an invalid value: "60"`, threshold("60")},
		{"threshold negative", "duration", threshold("-60s")},
		{"alert alignment 1m", `alignment_period had an invalid value: "1m"`, alignment("1m")},
		{"promql 1m", `duration had an invalid value: "1m"`, promQL("1m", "")},
		{"promql negative", "duration", promQL("-60s", "")},
		{"promql interval 1m", `evaluation_interval had an invalid value: "1m"`, promQL("60s", "1m")},
		{"promql interval negative", "evaluation_interval had an invalid value: must not be negative", promQL("60s", "-5s")},
		{"auto close 1h", `auto_close had an invalid value: "1h"`, autoClose("1h")},
		{"auto close negative", "auto_close had an invalid value: must not be negative", autoClose("-5s")},
		{"renotify negative", "renotify_interval had an invalid value: must not be negative", renotify("-5s")},
		{"rate limit negative", "notification_rate_limit.period had an invalid value: must not be negative", rateLimit("-5s")},
		{"forecast negative", "forecast_horizon had an invalid value: must not be negative", forecast("-5s")},
		{"window period negative", "window_period had an invalid value: must not be negative", windowPeriod("-5s")},
		{"uptime 1m", `timeout had an invalid value: "1m"`, uptime("1m")},
		{"rolling 24h", `rolling_period had an invalid value: "24h"`, rolling("24h")},
		{"list alignment 1m", `"1m"`, align("1m")},
	}

	for _, tc := range refused {
		t.Run(tc.name, func(t *testing.T) { wantCode(t, tc.call(), http.StatusBadRequest, tc.contains) })
	}

	for name, call := range map[string]func() error{
		"threshold 0s": threshold("0s"), "threshold 120s": threshold("120s"), "threshold +60s": threshold("+60s"),
		"alert alignment": alignment("60s"),
		"promql":          promQL("60s", "30s"), "promql defaults": promQL("", ""), "auto close": autoClose("1800s"),
		"uptime": uptime("10.500s"), "uptime +10.500s": uptime("+10.500s"),
		"rolling": rolling("86400s"), "list alignment": align("60s"), "list alignment +60s": align("+60s"),
	} {
		if err := call(); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// keeps reports an error when got lacks or changes a value that sent has.
func keeps(sent, got any) error {
	var want, have any

	for v, out := range map[any]*any{sent: &want, got: &have} {
		b, err := json.Marshal(v)
		if err != nil {
			return err
		}

		if err := json.Unmarshal(b, out); err != nil {
			return err
		}
	}

	if !contains(have, want) {
		return fmt.Errorf("got %v, want it to keep %v", have, want)
	}

	return nil
}

func contains(have, want any) bool {
	switch w := want.(type) {
	case map[string]any:
		h, ok := have.(map[string]any)
		for k, v := range w {
			ok = ok && contains(h[k], v)
		}

		return ok
	case []any:
		h, ok := have.([]any)
		ok = ok && len(h) == len(w)

		for i := 0; ok && i < len(w); i++ {
			ok = contains(h[i], w[i])
		}

		return ok
	default:
		return reflect.DeepEqual(have, want)
	}
}
