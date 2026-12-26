package awsquery_test

import (
	"encoding/xml"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire"
	"github.com/stackshy/cloudemu/v2/server/wire/awsquery"
)

func TestListStrings(t *testing.T) {
	form := url.Values{}
	form.Set("SecurityGroupId.1", "sg-aaa")
	form.Set("SecurityGroupId.2", "sg-bbb")
	form.Set("SecurityGroupId.3", "sg-ccc")
	form.Set("OtherField", "noise")

	got := awsquery.ListStrings(form, "SecurityGroupId")
	want := []string{"sg-aaa", "sg-bbb", "sg-ccc"}

	if !equalStrings(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
}

func TestListStringsPreservesOrder(t *testing.T) {
	form := url.Values{}
	form.Set("InstanceId.10", "i-j")
	form.Set("InstanceId.1", "i-a")
	form.Set("InstanceId.2", "i-b")

	got := awsquery.ListStrings(form, "InstanceId")
	want := []string{"i-a", "i-b", "i-j"}

	if !equalStrings(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
}

func TestListStringsEmpty(t *testing.T) {
	form := url.Values{}
	form.Set("Unrelated", "x")

	if got := awsquery.ListStrings(form, "SecurityGroupId"); got != nil {
		t.Fatalf("expected nil, got %v", got)
	}
}

func TestFilters(t *testing.T) {
	form := url.Values{}
	form.Set("Filter.1.Name", "instance-state-name")
	form.Set("Filter.1.Value.1", "running")
	form.Set("Filter.1.Value.2", "stopped")
	form.Set("Filter.2.Name", "tag:Name")
	form.Set("Filter.2.Value.1", "web")

	got := awsquery.Filters(form)
	if len(got) != 2 {
		t.Fatalf("expected 2 filters, got %d", len(got))
	}

	if got[0].Name != "instance-state-name" ||
		!equalStrings(got[0].Values, []string{"running", "stopped"}) {
		t.Errorf("filter 0 wrong: %+v", got[0])
	}

	if got[1].Name != "tag:Name" || !equalStrings(got[1].Values, []string{"web"}) {
		t.Errorf("filter 1 wrong: %+v", got[1])
	}
}

func TestTagSpecs(t *testing.T) {
	form := url.Values{}
	form.Set("TagSpecification.1.ResourceType", "instance")
	form.Set("TagSpecification.1.Tag.1.Key", "Name")
	form.Set("TagSpecification.1.Tag.1.Value", "my-box")
	form.Set("TagSpecification.1.Tag.2.Key", "Env")
	form.Set("TagSpecification.1.Tag.2.Value", "dev")

	got := awsquery.TagSpecs(form)
	if len(got) != 1 {
		t.Fatalf("expected 1 tag spec, got %d", len(got))
	}

	if got[0].ResourceType != "instance" {
		t.Errorf("ResourceType = %q, want instance", got[0].ResourceType)
	}

	want := map[string]string{"Name": "my-box", "Env": "dev"}
	if !equalMaps(got[0].Tags, want) {
		t.Errorf("tags = %v, want %v", got[0].Tags, want)
	}
}

func TestFlatTags(t *testing.T) {
	form := url.Values{}
	form.Set("Tag.1.Key", "k1")
	form.Set("Tag.1.Value", "v1")
	form.Set("Tag.2.Key", "k2")
	form.Set("Tag.2.Value", "v2")

	got := awsquery.FlatTags(form, "Tag")

	want := map[string]string{"k1": "v1", "k2": "v2"}
	if !equalMaps(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
}

func TestCollectIndices(t *testing.T) {
	form := url.Values{
		"Foo.1":        {"a"},
		"Foo.2.Bar":    {"b"},
		"Foo.10":       {"j"},
		"Foo.3.Baz.1":  {"c"},
		"Other.1":      {"x"},
		"NotIndexed":   {"y"},
		"Foo.notanint": {"z"},
	}

	got := awsquery.CollectIndices(form, "Foo")

	want := []int{1, 2, 3, 10}
	if len(got) != len(want) {
		t.Fatalf("got %v, want %v", got, want)
	}

	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("got %v, want %v", got, want)
		}
	}
}

func TestCollectIndicesEmpty(t *testing.T) {
	if got := awsquery.CollectIndices(url.Values{"Other": {"x"}}, "Foo"); got != nil {
		t.Errorf("expected nil, got %v", got)
	}
}

type sampleResponse struct {
	XMLName xml.Name `xml:"SampleResponse"`
	Xmlns   string   `xml:"xmlns,attr"`
	Value   string   `xml:"value"`
}

func TestWriteXMLResponse(t *testing.T) {
	rr := httptest.NewRecorder()

	awsquery.WriteXMLResponse(rr, sampleResponse{
		Xmlns: awsquery.Namespace,
		Value: "hello",
	})

	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rr.Code)
	}

	if ct := rr.Header().Get("Content-Type"); ct != "text/xml" {
		t.Errorf("Content-Type = %q, want text/xml", ct)
	}

	body := rr.Body.String()
	if !strings.Contains(body, "<?xml") {
		t.Errorf("body should start with XML declaration: %s", body)
	}

	if !strings.Contains(body, "<SampleResponse") {
		t.Errorf("body should contain root element: %s", body)
	}

	if !strings.Contains(body, "<value>hello</value>") {
		t.Errorf("body should contain payload: %s", body)
	}
}

