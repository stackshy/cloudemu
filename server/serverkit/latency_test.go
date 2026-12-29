package serverkit

import (
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"cloud.google.com/go/bigtable"
	"cloud.google.com/go/storage"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/to"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/resources/armresources"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/features/intercept"
	"github.com/stackshy/cloudemu/v2/internal/sdkconfig"
)

// TestLatencyDelaysProviderRequestsNotAdmin is the regression guard for the
// --latency no-op bug: with a latency configured, an emulated provider request
// must be delayed by at least that duration on the wire path, while an admin
// control-plane request (/_cloudemu/health) must NOT be. Latency simulation is
// for the emulated cloud APIs, not the control plane.
func TestLatencyDelaysProviderRequestsNotAdmin(t *testing.T) {
	const latency = 40 * time.Millisecond

	app := newTestApp(t, Config{
		Providers: []string{"aws"},
		Host:      "127.0.0.1",
		Ports:     map[string]string{"aws": "0"},
		Admin:     true,
		Latency:   latency,
		Out:       io.Discard,
	})

	srv := httptest.NewServer(app.handlerFor(app.backends["aws"], app.seedFor("aws")))
	defer srv.Close()

	// A real round-trip to a provider endpoint must be delayed by >= latency.
	start := time.Now()
	resp, err := http.Get(srv.URL + "/")
	if err != nil {
		t.Fatalf("provider request: %v", err)
	}
	_ = resp.Body.Close()

	if elapsed := time.Since(start); elapsed < latency {
		t.Fatalf("provider request took %v, want >= %v (latency not applied on the wire path)", elapsed, latency)
	}

	// The admin control plane must be answered without the latency delay.
	start = time.Now()
	resp, err = http.Get(srv.URL + "/_cloudemu/health")
	if err != nil {
		t.Fatalf("admin request: %v", err)
	}
	_ = resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		t.Fatalf("admin health status = %d, want 200", resp.StatusCode)
	}

	if elapsed := time.Since(start); elapsed >= latency {
		t.Fatalf("admin health took %v, want < %v (control plane must not be delayed)", elapsed, latency)
	}
}

// TestLatencyZeroAddsNoDelay asserts the middleware is a true no-op when latency
// is unset: the handler is returned unchanged, so there is zero overhead on the
// hot path.
func TestLatencyZeroAddsNoDelay(t *testing.T) {
	app := newTestApp(t, Config{
		Providers: []string{"aws"},
		Host:      "127.0.0.1",
		Ports:     map[string]string{"aws": "0"},
		Out:       io.Discard,
	})

	srv := httptest.NewServer(app.backends["aws"])
	defer srv.Close()

	start := time.Now()
	resp, err := http.Get(srv.URL + "/")
	if err != nil {
		t.Fatalf("provider request: %v", err)
	}
	_ = resp.Body.Close()

	if elapsed := time.Since(start); elapsed >= 25*time.Millisecond {
		t.Fatalf("provider request took %v with latency=0; want no added delay", elapsed)
	}
}

// countedLatency is a --latency no other timer uses, so countingClock can tell
// its waits apart.
const countedLatency = 1234567 * time.Millisecond

// countingClock counts the waits for countedLatency. After fires at once, so
// one wait and two cannot be told apart by time.
type countingClock struct {
	*config.FakeClock

	waits atomic.Int64
}

func (c *countingClock) After(d time.Duration) <-chan time.Time {
	if d == countedLatency {
		c.waits.Add(1)
	}

	return c.FakeClock.After(d)
}

// callCounter counts the driver calls that reach the interceptors.
type callCounter struct{ calls atomic.Int64 }

func (c *callCounter) Intercept(ctx context.Context, _ *config.Call, next func(context.Context) error) error {
	c.calls.Add(1)

	return next(ctx)
}

// latencyApp is an App with a latency whose waits and driver calls are
// counted.
type latencyApp struct {
	*App

	clock *countingClock
	calls *callCounter
}

