package apigatewayv2_test

import (
	"strings"
	"testing"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/providers/aws/apigatewayv2"
	"github.com/stackshy/cloudemu/v2/providers/aws/cloudwatch"
	"github.com/stackshy/cloudemu/v2/providers/aws/cloudwatchlogs"
	"github.com/stackshy/cloudemu/v2/services/apigatewayv2/driver"
	logdriver "github.com/stackshy/cloudemu/v2/services/logging/driver"
	mondriver "github.com/stackshy/cloudemu/v2/services/monitoring/driver"
)

const logGroupARN = "arn:aws:logs:us-east-1:000000000000:log-group:/apigw/test"

// obsEnv is an HTTP API wired to real CloudWatch and CloudWatch Logs mocks.
type obsEnv struct {
	*dpEnv
	mon  *cloudwatch.Mock
	logs *cloudwatchlogs.Mock
	opts *config.Options
}

func newObs(t *testing.T, detailed bool) *obsEnv {
	t.Helper()

	opts := config.NewOptions(
		config.WithClock(config.NewFakeClock(time.Unix(1700000000, 0))),
		config.WithRegion("us-east-1"), config.WithAccountID("000000000000"),
	)
	m := apigatewayv2.New(opts)
	mon, logs := cloudwatch.New(opts), cloudwatchlogs.New(opts)
	m.SetMonitoring(mon)
	m.SetLogSink(logs)

	fl := &fakeLambda{out: []byte(`{"statusCode":200,"body":"ok"}`)}
	m.SetLambdaInvoker(fl)

	if _, err := logs.CreateLogGroup(ctx(), logdriver.LogGroupConfig{Name: "/apigw/test"}); err != nil {
		t.Fatal(err)
	}

	api, err := m.CreateAPI(ctx(), &driver.CreateAPIInput{Name: "obs", ProtocolType: driver.ProtocolHTTP})
	if err != nil {
		t.Fatal(err)
	}

	ig, err := m.CreateIntegration(ctx(), api.APIID, &driver.CreateIntegrationInput{
		IntegrationType: driver.IntegrationAWSProxy, IntegrationURI: lambdaARN, IntegrationMethod: "POST", PayloadFormatVersion: "2.0",
	})
	if err != nil {
		t.Fatal(err)
	}

	e := &dpEnv{t: t, m: m, api: api, integ: ig, lambda: fl}
	e.route("GET /items/{id}", "", "")

	in := &driver.CreateStageInput{
		StageName: "prod", AutoDeploy: true,
		AccessLogSettings: &driver.AccessLogSettings{
			DestinationARN: logGroupARN, Format: "$context.requestId $context.httpMethod $context.routeKey $context.status $context.stage",
		},
	}
	if detailed {
		in.DefaultRouteSettings = &driver.RouteSettings{DetailedMetricsEnabled: true}
	}

	if _, err := m.CreateStage(ctx(), api.APIID, in); err != nil {
		t.Fatal(err)
	}

	return &obsEnv{dpEnv: e, mon: mon, logs: logs, opts: opts}
}

func (o *obsEnv) sum(metric string, dims map[string]string) float64 {
	o.t.Helper()

	now := o.opts.Clock.Now()

	res, err := o.mon.GetMetricData(ctx(), mondriver.GetMetricInput{
		Namespace: "AWS/ApiGateway", MetricName: metric, Dimensions: dims,
		StartTime: now.Add(-time.Hour), EndTime: now.Add(time.Hour), Period: 3600, Stat: "Sum",
	})
	if err != nil {
		o.t.Fatalf("GetMetricData %s: %v", metric, err)
	}

	total := 0.0
	for _, v := range res.Values {
		total += v
	}

	return total
}

func TestDataPlaneMetrics(t *testing.T) {
	o := newObs(t, true)
	id := o.api.APIID

	o.do("GET", "/prod/items/1", nil)
	o.do("GET", "/prod/items/2", nil)
	o.do("POST", "/prod/items/2", nil) // no route: 404
	o.lambda.fnError = "Unhandled"
	o.do("GET", "/prod/items/3", nil) // function error: 500

	byStage := map[string]string{"ApiId": id, "Stage": "prod"}
	want := map[string]float64{"Count": 4, "4xx": 1, "5xx": 1}

	for metric, v := range want {
		if got := o.sum(metric, byStage); got != v {
			t.Errorf("%s = %v, want %v", metric, got, v)
		}

		if got := o.sum(metric, map[string]string{"ApiId": id}); got != v {
			t.Errorf("%s by ApiId = %v, want %v", metric, got, v)
		}
	}

	if got := o.sum("DataProcessed", byStage); got <= 0 {
		t.Errorf("DataProcessed = %v, want > 0", got)
	}

	// Only the three requests that reached the Lambda integration report its latency.
	res, _ := o.mon.GetMetricData(ctx(), mondriver.GetMetricInput{
		Namespace: "AWS/ApiGateway", MetricName: "IntegrationLatency", Dimensions: byStage,
		StartTime: o.opts.Clock.Now().Add(-time.Hour), EndTime: o.opts.Clock.Now().Add(time.Hour), Period: 3600, Stat: "SampleCount",
	})
	if len(res.Values) != 1 || res.Values[0] != 3 {
		t.Errorf("IntegrationLatency samples = %v, want [3]", res.Values)
	}

	detail := map[string]string{"ApiId": id, "Stage": "prod", "Method": "GET", "Resource": "/items/{id}"}
	if got := o.sum("Count", detail); got != 3 {
		t.Errorf("route-level Count = %v, want 3", got)
	}
}

