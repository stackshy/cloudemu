package apigatewayv2_test

import (
	"encoding/json"
	"strings"
	"sync"
	"testing"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
	"github.com/stackshy/cloudemu/v2/services/apigatewayv2/driver"
	logdriver "github.com/stackshy/cloudemu/v2/services/logging/driver"
)

func TestEmptyAccessLogSettingsClears(t *testing.T) {
	o := newObs(t, false)

	st, err := o.m.UpdateStage(ctx(), o.api.APIID, "prod", &driver.UpdateStageInput{AccessLogSettings: &driver.AccessLogSettings{}})
	if err != nil || st.AccessLogSettings != nil {
		t.Fatalf("clear = %v %+v", err, st.AccessLogSettings)
	}

	got, _ := o.m.GetStage(ctx(), o.api.APIID, "prod")
	if got.AccessLogSettings != nil {
		t.Fatalf("settings survive: %+v", got.AccessLogSettings)
	}

	o.do("GET", "/prod/items/1", nil)

	if evs, _ := o.logs.FilterLogEvents(ctx(), &logdriver.FilterLogEventsInput{LogGroup: "/apigw/test"}); len(evs) != 0 {
		t.Fatalf("a cleared stage still logs: %d events", len(evs))
	}

	if _, err := o.m.CreateStage(ctx(), o.api.APIID, &driver.CreateStageInput{StageName: "empty", AccessLogSettings: &driver.AccessLogSettings{}}); err != nil {
		t.Fatalf("create with empty settings: %v", err)
	}
}

func TestAccessLogEscapingAndSinglePass(t *testing.T) {
	o := newObs(t, false)
	jsonFmt := `{"id":"$context.requestId","ua":"$context.identity.userAgent","stage":"$context.stage","status":$context.status,"x":"$context.nope"}`

	if _, err := o.m.UpdateStage(ctx(), o.api.APIID, "prod", &driver.UpdateStageInput{
		AccessLogSettings: &driver.AccessLogSettings{DestinationARN: logGroupARN, Format: jsonFmt},
	}); err != nil {
		t.Fatal(err)
	}

	ua := "evil\" ,\"admin\":true, \"s\":\"$context.stage\\\n$context.status"

	if _, err := o.m.InvokeAPI(ctx(), &driver.InvokeInput{
		APIID: o.api.APIID, Method: "GET", Path: "/prod/items/1", UserAgent: ua, Host: "h",
	}); err != nil {
		t.Fatal(err)
	}

	evs, _ := o.logs.FilterLogEvents(ctx(), &logdriver.FilterLogEventsInput{LogGroup: "/apigw/test"})
	if len(evs) != 1 {
		t.Fatalf("events = %d", len(evs))
	}

	var line map[string]any
	if err := json.Unmarshal([]byte(evs[0].Message), &line); err != nil {
		t.Fatalf("JSON line does not parse: %v\n%s", err, evs[0].Message)
	}

	if line["ua"] != ua || line["stage"] != "prod" || line["status"] != float64(200) || line["x"] != "-" || line["admin"] != nil {
		t.Fatalf("line = %v", line)
	}

	plain := "$context.requestId $context.identity.userAgent $context.status"
	if _, err := o.m.UpdateStage(ctx(), o.api.APIID, "prod", &driver.UpdateStageInput{
		AccessLogSettings: &driver.AccessLogSettings{DestinationARN: logGroupARN, Format: plain},
	}); err != nil {
		t.Fatal(err)
	}

	if _, err := o.m.InvokeAPI(ctx(), &driver.InvokeInput{
		APIID: o.api.APIID, Method: "GET", Path: "/prod/items/1", UserAgent: "a\nb $context.status", Host: "h",
	}); err != nil {
		t.Fatal(err)
	}

	evs, _ = o.logs.FilterLogEvents(ctx(), &logdriver.FilterLogEventsInput{LogGroup: "/apigw/test"})
	last := evs[len(evs)-1].Message

	if strings.Contains(last, "\n") || !strings.HasSuffix(last, "a b $context.status 200") {
		t.Fatalf("plain line = %q", last)
	}
}

