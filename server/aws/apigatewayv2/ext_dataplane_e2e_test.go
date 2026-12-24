package apigatewayv2_test

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/stackshy/cloudemu/v2"
	awsprovider "github.com/stackshy/cloudemu/v2/providers/aws"
	awsserver "github.com/stackshy/cloudemu/v2/server/aws"
	logdriver "github.com/stackshy/cloudemu/v2/services/logging/driver"
	mondriver "github.com/stackshy/cloudemu/v2/services/monitoring/driver"
	serverlessdriver "github.com/stackshy/cloudemu/v2/services/serverless/driver"
)

// newObservedServer is a server whose Lambda function answers 200, backed by
// the provider so a test can read the CloudWatch metrics and logs it produced.
func newObservedServer(t *testing.T) (*httptest.Server, *awsprovider.Provider) {
	t.Helper()

	cloud := cloudemu.NewAWS()

	if _, err := cloud.Lambda.CreateFunction(context.Background(), serverlessdriver.FunctionConfig{
		Name: dpFunction, Runtime: "python3.12", Handler: "index.handler", Memory: 128, Timeout: 3,
	}); err != nil {
		t.Fatal(err)
	}

	cloud.Lambda.RegisterHandler(dpFunction, func(context.Context, []byte) ([]byte, error) {
		return []byte(`{"statusCode":200,"body":"ok"}`), nil
	})

	srv := httptest.NewServer(awsserver.NewFromProvider(cloud))
	t.Cleanup(srv.Close)

	return srv, cloud
}

func hostRequest(t *testing.T, srv *httptest.Server, host, method, path string) (int, string) {
	t.Helper()

	req, err := http.NewRequestWithContext(context.Background(), method, srv.URL+path, nil)
	if err != nil {
		t.Fatal(err)
	}

	req.Host = host

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()

	b, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}

	return resp.StatusCode, string(b)
}

func TestCustomDomainRoutesToTheMappedAPI(t *testing.T) {
	srv, _ := newObservedServer(t)
	apiID := buildRoutedAPI(t, srv.URL)

	mustDo(t, http.MethodPost, srv.URL+"/v2/domainnames",
		`{"domainName":"api.example.com","domainNameConfigurations":[{"certificateArn":"`+extCert+`"}]}`, http.StatusCreated)
	mustDo(t, http.MethodPost, srv.URL+"/v2/domainnames/api.example.com/apimappings",
		`{"apiId":"`+apiID+`","stage":"$default","apiMappingKey":"shop"}`, http.StatusCreated)

	status, body := hostRequest(t, srv, "api.example.com", http.MethodGet, "/shop/items/5")
	if status != http.StatusOK || body != "ok" {
		t.Fatalf("mapped path = %d %q", status, body)
	}

	if status, _ = hostRequest(t, srv, "API.example.com:443", http.MethodGet, "/shop/items/5"); status != http.StatusOK {
		t.Fatalf("case and port insensitive host = %d", status)
	}

	// Unmapped path on a registered domain: API Gateway answers 403, not a bucket error.
	status, body = hostRequest(t, srv, "api.example.com", http.MethodGet, "/other/items/5")
	if status != http.StatusForbidden || body != `{"message":"Forbidden"}` {
		t.Fatalf("unmapped path = %d %q", status, body)
	}

	// A mapped path with no matching route is the API's own 404.
	if status, body = hostRequest(t, srv, "api.example.com", http.MethodGet, "/shop/nope"); status != http.StatusNotFound || body != `{"message":"Not Found"}` {
		t.Fatalf("no route = %d %q", status, body)
	}

	// Deleting the domain releases the host.
	mustDo(t, http.MethodDelete, srv.URL+"/v2/domainnames/api.example.com", "", http.StatusNoContent)

	if status, _ = hostRequest(t, srv, "api.example.com", http.MethodGet, "/shop/items/5"); status == http.StatusOK {
		t.Fatalf("host still served after the domain was deleted")
	}
}