func newLatencyApp(t *testing.T, provider string) *latencyApp {
	t.Helper()

	l := &latencyApp{clock: &countingClock{FakeClock: config.NewFakeClock(time.Now())}, calls: &callCounter{}}
	l.App = newTestApp(t, Config{
		Providers:   []string{provider},
		Host:        "127.0.0.1",
		Ports:       map[string]string{provider: "0"},
		Admin:       true,
		Latency:     countedLatency,
		GCPGRPCPort: "0",
		BaseOptions: []config.Option{config.WithClock(l.clock), config.WithInterceptors(l.calls), config.WithProjectID("cloudemu-local")},

		AzureSubscriptions: []string{"00000000-0000-0000-0000-000000000000"},
	})

	return l
}

// counts runs fn and returns the waits and driver calls it made.
func (l *latencyApp) counts(fn func()) (waits, calls int64) {
	w, c := l.clock.waits.Load(), l.calls.calls.Load()

	fn()

	return l.clock.waits.Load() - w, l.calls.calls.Load() - c
}

func (l *latencyApp) wantOneWait(t *testing.T, what string, fn func()) {
	t.Helper()

	if waits, _ := l.counts(fn); waits != 1 {
		t.Errorf("%s waited %d times, want once", what, waits)
	}
}

func getStatus(t *testing.T, hc *http.Client, url string) int {
	t.Helper()

	resp, err := hc.Get(url)
	if err != nil {
		t.Fatalf("GET %s: %v", url, err)
	}

	_ = resp.Body.Close()

	return resp.StatusCode
}

// TestLatencyWaitsOncePerAWSRequest: a request waits once however many driver
// calls it makes, and so do an error answer and a refused route. The
// /_cloudemu endpoints wait not at all, even those that call drivers.
func TestLatencyWaitsOncePerAWSRequest(t *testing.T) {
	app := newLatencyApp(t, "aws")

	srv := httptest.NewServer(app.handlerFor(app.backends["aws"], app.seedFor("aws")))
	defer srv.Close()

	client := s3.NewFromConfig(sdkconfig.AWS(srv.URL, "us-east-1", "test", "test", ""), func(o *s3.Options) { o.UsePathStyle = true })

	app.wantOneWait(t, "CreateBucket", func() {
		if _, err := client.CreateBucket(t.Context(), &s3.CreateBucketInput{Bucket: to.Ptr("latency")}); err != nil {
			t.Fatal(err)
		}
	})

	waits, calls := app.counts(func() {
		_, err := client.PutObject(t.Context(), &s3.PutObjectInput{Bucket: to.Ptr("latency"), Key: to.Ptr("k"), Body: strings.NewReader("v")})
		if err != nil {
			t.Fatal(err)
		}
	})
	if waits != 1 || calls < 2 {
		t.Errorf("PutObject waited %d times over %d driver calls, want once over 2 or more", waits, calls)
	}

	app.wantOneWait(t, "HeadBucket on a missing bucket", func() {
		if _, err := client.HeadBucket(t.Context(), &s3.HeadBucketInput{Bucket: to.Ptr("latency-missing")}); err == nil {
			t.Fatal("HeadBucket on a missing bucket succeeded")
		}
	})

	waits, calls = app.counts(func() {
		for _, path := range []string{"health", "cost", "net/can-connect?from=i-1&to=i-2&port=80"} {
			getStatus(t, srv.Client(), srv.URL+"/_cloudemu/"+path)
		}
	})
	if waits != 0 || calls == 0 {
		t.Errorf("the control plane waited %d times over %d driver calls, want never over 1 or more", waits, calls)
	}
}

// TestLatencyWaitsOncePerGCPRequest covers GCS and a route no handler claims.
func TestLatencyWaitsOncePerGCPRequest(t *testing.T) {
	app := newLatencyApp(t, "gcp")

	srv := httptest.NewServer(app.handlerFor(app.backends["gcp"], app.seedFor("gcp")))
	defer srv.Close()

	client, err := storage.NewClient(t.Context(), sdkconfig.GCP(srv.URL+"/storage/v1/", srv.Client(), "")...)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()

	app.wantOneWait(t, "buckets.insert", func() {
		if err := client.Bucket("latency").Create(t.Context(), "cloudemu-local", nil); err != nil {
			t.Fatal(err)
		}
	})

	app.wantOneWait(t, "an unknown route", func() {
		if code := getStatus(t, srv.Client(), srv.URL+"/frob/v9/things"); code < http.StatusBadRequest {
			t.Fatalf("unknown route answered %d", code)
		}
	})
}

