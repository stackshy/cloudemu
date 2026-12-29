package loadbalancer_test

import (
	"context"
	"net/http/httptest"
	"testing"
	"time"

	gcpcompute "cloud.google.com/go/compute/apiv1"
	computepb "cloud.google.com/go/compute/apiv1/computepb"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/sdkconfig"
	gcpserver "github.com/stackshy/cloudemu/v2/server/gcp"
)

// TestCreationTimestampFollowsProviderClock: health checks, backend buckets,
// backend services and forwarding rules read back the provider clock's time
// at insert, not the wall clock.
func TestCreationTimestampFollowsProviderClock(t *testing.T) {
	fc := config.NewFakeClock(time.Date(2024, 3, 4, 5, 6, 7, 0, time.UTC))
	cloudP := cloudemu.NewGCP(config.WithGCPProjects(testProject), config.WithClock(fc))
	ts := httptest.NewServer(gcpserver.New(gcpserver.Drivers{LB: cloudP.LB, Compute: cloudP.GCE, Clock: fc, Operations: cloudP.Operations}))
	t.Cleanup(ts.Close)

	ctx := context.Background()
	opts := sdkconfig.GCP(ts.URL, ts.Client(), "")

	hc, err := gcpcompute.NewHealthChecksRESTClient(ctx, opts...)
	noErr(t, err)
	t.Cleanup(func() { _ = hc.Close() })

	bb, err := gcpcompute.NewBackendBucketsRESTClient(ctx, opts...)
	noErr(t, err)
	t.Cleanup(func() { _ = bb.Close() })

	bs, err := gcpcompute.NewBackendServicesRESTClient(ctx, opts...)
	noErr(t, err)
	t.Cleanup(func() { _ = bs.Close() })

	fr, err := gcpcompute.NewGlobalForwardingRulesRESTClient(ctx, opts...)
	noErr(t, err)
	t.Cleanup(func() { _ = fr.Close() })

	op, err := hc.Insert(ctx, &computepb.InsertHealthCheckRequest{Project: testProject, HealthCheckResource: &computepb.HealthCheck{
		Name: ptrStr("clock-hc"), Type: ptrStr("HTTP"), HttpHealthCheck: &computepb.HTTPHealthCheck{Port: ptrI32(80)},
	}})
	opDone(ctx, t, op, err)

	fc.Advance(time.Hour)
	noErr(t, cloudP.GCS.CreateBucket(ctx, "some-bucket"))

	op, err = bb.Insert(ctx, &computepb.InsertBackendBucketRequest{Project: testProject, BackendBucketResource: &computepb.BackendBucket{
		Name: ptrStr("clock-bb"), BucketName: ptrStr("some-bucket"),
	}})
	opDone(ctx, t, op, err)

	fc.Advance(time.Hour)

	op, err = bs.Insert(ctx, &computepb.InsertBackendServiceRequest{Project: testProject, BackendServiceResource: &computepb.BackendService{
		Name: ptrStr("clock-bs"), Protocol: ptrStr("HTTP"),
	}})
	opDone(ctx, t, op, err)

	fc.Advance(time.Hour)

	op, err = fr.Insert(ctx, &computepb.InsertGlobalForwardingRuleRequest{Project: testProject, ForwardingRuleResource: &computepb.ForwardingRule{
		Name: ptrStr("clock-fr"), IPProtocol: ptrStr("TCP"), PortRange: ptrStr("443"),
	}})
	opDone(ctx, t, op, err)

	fc.Advance(time.Hour)

	gotHC, err := hc.Get(ctx, &computepb.GetHealthCheckRequest{Project: testProject, HealthCheck: "clock-hc"})
	noErr(t, err)
	wantStamp(t, "health check", gotHC.GetCreationTimestamp(), "2024-03-04T05:06:07Z")

	gotBB, err := bb.Get(ctx, &computepb.GetBackendBucketRequest{Project: testProject, BackendBucket: "clock-bb"})
	noErr(t, err)
	wantStamp(t, "backend bucket", gotBB.GetCreationTimestamp(), "2024-03-04T06:06:07Z")

	gotBS, err := bs.Get(ctx, &computepb.GetBackendServiceRequest{Project: testProject, BackendService: "clock-bs"})
	noErr(t, err)
	wantStamp(t, "backend service", gotBS.GetCreationTimestamp(), "2024-03-04T07:06:07Z")

	gotFR, err := fr.Get(ctx, &computepb.GetGlobalForwardingRuleRequest{Project: testProject, ForwardingRule: "clock-fr"})
	noErr(t, err)
	wantStamp(t, "forwarding rule", gotFR.GetCreationTimestamp(), "2024-03-04T08:06:07Z")
}

func noErr(t *testing.T, err error) {
	t.Helper()

	if err != nil {
		t.Fatal(err)
	}
}

func opDone(ctx context.Context, t *testing.T, op *gcpcompute.Operation, err error) {
	t.Helper()
	noErr(t, err)
	noErr(t, op.Wait(ctx))
}

func wantStamp(t *testing.T, what, got, want string) {
	t.Helper()

	if got != want {
		t.Errorf("%s creationTimestamp = %q, want %q", what, got, want)
	}
}
