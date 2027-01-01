package eventbridge_test

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	awseb "github.com/aws/aws-sdk-go-v2/service/eventbridge"
	ebtypes "github.com/aws/aws-sdk-go-v2/service/eventbridge/types"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/internal/sdkconfig"
	awsserver "github.com/stackshy/cloudemu/v2/server/aws"
)

// TestSDKAPIDestinationTargetDelivers puts an event through the SDK and checks
// the API destination's endpoint receives it with the API key header and the
// target's path and query parameters, and that HttpParameters round-trips on
// ListTargetsByRule.
func TestSDKAPIDestinationTargetDelivers(t *testing.T) {
	var (
		mu   sync.Mutex
		got  *http.Request
		body string
	)

	hook := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)

		mu.Lock()
		got, body = r.Clone(context.Background()), string(b)
		mu.Unlock()

		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(hook.Close)

	eb, _ := newEBAndSecrets(t)
	ctx := context.Background()

	conn, err := eb.CreateConnection(ctx, &awseb.CreateConnectionInput{
		Name: aws.String("c1"), AuthorizationType: ebtypes.ConnectionAuthorizationTypeApiKey,
		AuthParameters: &ebtypes.CreateConnectionAuthRequestParameters{
			ApiKeyAuthParameters: &ebtypes.CreateConnectionApiKeyAuthRequestParameters{
				ApiKeyName: aws.String("x-api-key"), ApiKeyValue: aws.String("s3cr3t"),
			},
		},
	})
	if err != nil {
		t.Fatalf("CreateConnection: %v", err)
	}

	dest, err := eb.CreateApiDestination(ctx, &awseb.CreateApiDestinationInput{
		Name: aws.String("d1"), ConnectionArn: conn.ConnectionArn,
		InvocationEndpoint: aws.String(hook.URL + "/orders/*"), HttpMethod: ebtypes.ApiDestinationHttpMethodPost,
	})
	if err != nil {
		t.Fatalf("CreateApiDestination: %v", err)
	}

	if _, err := eb.PutRule(ctx, &awseb.PutRuleInput{Name: aws.String("r"), EventPattern: aws.String(`{"source":["app"]}`)}); err != nil {
		t.Fatalf("PutRule: %v", err)
	}

	params := &ebtypes.HttpParameters{
		PathParameterValues:   []string{"o-1"},
		QueryStringParameters: map[string]string{"q": "1"},
	}

	if _, err := eb.PutTargets(ctx, &awseb.PutTargetsInput{
		Rule:    aws.String("r"),
		Targets: []ebtypes.Target{{Id: aws.String("d"), Arn: dest.ApiDestinationArn, HttpParameters: params}},
	}); err != nil {
		t.Fatalf("PutTargets: %v", err)
	}

	list, err := eb.ListTargetsByRule(ctx, &awseb.ListTargetsByRuleInput{Rule: aws.String("r")})
	if err != nil || len(list.Targets) != 1 || list.Targets[0].HttpParameters == nil ||
		list.Targets[0].HttpParameters.PathParameterValues[0] != "o-1" {
		t.Fatalf("ListTargetsByRule = %+v, %v", list, err)
	}

	if _, err := eb.PutEvents(ctx, &awseb.PutEventsInput{Entries: []ebtypes.PutEventsRequestEntry{
		{Source: aws.String("app"), DetailType: aws.String("t"), Detail: aws.String(`{"id":"42"}`)},
	}}); err != nil {
		t.Fatalf("PutEvents: %v", err)
	}

	// Delivery runs in the background after PutEvents returns.
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		mu.Lock()
		called := got != nil
		mu.Unlock()

		if called {
			break
		}

		if time.Now().After(deadline) {
			t.Fatal("the API destination endpoint was not called")
		}
	}

	mu.Lock()
	defer mu.Unlock()

	if got.URL.Path != "/orders/o-1" || got.URL.Query().Get("q") != "1" || got.Header.Get("x-api-key") != "s3cr3t" {
		t.Fatalf("request = %s %s headers %v", got.Method, got.URL, got.Header)
	}

	if body == "" {
		t.Fatal("the endpoint got an empty body")
	}
}