func TestLatencyWaitsOncePerAzureRequest(t *testing.T) {
	const sub = "00000000-0000-0000-0000-000000000000"

	app := newLatencyApp(t, "azure")

	srv := httptest.NewTLSServer(app.handlerFor(app.backends["azure"], app.seedFor("azure")))
	defer srv.Close()

	client, err := armresources.NewResourceGroupsClient(sub, sdkconfig.AzureCredential(), sdkconfig.AzureClientOptions(srv.URL, srv.Client()))
	if err != nil {
		t.Fatal(err)
	}

	app.wantOneWait(t, "resource group PUT", func() {
		if _, err := client.CreateOrUpdate(t.Context(), "latency", armresources.ResourceGroup{Location: to.Ptr("eastus")}, nil); err != nil {
			t.Fatal(err)
		}
	})
}

// TestLatencyWaitsOncePerGRPCCall drives the gRPC listener with the Bigtable
// admin client.
func TestLatencyWaitsOncePerGRPCCall(t *testing.T) {
	app := newLatencyApp(t, "gcp")

	servers, _, err := app.buildServers()
	if err != nil {
		t.Fatal(err)
	}

	ln, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}

	for _, s := range servers {
		if gs, ok := s.(*grpcServer); ok {
			go func() { _ = gs.srv.Serve(ln) }()

			t.Cleanup(func() { _ = gs.srv.Shutdown(context.Background()) })
		}
	}

	ia, err := bigtable.NewInstanceAdminClient(t.Context(), "cloudemu-local", sdkconfig.GCPGRPC(ln.Addr().String(), "")...)
	if err != nil {
		t.Fatal(err)
	}
	defer ia.Close()

	waits, calls := app.counts(func() {
		if _, err := ia.Instances(t.Context()); err != nil {
			t.Fatal(err)
		}
	})
	if waits != 1 || calls == 0 {
		t.Errorf("ListInstances waited %d times over %d driver calls, want once over 1 or more", waits, calls)
	}
}

// TestLatencyGRPCStream: a stream waits once when it opens and hands the
// marked ctx on; a canceled call ends without reaching its handler.
func TestLatencyGRPCStream(t *testing.T) {
	app := newLatencyApp(t, "gcp")
	ss := &fakeServerStream{ctx: t.Context(), p: &probe{gate: app.gate}}

	app.wantOneWait(t, "a stream", func() {
		err := app.latencyStream(nil, ss, &grpc.StreamServerInfo{}, func(_ any, ss grpc.ServerStream) error {
			if !intercept.Delayed(ss.Context()) {
				t.Error("the handler's ctx is not marked as delayed")
			}

			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	})

	app.App.clock = blockedClock{app.clock}

	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	ss.ctx = ctx

	err := app.latencyStream(nil, ss, &grpc.StreamServerInfo{}, func(any, grpc.ServerStream) error {
		t.Error("the handler ran for a canceled stream")

		return nil
	})
	if status.Code(err) != codes.Canceled {
		t.Errorf("canceled stream = %v, want Canceled", err)
	}

	_, err = app.latencyUnary(ctx, nil, &grpc.UnaryServerInfo{}, func(context.Context, any) (any, error) {
		t.Error("the handler ran for a canceled call")

		return struct{}{}, nil
	})
	if status.Code(err) != codes.Canceled {
		t.Errorf("canceled call = %v, want Canceled", err)
	}
}

// blockedClock never fires, so only a canceled ctx ends a wait on it.
type blockedClock struct{ config.Clock }

func (blockedClock) After(time.Duration) <-chan time.Time { return nil }
