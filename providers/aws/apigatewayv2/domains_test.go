package apigatewayv2_test

import (
	"testing"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/providers/aws/apigatewayv2"
	"github.com/stackshy/cloudemu/v2/services/apigatewayv2/driver"
)

const testCert = "arn:aws:acm:us-east-1:000000000000:certificate/11111111-2222-3333-4444-555555555555"

func newDomain(t *testing.T, m *apigatewayv2.Mock, name string) *driver.DomainName {
	t.Helper()

	d, err := m.CreateDomainName(ctx(), &driver.CreateDomainNameInput{
		DomainName:     name,
		Configurations: []driver.DomainNameConfiguration{{CertificateARN: testCert}},
	})
	if err != nil {
		t.Fatalf("CreateDomainName: %v", err)
	}

	return d
}

func TestDomainNameLifecycle(t *testing.T) {
	m := newMock(t)
	d := newDomain(t, m, "api.example.com")

	cfg := d.Configurations[0]
	if cfg.EndpointType != "REGIONAL" || cfg.SecurityPolicy != "TLS_1_2" || cfg.DomainNameStatus != "AVAILABLE" ||
		cfg.APIGatewayDomainName == "" || cfg.HostedZoneID == "" || d.APIMappingSelectionExpression != "$request.basepath" ||
		d.RoutingMode != "API_MAPPING_ONLY" {
		t.Fatalf("defaults wrong: %+v", d)
	}

	if _, err := m.CreateDomainName(ctx(), &driver.CreateDomainNameInput{
		DomainName: "api.example.com", Configurations: []driver.DomainNameConfiguration{{CertificateARN: testCert}},
	}); !cerrors.IsAlreadyExists(err) {
		t.Fatalf("duplicate = %v, want AlreadyExists", err)
	}

	policy := "TLS_1_0"

	up, err := m.UpdateDomainName(ctx(), d.DomainName, &driver.UpdateDomainNameInput{
		Configurations: []driver.DomainNameConfiguration{{CertificateARN: testCert, SecurityPolicy: policy}},
	})
	if err != nil || up.Configurations[0].SecurityPolicy != policy ||
		up.Configurations[0].APIGatewayDomainName != cfg.APIGatewayDomainName {
		t.Fatalf("UpdateDomainName: %v %+v", err, up)
	}

	list, _, err := m.GetDomainNames(ctx(), nil)
	if err != nil || len(list) != 1 {
		t.Fatalf("GetDomainNames: %v %v", err, list)
	}

	if err := m.DeleteDomainName(ctx(), d.DomainName); err != nil {
		t.Fatal(err)
	}

	if _, err := m.GetDomainName(ctx(), d.DomainName); !cerrors.IsNotFound(err) {
		t.Fatalf("after delete = %v", err)
	}
}

func TestDomainNameValidation(t *testing.T) {
	m := newMock(t)
	good := []driver.DomainNameConfiguration{{CertificateARN: testCert}}

	tests := map[string]driver.CreateDomainNameInput{
		"bad name":       {DomainName: "Not_Valid", Configurations: good},
		"no config":      {DomainName: "a.example.com"},
		"bad cert":       {DomainName: "a.example.com", Configurations: []driver.DomainNameConfiguration{{CertificateARN: "x"}}},
		"bad endpoint":   {DomainName: "a.example.com", Configurations: []driver.DomainNameConfiguration{{CertificateARN: testCert, EndpointType: "PRIVATE"}}},
		"bad policy":     {DomainName: "a.example.com", Configurations: []driver.DomainNameConfiguration{{CertificateARN: testCert, SecurityPolicy: "TLS_9"}}},
		"bad ip type":    {DomainName: "a.example.com", Configurations: []driver.DomainNameConfiguration{{CertificateARN: testCert, IPAddressType: "ipv6"}}},
		"bad routing":    {DomainName: "a.example.com", Configurations: good, RoutingMode: "WHATEVER"},
		"bad truststore": {DomainName: "a.example.com", Configurations: good, MutualTLS: &driver.MutualTLSAuthentication{TruststoreURI: "http://x"}},
		"mtls tls10": {
			DomainName: "a.example.com", MutualTLS: &driver.MutualTLSAuthentication{TruststoreURI: "s3://b/k"},
			Configurations: []driver.DomainNameConfiguration{{CertificateARN: testCert, SecurityPolicy: "TLS_1_0"}},
		},
	}

	for name, in := range tests {
		t.Run(name, func(t *testing.T) {
			if _, err := m.CreateDomainName(ctx(), &in); !cerrors.IsInvalidArgument(err) {
				t.Fatalf("CreateDomainName = %v, want InvalidArgument", err)
			}
		})
	}

	d, err := m.CreateDomainName(ctx(), &driver.CreateDomainNameInput{
		DomainName: "mtls.example.com", Configurations: good,
		MutualTLS: &driver.MutualTLSAuthentication{TruststoreURI: "s3://bucket/trust.pem", TruststoreVersion: "v1"},
	})
	if err != nil || d.MutualTLS == nil || d.MutualTLS.TruststoreVersion != "v1" {
		t.Fatalf("mutual TLS domain: %v %+v", err, d)
	}
}