func TestAccessLogDoesNotRecreateDeletedGroup(t *testing.T) {
	o := newObs(t, false)

	if err := o.logs.DeleteLogGroup(ctx(), "/apigw/test"); err != nil {
		t.Fatal(err)
	}

	if out := o.do("GET", "/prod/items/1", nil); out.StatusCode != 200 {
		t.Fatalf("request failed: %d", out.StatusCode)
	}

	if _, err := o.logs.GetLogGroup(ctx(), "/apigw/test"); !cerrors.IsNotFound(err) {
		t.Fatalf("log group was recreated: %v", err)
	}
}

func TestModelSchemasDraft4Forms(t *testing.T) {
	m := newMock(t)
	api, _, _ := wsAPI(t, m)

	good := []string{
		`{"type":"array","items":[{"type":"string"},{"type":"number"}],"additionalItems":false}`,
		`{"type":"array","items":{"type":"string"},"additionalItems":{"type":"integer"}}`,
		`{"type":"object","patternProperties":{"^x-":{"type":"string"}},"additionalProperties":false}`,
		`{"type":"object","additionalProperties":{"type":"number"}}`,
		`{"type":"object","dependencies":{"a":["b"],"c":{"required":["d"]}}}`,
		`{"allOf":[{"type":"object"},{"required":["a"]}],"not":{"type":"null"}}`,
		`{"anyOf":[{"type":"string"},{"type":"integer"}],"definitions":{"x":{"type":"string"}}}`,
		`{"$schema":"http://json-schema.org/draft-04/schema#","title":"t","enum":[1,2],"minimum":1,"maxLength":4,"pattern":"^a"}`,
		`{"type":["string","null"],"format":"date-time"}`,
	}

	for i, sc := range good {
		if _, err := m.CreateModel(ctx(), api.APIID, &driver.CreateModelInput{Name: "M" + strings.Repeat("x", i), Schema: sc}); err != nil {
			t.Errorf("schema %d rejected: %v\n%s", i, err, sc)
		}
	}

	bad := []string{
		`{"items":true}`, `{"additionalItems":[{}]}`, `{"allOf":[]}`, `{"anyOf":{}}`, `{"not":[]}`,
		`{"dependencies":{"a":[1]}}`, `{"patternProperties":{"x":1}}`, `{"additionalProperties":"no"}`,
	}

	for i, sc := range bad {
		if _, err := m.CreateModel(ctx(), api.APIID, &driver.CreateModelInput{Name: "B" + strings.Repeat("y", i), Schema: sc}); !cerrors.IsInvalidArgument(err) {
			t.Errorf("bad schema %d accepted: %v\n%s", i, err, sc)
		}
	}
}

const subtypeOAS = `{"openapi":"3.0.1","info":{"title":"svc","version":"1"},"paths":{
"/events":{"post":{"x-amazon-apigateway-integration":{"type":"aws_proxy","integrationSubtype":"EventBridge-PutEvents",
 "credentials":"arn:aws:iam::000000000000:role/r","payloadFormatVersion":"1.0","timeoutInMillis":4000,
 "requestParameters":{"Source":"my.app","DetailType":"t","Detail":"$request.body","EventBusName":"default"}}}},
"/queue":{"post":{"x-amazon-apigateway-integration":{"type":"aws_proxy","integrationSubtype":"SQS-SendMessage",
 "credentials":"arn:aws:iam::000000000000:role/r","payloadFormatVersion":"1.0",
 "requestParameters":{"QueueUrl":"https://sqs.us-east-1.amazonaws.com/000000000000/q","MessageBody":"$request.body"}}}}}}`