func TestDataPlaneEmitsMetricsAndAccessLogs(t *testing.T) {
	srv, cloud := newObservedServer(t)
	ctx := context.Background()

	if _, err := cloud.CloudWatchLogs.CreateLogGroup(ctx, logdriver.LogGroupConfig{Name: "/apigw/obs"}); err != nil {
		t.Fatal(err)
	}

	apiID := createHTTPAPI(t, srv.URL, `{"name":"obs","protocolType":"HTTP"}`)
	ig := mustDo(t, http.MethodPost, srv.URL+"/v2/apis/"+apiID+"/integrations",
		`{"integrationType":"AWS_PROXY","integrationUri":"`+dpFunctionA+`","payloadFormatVersion":"2.0"}`, http.StatusCreated)
	mustDo(t, http.MethodPost, srv.URL+"/v2/apis/"+apiID+"/routes",
		`{"routeKey":"GET /items/{id}","target":"integrations/`+ig["integrationId"].(string)+`"}`, http.StatusCreated)
	mustDo(t, http.MethodPost, srv.URL+"/v2/apis/"+apiID+"/stages", `{"stageName":"prod","autoDeploy":true,`+
		`"defaultRouteSettings":{"detailedMetricsEnabled":true},"accessLogSettings":{"destinationArn":`+
		`"arn:aws:logs:us-east-1:000000000000:log-group:/apigw/obs","format":"$context.requestId $context.routeKey $context.status"}}`,
		http.StatusCreated)

	host := apiID + ".execute-api.us-east-1.amazonaws.com"

	hostRequest(t, srv, host, http.MethodGet, "/prod/items/1")
	hostRequest(t, srv, host, http.MethodGet, "/prod/items/2")
	hostRequest(t, srv, host, http.MethodGet, "/prod/missing")

	now := time.Now()
	sum := func(metric string, dims map[string]string) float64 {
		res, err := cloud.CloudWatch.GetMetricData(ctx, mondriver.GetMetricInput{
			Namespace: "AWS/ApiGateway", MetricName: metric, Dimensions: dims,
			StartTime: now.Add(-time.Hour), EndTime: now.Add(time.Hour), Period: 3600, Stat: "Sum",
		})
		if err != nil {
			t.Fatal(err)
		}

		total := 0.0
		for _, v := range res.Values {
			total += v
		}

		return total
	}

	stage := map[string]string{"ApiId": apiID, "Stage": "prod"}
	if sum("Count", stage) != 3 || sum("4xx", stage) != 1 || sum("5xx", stage) != 0 {
		t.Fatalf("Count/4xx/5xx = %v/%v/%v, want 3/1/0", sum("Count", stage), sum("4xx", stage), sum("5xx", stage))
	}

	if sum("Count", map[string]string{"ApiId": apiID, "Stage": "prod", "Method": "GET", "Resource": "/items/{id}"}) != 2 {
		t.Fatal("route-level Count != 2")
	}

	evs, err := cloud.CloudWatchLogs.FilterLogEvents(ctx, &logdriver.FilterLogEventsInput{LogGroup: "/apigw/obs"})
	if err != nil || len(evs) != 3 {
		t.Fatalf("access log events = %d %v", len(evs), err)
	}

	lines := ""
	for _, e := range evs {
		lines += e.Message + "\n"
	}

	if !strings.Contains(lines, " GET /items/{id} 200") || !strings.Contains(lines, " - 404") {
		t.Fatalf("access log lines:\n%s", lines)
	}
}

func TestEmptyAccessLogSettingsClearsOverTheWire(t *testing.T) {
	srv, cloud := newObservedServer(t)

	if _, err := cloud.CloudWatchLogs.CreateLogGroup(context.Background(), logdriver.LogGroupConfig{Name: "/apigw/clr"}); err != nil {
		t.Fatal(err)
	}

	apiID := createHTTPAPI(t, srv.URL, `{"name":"c","protocolType":"HTTP"}`)
	st := mustDo(t, http.MethodPost, srv.URL+"/v2/apis/"+apiID+"/stages", `{"stageName":"prod","accessLogSettings":{"destinationArn":`+
		`"arn:aws:logs:us-east-1:000000000000:log-group:/apigw/clr","format":"$context.requestId"}}`, http.StatusCreated)

	if st["accessLogSettings"] == nil {
		t.Fatalf("settings not stored: %v", st)
	}

	st = mustDo(t, http.MethodPatch, srv.URL+"/v2/apis/"+apiID+"/stages/prod", `{"accessLogSettings":{}}`, http.StatusOK)
	if st["accessLogSettings"] != nil {
		t.Fatalf("empty object did not clear: %v", st["accessLogSettings"])
	}

	got := mustDo(t, http.MethodGet, srv.URL+"/v2/apis/"+apiID+"/stages/prod", "", http.StatusOK)
	if got["accessLogSettings"] != nil {
		t.Fatalf("settings survive: %v", got["accessLogSettings"])
	}
}
