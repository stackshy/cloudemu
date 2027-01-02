package aws_test

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stackshy/cloudemu/v2"
	awsserver "github.com/stackshy/cloudemu/v2/server/aws"
)

func TestRequestSentToAnotherRegionsEndpoint(t *testing.T) {
	ts := httptest.NewServer(awsserver.New(awsserver.DriversFrom(cloudemu.NewAWS())))
	t.Cleanup(ts.Close)

	for host, want := range map[string]int{
		"":                                   http.StatusOK,
		"dynamodb.eu-west-1.amazonaws.com":   http.StatusOK,
		"DynamoDB.EU-WEST-1.amazonaws.com":   http.StatusOK,
		"dynamodb.amazonaws.com":             http.StatusOK,
		"dynamodb.us-west-2.amazonaws.com":   http.StatusBadRequest,
		"dynamodb.us-east-1.amazonaws.com:1": http.StatusBadRequest,
	} {
		r, err := http.NewRequestWithContext(context.Background(), http.MethodPost, ts.URL+"/", strings.NewReader("{}"))
		if err != nil {
			t.Fatal(err)
		}

		if host != "" {
			r.Host = host
		}

		r.Header.Set("Authorization", "AWS4-HMAC-SHA256 Credential=test/20270101/eu-west-1/dynamodb/aws4_request, "+
			"SignedHeaders=host, Signature=0")
		r.Header.Set("Content-Type", "application/x-amz-json-1.0")
		r.Header.Set("X-Amz-Target", "DynamoDB_20120810.ListTables")

		resp, err := http.DefaultClient.Do(r)
		if err != nil {
			t.Fatal(err)
		}

		body, err := io.ReadAll(resp.Body)
		_ = resp.Body.Close()

		wantBody := "TableNames"
		if want == http.StatusBadRequest {
			wantBody = "Credential should be scoped to a valid region."
		}

		if err != nil || resp.StatusCode != want || !strings.Contains(string(body), wantBody) ||
			strings.Contains(string(body), "InvalidSignatureException") != (want == http.StatusBadRequest) {
			t.Errorf("host %q: %d %s %v, want %d with %s", host, resp.StatusCode, body, err, want, wantBody)
		}
	}
}