func TestAPIMappings(t *testing.T) {
	m := newMock(t)
	api := createHTTPAPI(t, m)
	newDomain(t, m, "api.example.com")

	if _, err := m.CreateStage(ctx(), api.APIID, &driver.CreateStageInput{StageName: "prod"}); err != nil {
		t.Fatal(err)
	}

	mp, err := m.CreateAPIMapping(ctx(), "api.example.com", &driver.CreateAPIMappingInput{APIID: api.APIID, Stage: "prod", APIMappingKey: "v1/orders"})
	if err != nil || len(mp.APIMappingID) != 10 {
		t.Fatalf("CreateAPIMapping: %v %+v", err, mp)
	}

	errs := map[string]struct {
		domain string
		in     driver.CreateAPIMappingInput
		check  func(error) bool
	}{
		"duplicate key":  {"api.example.com", driver.CreateAPIMappingInput{APIID: api.APIID, Stage: "prod", APIMappingKey: "v1/orders"}, cerrors.IsAlreadyExists},
		"unknown api":    {"api.example.com", driver.CreateAPIMappingInput{APIID: "nope", Stage: "prod"}, cerrors.IsNotFound},
		"unknown stage":  {"api.example.com", driver.CreateAPIMappingInput{APIID: api.APIID, Stage: "nope"}, cerrors.IsNotFound},
		"unknown domain": {"x.example.com", driver.CreateAPIMappingInput{APIID: api.APIID, Stage: "prod"}, cerrors.IsNotFound},
		"leading slash":  {"api.example.com", driver.CreateAPIMappingInput{APIID: api.APIID, Stage: "prod", APIMappingKey: "/v"}, cerrors.IsInvalidArgument},
		"trailing slash": {"api.example.com", driver.CreateAPIMappingInput{APIID: api.APIID, Stage: "prod", APIMappingKey: "v/"}, cerrors.IsInvalidArgument},
		"double slash":   {"api.example.com", driver.CreateAPIMappingInput{APIID: api.APIID, Stage: "prod", APIMappingKey: "//v"}, cerrors.IsInvalidArgument},
		"bad chars":      {"api.example.com", driver.CreateAPIMappingInput{APIID: api.APIID, Stage: "prod", APIMappingKey: "a b"}, cerrors.IsInvalidArgument},
		"no stage":       {"api.example.com", driver.CreateAPIMappingInput{APIID: api.APIID}, cerrors.IsInvalidArgument},
	}

	for name, tc := range errs {
		t.Run(name, func(t *testing.T) {
			if _, err := m.CreateAPIMapping(ctx(), tc.domain, &tc.in); !tc.check(err) {
				t.Fatalf("CreateAPIMapping = %v", err)
			}
		})
	}

	key := "v2"

	up, err := m.UpdateAPIMapping(ctx(), "api.example.com", mp.APIMappingID, &driver.UpdateAPIMappingInput{APIMappingKey: &key})
	if err != nil || up.APIMappingKey != "v2" || up.Stage != "prod" {
		t.Fatalf("UpdateAPIMapping: %v %+v", err, up)
	}

	list, _, _ := m.GetAPIMappings(ctx(), "api.example.com", nil)
	if len(list) != 1 {
		t.Fatalf("mappings = %v", list)
	}

	if err := m.DeleteAPIMapping(ctx(), "api.example.com", mp.APIMappingID); err != nil {
		t.Fatal(err)
	}

	if _, err := m.GetAPIMapping(ctx(), "api.example.com", mp.APIMappingID); !cerrors.IsNotFound(err) {
		t.Fatalf("after delete = %v", err)
	}
}