func TestImportExportIntegrationSubtype(t *testing.T) {
	m := newMock(t)

	res, err := m.ImportAPI(ctx(), subtypeOAS, driver.ImportOptions{FailOnWarnings: true})
	if err != nil {
		t.Fatalf("ImportAPI: %v", err)
	}

	igs, _, _ := m.GetIntegrations(ctx(), res.API.APIID, nil)
	subs := map[string]driver.Integration{}

	for _, ig := range igs {
		subs[ig.IntegrationSubtype] = ig
	}

	ev := subs["EventBridge-PutEvents"]
	if ev.IntegrationType != driver.IntegrationAWSProxy || ev.CredentialsArn == "" || ev.TimeoutInMillis != 4000 ||
		ev.RequestParameters["Source"] != "my.app" || ev.PayloadFormatVersion != "1.0" || len(subs) != 2 {
		t.Fatalf("integrations = %+v", subs)
	}

	first := exportJSON(t, m, res.API.APIID, driver.ExportInput{IncludeExtensions: true})
	raw, _ := json.Marshal(first)

	again, err := m.ImportAPI(ctx(), string(raw), driver.ImportOptions{FailOnWarnings: true})
	if err != nil {
		t.Fatalf("re-import: %v", err)
	}

	a, _ := json.Marshal(first)
	b, _ := json.Marshal(exportJSON(t, m, again.API.APIID, driver.ExportInput{IncludeExtensions: true}))

	if string(a) != string(b) || !strings.Contains(string(a), `"integrationSubtype":"SQS-SendMessage"`) {
		t.Fatalf("round trip differs:\n%s\n%s", a, b)
	}
}

func TestImportIntegrationSubtypeWarnings(t *testing.T) {
	m := newMock(t)
	doc := func(typ, sub string) string {
		return `{"openapi":"3.0.1","info":{"title":"w","version":"1"},"paths":{"/x":{"get":{"x-amazon-apigateway-integration":` +
			`{"type":"` + typ + `","integrationSubtype":"` + sub + `","uri":"https://e.example.com","httpMethod":"GET","payloadFormatVersion":"1.0"}}}}}`
	}

	for _, d := range []string{doc("aws_proxy", "Bogus-Action"), doc("http_proxy", "SQS-SendMessage")} {
		if _, err := m.ImportAPI(ctx(), d, driver.ImportOptions{FailOnWarnings: true}); !cerrors.IsInvalidArgument(err) ||
			!strings.Contains(cerrors.Message(err), "subtype") {
			t.Fatalf("failOnWarnings = %v", err)
		}

		res, err := m.ImportAPI(ctx(), d, driver.ImportOptions{})
		if err != nil || len(res.Warnings) != 1 {
			t.Fatalf("lenient = %v %+v", err, res)
		}
	}

	api := createHTTPAPI(t, m)
	base := driver.CreateIntegrationInput{
		IntegrationType: driver.IntegrationAWSProxy, IntegrationSubtype: "SQS-SendMessage", PayloadFormatVersion: "1.0",
	}

	if _, err := m.CreateIntegration(ctx(), api.APIID, &base); !cerrors.IsInvalidArgument(err) {
		t.Fatalf("subtype without role/parameters = %v", err)
	}

	ws, _, _ := wsAPI(t, m)
	if _, err := m.CreateIntegration(ctx(), ws.APIID, &base); !cerrors.IsInvalidArgument(err) {
		t.Fatalf("subtype on WebSocket = %v", err)
	}
}

func TestRestoreReplacesState(t *testing.T) {
	src := newMock(t)
	keep := createHTTPAPI(t, src)

	data, err := snapshottest.Take(ctx(), src, snapshot.Options{})
	if err != nil {
		t.Fatal(err)
	}

	dst := newMock(t)
	extra := createHTTPAPI(t, dst)
	link := newVpcLink(t, dst)
	newDomain(t, dst, "gone.example.com")

	if err := dst.Restore(ctx(), data); err != nil {
		t.Fatal(err)
	}

	if _, err := dst.GetAPI(ctx(), extra.APIID); !cerrors.IsNotFound(err) {
		t.Fatalf("API absent from the snapshot survived: %v", err)
	}

	if _, err := dst.GetAPI(ctx(), keep.APIID); err != nil {
		t.Fatal(err)
	}

	if _, err := dst.GetVpcLink(ctx(), link.VpcLinkID); !cerrors.IsNotFound(err) {
		t.Fatalf("VPC link survived restore: %v", err)
	}

	if _, err := dst.GetDomainName(ctx(), "gone.example.com"); !cerrors.IsNotFound(err) {
		t.Fatalf("domain survived restore: %v", err)
	}
}

