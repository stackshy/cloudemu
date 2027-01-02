package aws_test

import (
	"context"
	"encoding/json"
	"slices"
	"testing"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/settle"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
	"github.com/stackshy/cloudemu/v2/providers/aws"
	ctdriver "github.com/stackshy/cloudemu/v2/services/cloudtrail/driver"
	"github.com/stackshy/cloudemu/v2/services/servicequotas/driver"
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

	if _, err := p.ServiceQuotas.RequestServiceQuotaIncrease(t.Context(), "ec2", ec2StandardQuota, 10); err != nil {
		t.Fatalf("RequestIncrease: %v", err)
	}

	if got := drain(); len(got) != 0 {
		t.Fatalf("CloudTrail events reached EventBridge without a logging trail: %+v", got)
	}

	startTrail(t, p)

	cr, err := p.ServiceQuotas.RequestServiceQuotaIncrease(t.Context(), "ec2", ec2StandardQuota, 20)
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
		d["requestId"] != cr.ID || d["newStatus"] != string(driver.StatusApproved) || d["newQuotaValue"] != "20.0" {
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

	cr, err := p.ServiceQuotas.RequestServiceQuotaIncrease(t.Context(), "ec2", ec2StandardQuota, 10)
	if err != nil {
		t.Fatalf("RequestIncrease: %v", err)
	}

	if got, _ := p.ServiceQuotas.GetRequestedServiceQuotaChange(t.Context(), cr.ID); got.Status != driver.StatusPending {
		t.Fatalf("status = %s, want PENDING during the review", got.Status)
	}

	clock.Advance(settle.DefaultQuotaReviewSettle)

	for _, tk := range p.Tickables() {
		tk.Tick(t.Context(), clock.Now())
	}

	if got := drain(); len(got) != 1 {
		t.Fatalf("the ticker published %d events, want 1", len(got))
	}
}

func TestServiceQuotasSnapshotted(t *testing.T) {
	ctx := context.Background()
	src := aws.New()

	if _, err := src.ServiceQuotas.RequestServiceQuotaIncrease(t.Context(), "ec2", ec2StandardQuota, 10); err != nil {
		t.Fatalf("RequestIncrease: %v", err)
	}

	_, regional, err := snapshot.Discover(src)
	if err != nil {
		t.Fatalf("Discover: %v", err)
	}

	snap, ok := regional["servicequotas"]
	if !ok {
		t.Fatal("servicequotas is not part of the regional snapshot")
	}

	seg, err := snapshottest.Take(ctx, snap, snapshot.Options{})
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}

	dst := aws.New()

	services, err := dst.SnapshotServices()
	if err != nil {
		t.Fatalf("SnapshotServices: %v", err)
	}

	if err := services["servicequotas"].Restore(ctx, seg); err != nil {
		t.Fatalf("Restore: %v", err)
	}

	q, err := dst.ServiceQuotas.GetServiceQuota(ctx, "ec2", ec2StandardQuota)
	if err != nil || q.Value != 10 {
		t.Fatalf("restored value = %v (%v), want 10", q.Value, err)
	}
}

// opNames records the operation of each Service Quotas call an interceptor
// such as the recorder or a chaos rule sees.
type opNames struct{ seen []string }

func (o *opNames) Intercept(ctx context.Context, c *config.Call, next func(context.Context) error) error {
	if c.Op.Service == "servicequotas" {
		o.seen = append(o.seen, c.Op.Operation)
	}

	return next(ctx)
}

// TestServiceQuotasOptionalInterfacesAreIntercepted proves the wired service has
// every optional interface, and that their calls go through the chain under the
// name of the AWS operation.
func TestServiceQuotasOptionalInterfacesAreIntercepted(t *testing.T) {
	ctx := t.Context()
	ops := &opNames{}

	var sq driver.ServiceQuotas = aws.New(config.WithInterceptors(ops)).ServiceQuotas

	full, ok := sq.(interface {
		driver.ServiceLister
		driver.ContextGetter
		driver.QuotaPager
		driver.IncreaseRequester
		driver.SupportCaseCreator
		driver.HistoryPager
		driver.Tagger
		driver.RequestTemplate
	})
	if !ok {
		t.Fatalf("%T lacks an optional interface", sq)
	}

	desired := 64.0

	_, err := full.RequestServiceQuotaIncreaseWithOptions(ctx,
		&driver.IncreaseInput{ServiceCode: "ec2", QuotaCode: ec2StandardQuota, DesiredValue: &desired})
	if err != nil {
		t.Fatalf("RequestServiceQuotaIncreaseWithOptions: %v", err)
	}

	if _, err = full.GetServiceQuotaForContext(ctx, &driver.GetQuotaInput{ServiceCode: "ec2", QuotaCode: ec2StandardQuota}); err != nil {
		t.Fatalf("GetServiceQuotaForContext: %v", err)
	}

	if _, _, err = full.ListServiceQuotasPage(ctx, &driver.ListQuotasInput{ServiceCode: "ec2"}); err != nil {
		t.Fatalf("ListServiceQuotasPage: %v", err)
	}

	if _, _, err = full.ListAWSDefaultServiceQuotasPage(ctx, &driver.ListQuotasInput{ServiceCode: "ec2"}); err != nil {
		t.Fatalf("ListAWSDefaultServiceQuotasPage: %v", err)
	}

	if _, _, err = full.ListRequestedServiceQuotaChangeHistoryPage(ctx, &driver.HistoryInput{}); err != nil {
		t.Fatalf("ListRequestedServiceQuotaChangeHistoryPage: %v", err)
	}

	want := []string{
		"RequestServiceQuotaIncrease", "GetServiceQuota", "ListServiceQuotas", "ListAWSDefaultServiceQuotas",
		"ListRequestedServiceQuotaChangeHistory",
	}
	if !slices.Equal(ops.seen, want) {
		t.Fatalf("operations = %v, want %v", ops.seen, want)
	}
}