func TestResolveDomain(t *testing.T) {
	m := newMock(t)
	api := createHTTPAPI(t, m)
	other := createHTTPAPI(t, m)
	newDomain(t, m, "api.example.com")

	for _, s := range []struct{ id, stage string }{{api.APIID, "prod"}, {other.APIID, "beta"}} {
		if _, err := m.CreateStage(ctx(), s.id, &driver.CreateStageInput{StageName: s.stage}); err != nil {
			t.Fatal(err)
		}
	}

	for _, mp := range []driver.CreateAPIMappingInput{
		{APIID: api.APIID, Stage: "prod"},
		{APIID: other.APIID, Stage: "beta", APIMappingKey: "v1/beta"},
		{APIID: other.APIID, Stage: "beta", APIMappingKey: "v1"},
	} {
		if _, err := m.CreateAPIMapping(ctx(), "api.example.com", &mp); err != nil {
			t.Fatal(err)
		}
	}

	tests := []struct {
		host, path, api, stage, rest string
		ok                           bool
	}{
		{"api.example.com", "/orders", api.APIID, "prod", "/orders", true},
		{"API.example.com:443", "/orders", api.APIID, "prod", "/orders", true},
		{"api.example.com", "/v1/items", other.APIID, "beta", "/items", true},
		{"api.example.com", "/v1/beta/x/y", other.APIID, "beta", "/x/y", true},
		{"api.example.com", "/v1", other.APIID, "beta", "/", true},
		{"api.example.com", "/v1x/items", api.APIID, "prod", "/v1x/items", true},
		{"unknown.example.com", "/", "", "", "", false},
	}

	for _, tc := range tests {
		id, stage, rest, ok := m.ResolveDomain(tc.host, tc.path)
		if id != tc.api || stage != tc.stage || rest != tc.rest || ok != tc.ok {
			t.Errorf("ResolveDomain(%s,%s) = %s %s %s %v, want %s %s %s %v", tc.host, tc.path, id, stage, rest, ok, tc.api, tc.stage, tc.rest, tc.ok)
		}
	}

	if !m.HasDomain("api.example.com:8443") || m.HasDomain("nope.example.com") {
		t.Fatal("HasDomain wrong")
	}
}

func TestDomainNameTags(t *testing.T) {
	m := newMock(t)
	d := newDomain(t, m, "api.example.com")
	arn := d.DomainNameARN

	if err := m.TagResource(ctx(), arn, map[string]string{"k": "v"}); err != nil {
		t.Fatal(err)
	}

	got, _ := m.GetDomainName(ctx(), d.DomainName)
	if got.Tags["k"] != "v" {
		t.Fatalf("tags = %v", got.Tags)
	}
}

func TestReservedDomainNamesRejected(t *testing.T) {
	m := newMock(t)
	cfg := []driver.DomainNameConfiguration{{CertificateARN: testCert}}

	for _, name := range []string{
		"*.amazonaws.com", "amazonaws.com", "api.execute-api.us-east-1.amazonaws.com", "x.amazonaws.com.cn",
		"foo.api.aws", "localhost", "*.localhost", "*.s3.localhost", "b.s3.localhost.localstack.cloud",
	} {
		if _, err := m.CreateDomainName(ctx(), &driver.CreateDomainNameInput{DomainName: name, Configurations: cfg}); !cerrors.IsInvalidArgument(err) {
			t.Errorf("%s = %v, want InvalidArgument", name, err)
		}
	}

	for _, name := range []string{"api.example.com", "*.example.com", "notamazonaws.com", "localhost.example.com"} {
		if _, err := m.CreateDomainName(ctx(), &driver.CreateDomainNameInput{DomainName: name, Configurations: cfg}); err != nil {
			t.Errorf("%s rejected: %v", name, err)
		}
	}
}
