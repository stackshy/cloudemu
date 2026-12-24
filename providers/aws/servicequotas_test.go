package aws_test

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/features/quota"
	"github.com/stackshy/cloudemu/v2/internal/settle"
	"github.com/stackshy/cloudemu/v2/providers/aws"
	ctdriver "github.com/stackshy/cloudemu/v2/services/cloudtrail/driver"
)

const (
	quotaStatusPattern = `{"source":["aws.servicequotas"],"detail-type":["AWS Service Event via CloudTrail"],` +
		`"detail":{"eventSource":["servicequotas.amazonaws.com"],"eventName":["UpdateServiceQuotaIncreaseRequestStatus"]}}`
	ec2StandardQuota = "L-1216C47A"
)

func startTrail(t *testing.T, p *aws.Provider) {
	t.Helper()

	ctx := context.Background()

	if err := p.S3.CreateBucket(ctx, "trail-logs"); err != nil {
		t.Fatalf("CreateBucket: %v", err)
	}

	if _, err := p.CloudTrail.CreateTrail(ctx, ctdriver.CreateTrailInput{Name: "main", S3BucketName: "trail-logs"}); err != nil {
		t.Fatalf("CreateTrail: %v", err)
	}

	if err := p.CloudTrail.StartLogging(ctx, "main"); err != nil {
		t.Fatalf("StartLogging: %v", err)
	}
}

func TestServiceQuotasStatusChangeEvent(t *testing.T) {
	p := aws.New()
	drain := captureEvents(t, p, quotaStatusPattern)

	if _, err := p.ServiceQuotas.RequestIncrease("ec2", ec2StandardQuota, 10); err != nil {
		t.Fatalf("RequestIncrease: %v", err)
	}

	if got := drain(); len(got) != 0 {
		t.Fatalf("CloudTrail events reached EventBridge without a logging trail: %+v", got)
	}

	startTrail(t, p)

	cr, err := p.ServiceQuotas.RequestIncrease("ec2", ec2StandardQuota, 20)
	if err != nil {
		t.Fatalf("RequestIncrease: %v", err)
	}

	got := drain()
	if len(got) != 1 {
		t.Fatalf("got %d events, want 1", len(got))
	}

	var detail struct {
		EventType           string            `json:"eventType"`
		AwsRegion           string            `json:"awsRegion"`
		ServiceEventDetails map[string]string `json:"serviceEventDetails"`
	}
	if err := json.Unmarshal(got[0].Detail, &detail); err != nil {
		t.Fatalf("detail: %v", err)
	}

	d := detail.ServiceEventDetails
	if detail.EventType != "AwsServiceEvent" || detail.AwsRegion != p.Region ||
		d["requestId"] != cr.ID || d["newStatus"] != quota.StatusApproved || d["newQuotaValue"] != "20.0" {
		t.Fatalf("unexpected detail: %s", got[0].Detail)
	}

	// The event history has both changes: it does not need a trail.
	events, _, err := p.CloudTrail.LookupEvents(context.Background(), ctdriver.LookupInput{})
	if err != nil {
		t.Fatalf("LookupEvents: %v", err)
	}

	recorded := 0

	for i := range events {
		if events[i].EventName == "UpdateServiceQuotaIncreaseRequestStatus" {
			recorded++
		}
	}

	if recorded != 2 {
		t.Fatalf("event history has %d status changes, want 2", recorded)
	}
}

func TestServiceQuotasAsyncSettle(t *testing.T) {
	clock := config.NewFakeClock(time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC))
	p := aws.New(config.WithClock(clock), config.WithAsyncSettle())
	startTrail(t, p)

	drain := captureEvents(t, p, quotaStatusPattern)

	cr, err := p.ServiceQuotas.RequestIncrease("ec2", ec2StandardQuota, 10)
	if err != nil {
		t.Fatalf("RequestIncrease: %v", err)
	}

	if got, _ := p.ServiceQuotas.ChangeRequestByID(cr.ID); got.Status != quota.StatusPending {
		t.Fatalf("status = %s, want PENDING during the review", got.Status)
	}

	clock.Advance(settle.DefaultQuotaReviewSettle)

	for _, tk := range p.Tickables() {
		tk.Tick(clock.Now())
	}

	if got := drain(); len(got) != 1 {
		t.Fatalf("the ticker published %d events, want 1", len(got))
	}
}

func TestServiceQuotasSnapshotted(t *testing.T) {
	ctx := context.Background()
	src := aws.New()

	if _, err := src.ServiceQuotas.RequestIncrease("ec2", ec2StandardQuota, 10); err != nil {
		t.Fatalf("RequestIncrease: %v", err)
	}

	snap, ok := src.RegionalSnapshotServices()["servicequotas"]
	if !ok {
		t.Fatal("servicequotas is not part of the regional snapshot")
	}

	raw, err := snap.Snapshot(ctx, false)
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}

	dst := aws.New()
	if err := dst.SnapshotServices()["servicequotas"].Restore(ctx, raw); err != nil {
		t.Fatalf("Restore: %v", err)
	}

	q, err := dst.ServiceQuotas.Get("ec2", ec2StandardQuota)
	if err != nil || q.Value != 10 {
		t.Fatalf("restored value = %v (%v), want 10", q.Value, err)
	}
}