func TestWildcardCustomDomains(t *testing.T) {
	m := newMock(t)
	wild, exact := createHTTPAPI(t, m), createHTTPAPI(t, m)

	for _, a := range []string{wild.APIID, exact.APIID} {
		if _, err := m.CreateStage(ctx(), a, &driver.CreateStageInput{StageName: "prod"}); err != nil {
			t.Fatal(err)
		}
	}

	newDomain(t, m, "*.example.com")
	newDomain(t, m, "api.example.com")

	for _, mp := range []struct{ domain, api string }{{"*.example.com", wild.APIID}, {"api.example.com", exact.APIID}} {
		if _, err := m.CreateAPIMapping(ctx(), mp.domain, &driver.CreateAPIMappingInput{APIID: mp.api, Stage: "prod"}); err != nil {
			t.Fatal(err)
		}
	}

	tests := []struct {
		host, api string
		ok        bool
	}{
		{"shop.example.com", wild.APIID, true},
		{"SHOP.example.com:8443", wild.APIID, true},
		{"api.example.com", exact.APIID, true}, // exact wins
		{"a.b.example.com", "", false},         // one label only
		{"example.com", "", false},             // the apex is not covered
		{"shop.other.com", "", false},
	}

	for _, tc := range tests {
		id, _, _, ok := m.ResolveDomain(tc.host, "/x")
		if id != tc.api || ok != tc.ok || m.HasDomain(tc.host) != tc.ok {
			t.Errorf("%s = %q %v (HasDomain %v), want %q %v", tc.host, id, ok, m.HasDomain(tc.host), tc.api, tc.ok)
		}
	}
}

func TestReimportIsAtomicForReaders(t *testing.T) {
	m := newMock(t)

	res, err := m.ImportAPI(ctx(), petstoreOAS, driver.ImportOptions{})
	if err != nil {
		t.Fatal(err)
	}

	id := res.API.APIID
	other := strings.Replace(petstoreOAS, `"title": "Pets"`, `"title": "Pets2"`, 1)

	var (
		wg   sync.WaitGroup
		stop = make(chan struct{})
		bad  = make(chan string, 1)
	)

	wg.Add(1)

	go func() {
		defer wg.Done()

		for {
			select {
			case <-stop:
				return
			default:
			}

			rts, _, err := m.GetRoutes(ctx(), id, nil)
			if err == nil && len(rts) != 6 {
				select {
				case bad <- "reader saw a partial route set":
				default:
				}

				return
			}
		}
	}()

	for i := 0; i < 20; i++ {
		doc := petstoreOAS
		if i%2 == 1 {
			doc = other
		}

		if _, err := m.ReimportAPI(ctx(), id, doc, driver.ImportOptions{}); err != nil {
			t.Fatalf("ReimportAPI: %v", err)
		}
	}

	close(stop)
	wg.Wait()

	select {
	case msg := <-bad:
		t.Fatal(msg)
	default:
	}
}

func TestSubtypeIntegrationIsNotEmulated(t *testing.T) {
	e := newDP(t, "1.0")
	e.stage("$default", nil)

	ig, err := e.m.CreateIntegration(ctx(), e.api.APIID, &driver.CreateIntegrationInput{
		IntegrationType: driver.IntegrationAWSProxy, IntegrationSubtype: "EventBridge-PutEvents", PayloadFormatVersion: "1.0",
		CredentialsArn: "arn:aws:iam::000000000000:role/r", RequestParameters: map[string]string{"Source": "s"},
	})
	if err != nil {
		t.Fatal(err)
	}

	if _, err := e.m.CreateRoute(ctx(), e.api.APIID, &driver.CreateRouteInput{RouteKey: "POST /ev", Target: "integrations/" + ig.IntegrationID}); err != nil {
		t.Fatal(err)
	}

	out := e.do("POST", "/ev", nil)
	wantStatus(t, out, 500, `{"message":"Internal Server Error"}`)

	if got := hdr(out, "X-Cloudemu-Unsupported"); got != "integration subtype EventBridge-PutEvents" {
		t.Fatalf("unsupported header = %q", got)
	}
}
