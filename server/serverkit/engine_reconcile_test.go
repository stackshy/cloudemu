package serverkit

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	awsconfig "github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/lambda"
	lambdatypes "github.com/aws/aws-sdk-go-v2/service/lambda/types"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/enginetest"
)

// emptyZip is an empty zip archive: the recording engine runs no code.
const emptyZip = "PK\x05\x06\x00\x00\x00\x00\x00\x00\x00\x00\x00\x00\x00\x00\x00\x00\x00\x00\x00\x00"

// TestRewindReconcilesEngines: after a checkpoint, a reset and a rewind, the RDS
// instance and the Lambda function of the checkpoint are in the engines again,
// each once, and only after the engines were emptied.
func TestRewindReconcilesEngines(t *testing.T) {
	var rec enginetest.Recorder

	srv := engineServer(t, Engines{Database: rec.Database(), Function: rec.Function()})

	createDBInstance(t, rdsClientFor(t, srv.URL), "app-db")
	createFunction(t, srv.URL, "greet")

	made := rec.Requests()

	adminWarnings(t, srv, "snapshot/before")
	adminWarnings(t, srv, "reset")

	if n := len(rec.Requests()); n != len(made) {
		t.Fatalf("the reset asked the engines for %d resources, want none", n-len(made))
	}

	before := len(rec.Calls())
	if warnings := adminWarnings(t, srv, "snapshot/before/rewind"); len(warnings) != 0 {
		t.Errorf("rewind warnings = %v, want none", warnings)
	}

	calls := rec.Calls()[before:]
	for _, start := range []string{"database.Provision", "function.Deploy"} {
		kind, _, _ := strings.Cut(start, ".")
		first := slices.Index(calls, start)

		if first < 0 || slices.Contains(calls[first+1:], start) || slices.Index(calls, kind+".ResetEngine") > first {
			t.Errorf("rewind called the engines %v, want one %s after %s.ResetEngine", calls, start, kind)
		}
	}
}

// brokenDatabases is a DatabaseEngine that fails once it was reset.
type brokenDatabases struct {
	*enginetest.Database
	reset bool
}

var errNoSpace = errors.New("no space left")

func (e *brokenDatabases) ResetEngine(context.Context) error {
	e.reset = true

	return nil
}

func (e *brokenDatabases) Provision(ctx context.Context, req config.ProvisionRequest) (config.ProvisionResult, error) {
	if e.reset {
		return config.ProvisionResult{}, errNoSpace
	}

	return e.Database.Provision(ctx, req)
}

// A resource whose engine fails stays, and the answer of the rewind names it.
func TestRewindReportsAFailedReconcile(t *testing.T) {
	var rec enginetest.Recorder

	srv := engineServer(t, Engines{Database: &brokenDatabases{Database: rec.Database()}})
	createDBInstance(t, rdsClientFor(t, srv.URL), "app-db")

	adminWarnings(t, srv, "snapshot/before")

	warnings := adminWarnings(t, srv, "snapshot/before/rewind")
	if len(warnings) != 1 || !strings.Contains(warnings[0], "app-db") || !strings.Contains(warnings[0], errNoSpace.Error()) {
		t.Errorf("rewind warnings = %q, want one that names app-db and %q", warnings, errNoSpace)
	}

	out, err := rdsClientFor(t, srv.URL).DescribeDBInstances(t.Context(), nil)
	if err != nil || len(out.DBInstances) != 1 {
		t.Errorf("DescribeDBInstances = %+v, %v, want app-db", out, err)
	}
}

// engineServer runs an AWS app with engines behind an HTTP server.
func engineServer(t *testing.T, engines Engines) *httptest.Server {
	t.Helper()

	app := newTestApp(t, Config{
		Providers: []string{"aws"}, Host: "127.0.0.1", Ports: map[string]string{"aws": "0"}, Admin: true, Engines: engines,
	})

	srv := httptest.NewServer(app.handlerFor(app.backends["aws"], nil))
	t.Cleanup(srv.Close)

	return srv
}

func createFunction(t *testing.T, endpoint, name string) {
	t.Helper()

	cfg, err := awsconfig.LoadDefaultConfig(t.Context(), awsconfig.WithRegion("us-east-1"),
		awsconfig.WithCredentialsProvider(credentials.NewStaticCredentialsProvider("test", "test", "")))
	if err != nil {
		t.Fatal(err)
	}

	client := lambda.NewFromConfig(cfg, func(o *lambda.Options) { o.BaseEndpoint = aws.String(endpoint) })
	if _, err := client.CreateFunction(t.Context(), &lambda.CreateFunctionInput{
		FunctionName: aws.String(name), Runtime: lambdatypes.RuntimePython312, Handler: aws.String("main.handler"),
		Role: aws.String("arn:aws:iam::000000000000:role/r"), Code: &lambdatypes.FunctionCode{ZipFile: []byte(emptyZip)},
	}); err != nil {
		t.Fatal(err)
	}
}

// adminWarnings posts to an admin endpoint that must answer 200 and returns its
// warnings.
func adminWarnings(t *testing.T, srv *httptest.Server, endpoint string) []string {
	t.Helper()

	code, body := postAdmin(t, srv, endpoint, nil)

	var out struct {
		Warnings []string `json:"warnings"`
	}
	if err := json.Unmarshal([]byte(body), &out); err != nil || code != http.StatusOK {
		t.Fatalf("POST %s = %d %s, want 200 with JSON", endpoint, code, body)
	}

	return out.Warnings
}