func TestDataPlaneMetricsWithoutDetailedRouteDimensions(t *testing.T) {
	o := newObs(t, false)
	o.do("GET", "/prod/items/1", nil)

	detail := map[string]string{"ApiId": o.api.APIID, "Stage": "prod", "Method": "GET", "Resource": "/items/{id}"}
	if got := o.sum("Count", detail); got != 0 {
		t.Fatalf("route-level Count = %v with detailed metrics off, want 0", got)
	}

	if got := o.sum("Count", map[string]string{"ApiId": o.api.APIID, "Stage": "prod"}); got != 1 {
		t.Fatalf("stage Count = %v, want 1", got)
	}
}

func TestDataPlaneAccessLog(t *testing.T) {
	o := newObs(t, false)
	o.do("GET", "/prod/items/1", nil)
	o.do("DELETE", "/prod/items/1", nil)

	evs, err := o.logs.FilterLogEvents(ctx(), &logdriver.FilterLogEventsInput{LogGroup: "/apigw/test"})
	if err != nil || len(evs) != 2 {
		t.Fatalf("log events = %v %v", len(evs), err)
	}

	got := map[string]bool{}

	for _, ev := range evs {
		f := strings.Fields(ev.Message)
		if len(f) < 5 || len(f[0]) != 36 {
			t.Fatalf("access log line %q does not have the formatted shape", ev.Message)
		}

		got[strings.Join(f[1:], " ")] = true
	}

	if !got["GET GET /items/{id} 200 prod"] || !got["DELETE - 404 prod"] {
		t.Fatalf("access log lines = %v", got)
	}
}

func TestAccessLogSettingsValidation(t *testing.T) {
	o := newObs(t, false)
	create := func(name string, a *driver.AccessLogSettings) error {
		_, err := o.m.CreateStage(ctx(), o.api.APIID, &driver.CreateStageInput{StageName: name, AccessLogSettings: a})

		return err
	}

	tests := map[string]*driver.AccessLogSettings{
		"bad arn":       {DestinationARN: "arn:aws:s3:::bucket", Format: "$context.requestId"},
		"no format":     {DestinationARN: logGroupARN, Format: ""},
		"no request id": {DestinationARN: logGroupARN, Format: "$context.status"},
		"missing group": {DestinationARN: "arn:aws:logs:us-east-1:000000000000:log-group:/nope", Format: "$context.requestId"},
	}

	for name, a := range tests {
		if err := create("s"+strings.ReplaceAll(name, " ", ""), a); !cerrors.IsInvalidArgument(err) {
			t.Errorf("%s: err = %v, want InvalidArgument", name, err)
		}
	}

	if err := create("ext", &driver.AccessLogSettings{DestinationARN: logGroupARN, Format: "$context.extendedRequestId"}); err != nil {
		t.Fatalf("extendedRequestId format rejected: %v", err)
	}

	up := &driver.AccessLogSettings{DestinationARN: logGroupARN + ":*", Format: "$context.requestId $context.status"}

	st, err := o.m.UpdateStage(ctx(), o.api.APIID, "ext", &driver.UpdateStageInput{AccessLogSettings: up})
	if err != nil || st.AccessLogSettings.Format != up.Format {
		t.Fatalf("UpdateStage: %v %+v", err, st)
	}

	bad := &driver.AccessLogSettings{DestinationARN: logGroupARN, Format: "none"}
	if _, err := o.m.UpdateStage(ctx(), o.api.APIID, "ext", &driver.UpdateStageInput{AccessLogSettings: bad}); !cerrors.IsInvalidArgument(err) {
		t.Fatalf("UpdateStage bad format = %v", err)
	}
}

func TestCustomDomainDataPlaneStage(t *testing.T) {
	o := newObs(t, false)

	out, err := o.m.InvokeAPI(ctx(), &driver.InvokeInput{
		APIID: o.api.APIID, Method: "GET", Path: "/items/7", Stage: "prod", Host: "api.example.com",
	})
	if err != nil || out.StatusCode != 200 {
		t.Fatalf("InvokeAPI via stage override = %v %+v", err, out)
	}

	if got := o.sum("Count", map[string]string{"ApiId": o.api.APIID, "Stage": "prod"}); got != 1 {
		t.Fatalf("Count = %v, want 1", got)
	}

	out, _ = o.m.InvokeAPI(ctx(), &driver.InvokeInput{APIID: o.api.APIID, Method: "GET", Path: "/items/7", Stage: "gone"})
	if out.StatusCode != 404 {
		t.Fatalf("unknown stage override = %d, want 404", out.StatusCode)
	}
}