// TestSDKAPIDestinationStopsWhenProviderCloses: deliveries to an API
// destination that never answers are canceled when the provider closes, as
// it does on a reset or shutdown, so no call stays open at the endpoint; no
// call reaches it afterwards, and PutEvents after the close still answers.
func TestSDKAPIDestinationStopsWhenProviderCloses(t *testing.T) {
	// inFlight is how many deliveries the provider runs at once, before is the
	// detail type of the events put before the close, after of those put later.
	const inFlight, before, after = 64, "before-close", "after-close"

	var calls, open, late atomic.Int32

	done := make(chan struct{})
	hook := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Read the body first: the server sees the caller hang up only then.
		body, _ := io.ReadAll(r.Body)
		if strings.Contains(string(body), after) {
			late.Add(1)
		}

		calls.Add(1)
		open.Add(1)

		defer open.Add(-1)

		select {
		case <-r.Context().Done():
		case <-done:
			w.WriteHeader(http.StatusOK)
		}
	}))
	t.Cleanup(func() {
		close(done)
		hook.Close()
	})

	cloud := cloudemu.NewAWS()
	ts := httptest.NewServer(awsserver.New(awsserver.Drivers{
		EventBridge: cloud.EventBridge, SecretsManager: cloud.SecretsManager, AccountID: "123456789012", Region: "us-east-1",
	}))
	t.Cleanup(ts.Close)

	eb := awseb.NewFromConfig(aws.Config{
		Region: "us-east-1", Credentials: sdkconfig.AWS("", "", "test", "test", "").Credentials, BaseEndpoint: aws.String(ts.URL),
	})
	ctx := context.Background()

	conn, err := eb.CreateConnection(ctx, &awseb.CreateConnectionInput{
		Name: aws.String("c"), AuthorizationType: ebtypes.ConnectionAuthorizationTypeApiKey,
		AuthParameters: &ebtypes.CreateConnectionAuthRequestParameters{
			ApiKeyAuthParameters: &ebtypes.CreateConnectionApiKeyAuthRequestParameters{ApiKeyName: aws.String("k"), ApiKeyValue: aws.String("v")},
		},
	})
	if err != nil {
		t.Fatalf("CreateConnection: %v", err)
	}

	dest, err := eb.CreateApiDestination(ctx, &awseb.CreateApiDestinationInput{
		Name: aws.String("d"), ConnectionArn: conn.ConnectionArn,
		InvocationEndpoint: aws.String(hook.URL), HttpMethod: ebtypes.ApiDestinationHttpMethodPost,
	})
	if err != nil {
		t.Fatalf("CreateApiDestination: %v", err)
	}

	if _, err := eb.PutRule(ctx, &awseb.PutRuleInput{Name: aws.String("r"), EventPattern: aws.String(`{"source":["app"]}`)}); err != nil {
		t.Fatalf("PutRule: %v", err)
	}

	if _, err := eb.PutTargets(ctx, &awseb.PutTargetsInput{
		Rule: aws.String("r"), Targets: []ebtypes.Target{{Id: aws.String("d"), Arn: dest.ApiDestinationArn}},
	}); err != nil {
		t.Fatalf("PutTargets: %v", err)
	}

	put := func(detailType string) {
		entries := make([]ebtypes.PutEventsRequestEntry, 10)
		for i := range entries {
			entries[i] = ebtypes.PutEventsRequestEntry{Source: aws.String("app"), DetailType: aws.String(detailType), Detail: aws.String(`{}`)}
		}

		if _, err := eb.PutEvents(ctx, &awseb.PutEventsInput{Entries: entries}); err != nil {
			t.Fatalf("PutEvents: %v", err)
		}
	}

	for range 10 {
		put(before)
	}

	for deadline := time.Now().Add(5 * time.Second); calls.Load() == 0; time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the API destination endpoint was not called")
		}
	}

	closed := make(chan error, 1)

	go func() { closed <- cloud.Close() }()

	select {
	case err := <-closed:
		if err != nil {
			t.Fatalf("Close: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Close did not return: a delivery outlived it")
	}

	for deadline := time.Now().Add(time.Second); open.Load() > 0; time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("%d API destination calls still open a second after Close", open.Load())
		}
	}

	put(after)
	time.Sleep(200 * time.Millisecond)

	// A canceled call that was already sent may be read by the endpoint only
	// now, so the count may still grow, but not past the calls in flight.
	if n := late.Load(); n > 0 {
		t.Fatalf("%d API destination calls for events put after Close", n)
	}

	if n := calls.Load(); n > inFlight {
		t.Fatalf("%d API destination calls, want at most the %d in flight: Close did not drop the queue", n, inFlight)
	}
}
