package serverkit

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	v4 "github.com/aws/aws-sdk-go-v2/aws/signer/v4"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/apigateway"
	agtypes "github.com/aws/aws-sdk-go-v2/service/apigateway/types"
	"github.com/aws/aws-sdk-go-v2/service/ec2"

	"github.com/stackshy/cloudemu/v2/internal/sdkconfig"
	"github.com/stackshy/cloudemu/v2/internal/servetest"
)

const getWriteCIDR = "10.91.0.0/16"

// newGetWriteApp is an AWS app that persists to stateFile. The flusher never
// runs on its own, so the test decides when the save happens.
func newGetWriteApp(t *testing.T, stateFile string) (*App, *httptest.Server) {
	t.Helper()

	app := newTestApp(t, Config{
		Providers:       []string{"aws"},
		Host:            "127.0.0.1",
		Ports:           map[string]string{"aws": "0"},
		Admin:           true,
		Persist:         true,
		StateFile:       stateFile,
		PersistStrategy: StrategyScheduled,
		PersistInterval: time.Hour,
	})

	srv := httptest.NewServer(app.handlerFor(app.backends["aws"], app.seedFor("aws")))
	t.Cleanup(srv.Close)

	return app, srv
}

// TestGetWriteIsSavedAndRestored is the in-process twin of the real-user
// TestWritesDuringGetAreSaved: EC2's query protocol takes a signed GET, so a
// write can come with no body. It marks the state dirty, the next save holds
// it, and a server started on the same state file has the VPC.
func TestGetWriteIsSavedAndRestored(t *testing.T) {
	ctx := context.Background()
	stateFile := t.TempDir() + "/state.json"
	app, srv := newGetWriteApp(t, stateFile)

	q := url.Values{"Action": {"CreateVpc"}, "Version": {"2016-11-15"}, "CidrBlock": {getWriteCIDR}}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, srv.URL+"/?"+q.Encode(), http.NoBody)
	if err != nil {
		t.Fatal(err)
	}

	empty := sha256.Sum256(nil)
	if err := v4.NewSigner().SignHTTP(ctx, aws.Credentials{AccessKeyID: "test", SecretAccessKey: "test"}, req,
		hex.EncodeToString(empty[:]), "ec2", "us-east-1", time.Now()); err != nil {
		t.Fatal(err)
	}

	resp, err := srv.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}

	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()

	if resp.StatusCode != http.StatusOK || !strings.Contains(string(body), "<vpcId>") {
		t.Fatalf("GET CreateVpc = %d: %s", resp.StatusCode, body)
	}

	if !app.flusher.dirty.Load() {
		t.Fatal("a write sent as a GET left the state clean; the next save would miss it")
	}

	if err := app.flusher.save(ctx, true); err != nil {
		t.Fatalf("save: %v", err)
	}

	if err := app.state.Close(); err != nil {
		t.Fatal(err)
	}

	_, again := newGetWriteApp(t, stateFile)

	c := ec2.NewFromConfig(aws.Config{
		Region: "us-east-1", BaseEndpoint: aws.String(again.URL),
		Credentials: credentials.NewStaticCredentialsProvider("test", "test", ""),
	})

	out, err := c.DescribeVpcs(ctx, &ec2.DescribeVpcsInput{})
	if err != nil {
		t.Fatalf("DescribeVpcs: %v", err)
	}

	for _, v := range out.Vpcs {
		if aws.ToString(v.CidrBlock) == getWriteCIDR {
			return
		}
	}

	t.Fatalf("no VPC %s after a restart on the saved state file", getWriteCIDR)
}

// deployHTTPProxy creates a REST API whose stage prod proxies GET / to backend
// and returns the path that invokes it.
func deployHTTPProxy(t *testing.T, url, backend string) string {
	t.Helper()

	ctx := t.Context()
	c := apigateway.NewFromConfig(sdkconfig.AWS(url, "us-east-1", "test", "test", ""))

	api, err := c.CreateRestApi(ctx, &apigateway.CreateRestApiInput{Name: aws.String("slow")})
	if err != nil {
		t.Fatal(err)
	}

	if _, err := c.PutMethod(ctx, &apigateway.PutMethodInput{
		RestApiId: api.Id, ResourceId: api.RootResourceId, HttpMethod: aws.String("GET"), AuthorizationType: aws.String("NONE"),
	}); err != nil {
		t.Fatal(err)
	}

	if _, err := c.PutIntegration(ctx, &apigateway.PutIntegrationInput{
		RestApiId: api.Id, ResourceId: api.RootResourceId, HttpMethod: aws.String("GET"),
		Type: agtypes.IntegrationTypeHttpProxy, IntegrationHttpMethod: aws.String("GET"), Uri: aws.String(backend),
	}); err != nil {
		t.Fatal(err)
	}

	if _, err := c.CreateDeployment(ctx, &apigateway.CreateDeploymentInput{RestApiId: api.Id, StageName: aws.String("prod")}); err != nil {
		t.Fatal(err)
	}

	return "/restapis/" + aws.ToString(api.Id) + "/prod/_user_request_/"
}

// TestSlowOutboundCallDoesNotBlockInstall: while API Gateway waits for a slow
// HTTP backend, an admin restore goes through at once.
func TestSlowOutboundCallDoesNotBlockInstall(t *testing.T) {
	entered, release := make(chan struct{}), make(chan struct{})
	backend := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		close(entered)
		<-release
	}))
	defer backend.Close()

	_, srv := newRestoreServer(t, &Config{Providers: []string{"aws"}})
	path := deployHTTPProxy(t, srv.URL, backend.URL)

	bundle, err := export(t.Context(), srv)
	if err != nil {
		t.Fatal(err)
	}

	invoked := make(chan struct{})

	go func() {
		defer close(invoked)

		resp, err := srv.Client().Get(srv.URL + path) //nolint:noctx // the test releases the backend
		if err != nil {
			t.Error(err)

			return
		}

		resp.Body.Close()
	}()

	<-entered

	servetest.Expect(t, nil, "restore", func() error {
		start := time.Now()
		code, body := postAdmin(t, srv, "snapshot", bundle)

		if took := time.Since(start); code != http.StatusOK || took > 2*time.Second {
			return fmt.Errorf("status %d after %v: %s", code, took, body)
		}

		return nil
	})

	close(release)
	<-invoked
}