// Each protocol has its own envelope: an SDK reads only the one of its service.
func TestErrorEnvelopes(t *testing.T) {
	const (
		head  = `<?xml version="1.0" encoding="UTF-8"?>` + "\n"
		entry = `<Code>Denied</Code><Message>no</Message></Error>`
		ec2   = head + `<Response><Errors><Error>` + entry + `</Errors><RequestID>` + awsquery.RequestID + `</RequestID></Response>`
		ns    = "http://sns.amazonaws.com/doc/2010-03-31/"
	)

	query := func(xmlns, fault string) string {
		return head + `<ErrorResponse` + xmlns + `><Error><Type>` + fault + `</Type>` + entry +
			`<RequestId>` + awsquery.RequestID + `</RequestId></ErrorResponse>`
	}

	signedFor := func(service string) *http.Request {
		r := httptest.NewRequest(http.MethodPost, "/", http.NoBody)
		r.Header.Set("Authorization", "AWS4-HMAC-SHA256 Credential=AKID/20260101/us-east-1/"+service+"/aws4_request, SignedHeaders=host")

		return r
	}

	denied := func(status int) awsquery.Entry { return awsquery.Entry{Status: status, Code: "Denied"} }

	tests := []struct {
		name   string
		status int
		want   string
		write  func(w http.ResponseWriter, status int)
	}{
		{"ec2", http.StatusBadRequest, ec2, func(w http.ResponseWriter, status int) {
			errs := wire.Table[awsquery.Entry]{Codes: map[cerrors.Code]awsquery.Entry{cerrors.PermissionDenied: denied(status)}}
			awsquery.WriteEC2CErr(w, errs, cerrors.New(cerrors.PermissionDenied, "no"))
		}},
		{"query, the caller's fault", http.StatusForbidden, query(` xmlns="`+ns+`"`, "Sender"), func(w http.ResponseWriter, status int) {
			awsquery.WriteQueryEntry(w, ns, denied(status), "no")
		}},
		{"query, the service's fault", http.StatusServiceUnavailable, query(` xmlns="`+ns+`"`, "Receiver"), func(w http.ResponseWriter, status int) {
			awsquery.WriteQueryEntry(w, ns, denied(status), "no")
		}},
		{"no handler, signed for ec2", http.StatusForbidden, ec2, func(w http.ResponseWriter, status int) {
			awsquery.WriteRequestEntry(w, signedFor("ec2"), denied(status), "no")
		}},
		{"no handler, signed for iam", http.StatusForbidden, query("", "Sender"), func(w http.ResponseWriter, status int) {
			awsquery.WriteRequestEntry(w, signedFor("iam"), denied(status), "no")
		}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rr := httptest.NewRecorder()
			tt.write(rr, tt.status)

			if rr.Code != tt.status || rr.Header().Get("Content-Type") != "text/xml" {
				t.Errorf("status %d, Content-Type %q, want %d and text/xml", rr.Code, rr.Header().Get("Content-Type"), tt.status)
			}

			if got := rr.Body.String(); got != tt.want {
				t.Errorf("body:\n%s\nwant:\n%s", got, tt.want)
			}
		})
	}
}

func equalStrings(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}

	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}

	return true
}

func equalMaps(a, b map[string]string) bool {
	if len(a) != len(b) {
		return false
	}

	for k, v := range a {
		if b[k] != v {
			return false
		}
	}

	return true
}

func TestCredentialScopeService(t *testing.T) {
	const realHeader = "AWS4-HMAC-SHA256 Credential=AKID/20260101/us-east-1/sns/aws4_request, " +
		"SignedHeaders=host;x-amz-date, Signature=abc123"

	tests := map[string]struct {
		auth string
		want string
	}{
		"real sns header":    {realHeader, "sns"},
		"rds scope":          {"AWS4-HMAC-SHA256 Credential=AKID/20260101/us-west-2/rds/aws4_request, Signature=x", "rds"},
		"region independent": {"Credential=AKID/20260101/eu-central-1/monitoring/aws4_request", "monitoring"},
		"missing credential": {"AWS4-HMAC-SHA256 SignedHeaders=host, Signature=x", ""},
		"empty":              {"", ""},
		"truncated scope":    {"Credential=AKID/20260101/us-east-1/sns", ""},
	}

	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			if got := awsquery.CredentialScopeService(tc.auth); got != tc.want {
				t.Errorf("CredentialScopeService(%q) = %q, want %q", tc.auth, got, tc.want)
			}
		})
	}
}

func TestCredentialScopeRegion(t *testing.T) {
	const realHeader = "AWS4-HMAC-SHA256 Credential=AKID/20260101/ap-northeast-1/sns/aws4_request, " +
		"SignedHeaders=host;x-amz-date, Signature=abc123"

	tests := map[string]struct {
		auth string
		want string
	}{
		"real tokyo header":   {realHeader, "ap-northeast-1"},
		"us-west-2 scope":     {"AWS4-HMAC-SHA256 Credential=AKID/20260101/us-west-2/rds/aws4_request, Signature=x", "us-west-2"},
		"service independent": {"Credential=AKID/20260101/eu-central-1/monitoring/aws4_request", "eu-central-1"},
		"missing credential":  {"AWS4-HMAC-SHA256 SignedHeaders=host, Signature=x", ""},
		"empty":               {"", ""},
		"truncated scope":     {"Credential=AKID/20260101/us-east-1/sns", ""},
		"empty region field":  {"Credential=AKID/20260101//sns/aws4_request", ""},
	}

	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			if got := awsquery.CredentialScopeRegion(tc.auth); got != tc.want {
				t.Errorf("CredentialScopeRegion(%q) = %q, want %q", tc.auth, got, tc.want)
			}
		})
	}
}
