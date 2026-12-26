package servicequotas_test

import (
	"context"
	"errors"
	"net/http/httptest"
	"reflect"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	awsconfig "github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/credentials"
	sq "github.com/aws/aws-sdk-go-v2/service/servicequotas"
	sqtypes "github.com/aws/aws-sdk-go-v2/service/servicequotas/types"

	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
	awsprovider "github.com/stackshy/cloudemu/v2/providers/aws"
	awsserver "github.com/stackshy/cloudemu/v2/server/aws"
)

// newServiceQuotasClient returns a real Service Quotas SDK client of a server
// over a new AWS provider.
func newServiceQuotasClient(t *testing.T) *sq.Client {
	t.Helper()

	return clientFor(t, awsprovider.New())
}

// clientFor returns a real SDK client of a server over p, so a test can prepare
// or restore the provider first.
func clientFor(t *testing.T, p *awsprovider.Provider) *sq.Client {
	t.Helper()

	ts := httptest.NewServer(awsserver.NewFromProvider(p))
	t.Cleanup(ts.Close)

	cfg, err := awsconfig.LoadDefaultConfig(context.Background(),
		awsconfig.WithRegion("us-east-1"),
		awsconfig.WithCredentialsProvider(credentials.NewStaticCredentialsProvider("test", "test", "")),
	)
	if err != nil {
		t.Fatalf("aws config: %v", err)
	}

	return sq.NewFromConfig(cfg, func(o *sq.Options) { o.BaseEndpoint = aws.String(ts.URL) })
}

func TestSDKListServiceQuotas(t *testing.T) {
	ctx := context.Background()
	c := newServiceQuotasClient(t)

	out, err := c.ListServiceQuotas(ctx, &sq.ListServiceQuotasInput{ServiceCode: aws.String("vpc")})
	if err != nil {
		t.Fatalf("ListServiceQuotas: %v", err)
	}

	// The seeded VPC set has three quotas (VPCs, Subnets, security groups).
	if len(out.Quotas) != 3 {
		t.Fatalf("ListServiceQuotas returned %d quotas, want 3", len(out.Quotas))
	}

	var foundVPCs bool

	for _, q := range out.Quotas {
		if aws.ToString(q.QuotaCode) == "L-F678F1CE" {
			foundVPCs = true

			if aws.ToFloat64(q.Value) != 5 {
				t.Fatalf("VPCs per Region value = %v, want 5", aws.ToFloat64(q.Value))
			}

			if aws.ToString(q.QuotaArn) == "" {
				t.Fatal("VPCs per Region quota has empty QuotaArn")
			}
		}
	}

	if !foundVPCs {
		t.Fatalf("VPCs per Region quota (L-F678F1CE) missing from %+v", out.Quotas)
	}
}

func TestSDKGetServiceQuota(t *testing.T) {
	ctx := context.Background()
	c := newServiceQuotasClient(t)

	out, err := c.GetServiceQuota(ctx, &sq.GetServiceQuotaInput{
		ServiceCode: aws.String("lambda"),
		QuotaCode:   aws.String("L-B99A9384"),
	})
	if err != nil {
		t.Fatalf("GetServiceQuota: %v", err)
	}

	if aws.ToString(out.Quota.QuotaName) != "Concurrent executions" {
		t.Fatalf("QuotaName = %q, want Concurrent executions", aws.ToString(out.Quota.QuotaName))
	}

	if aws.ToFloat64(out.Quota.Value) != 1000 {
		t.Fatalf("Value = %v, want 1000", aws.ToFloat64(out.Quota.Value))
	}

	if !out.Quota.Adjustable {
		t.Fatal("Lambda concurrent executions should be Adjustable")
	}
}

func TestSDKGetAWSDefaultServiceQuota(t *testing.T) {
	ctx := context.Background()
	c := newServiceQuotasClient(t)

	out, err := c.GetAWSDefaultServiceQuota(ctx, &sq.GetAWSDefaultServiceQuotaInput{
		ServiceCode: aws.String("s3"),
		QuotaCode:   aws.String("L-DC2B2D3D"),
	})
	if err != nil {
		t.Fatalf("GetAWSDefaultServiceQuota: %v", err)
	}

	if aws.ToFloat64(out.Quota.Value) != 100 {
		t.Fatalf("default S3 buckets value = %v, want 100", aws.ToFloat64(out.Quota.Value))
	}
}

// s3BucketsValue finds the S3 general-purpose buckets quota (L-DC2B2D3D) in a
// list response and returns its value, failing if it is absent.
func s3BucketsValue(t *testing.T, quotas []sqtypes.ServiceQuota) float64 {
	t.Helper()

	for i := range quotas {
		if aws.ToString(quotas[i].QuotaCode) == "L-DC2B2D3D" {
			return aws.ToFloat64(quotas[i].Value)
		}
	}

	t.Fatalf("S3 buckets quota (L-DC2B2D3D) missing from %+v", quotas)

	return 0
}

// TestSDKListAWSDefaultServiceQuotas proves ListAWSDefaultServiceQuotas reports
// AWS defaults and ignores an applied override, while ListServiceQuotas reflects
// the override. Routing the defaults list to the applied-values path would make
// this fail.
func TestSDKListAWSDefaultServiceQuotas(t *testing.T) {
	ctx := context.Background()

	p := awsprovider.New()
	if err := p.ServiceQuotas.SetQuotaValue("s3", "L-DC2B2D3D", 999); err != nil {
		t.Fatalf("SetQuotaValue: %v", err)
	}

	c := clientFor(t, p)

	defOut, err := c.ListAWSDefaultServiceQuotas(ctx, &sq.ListAWSDefaultServiceQuotasInput{
		ServiceCode: aws.String("s3"),
	})
	if err != nil {
		t.Fatalf("ListAWSDefaultServiceQuotas: %v", err)
	}

	if got := s3BucketsValue(t, defOut.Quotas); got != 100 {
		t.Fatalf("defaults list S3 buckets = %v, want 100 (override must be ignored)", got)
	}

	appliedOut, err := c.ListServiceQuotas(ctx, &sq.ListServiceQuotasInput{ServiceCode: aws.String("s3")})
	if err != nil {
		t.Fatalf("ListServiceQuotas: %v", err)
	}

	if got := s3BucketsValue(t, appliedOut.Quotas); got != 999 {
		t.Fatalf("applied list S3 buckets = %v, want 999 (override applied)", got)
	}
}

func TestSDKRequestIncreaseAndHistory(t *testing.T) {
	ctx := context.Background()
	c := newServiceQuotasClient(t)

	reqOut, err := c.RequestServiceQuotaIncrease(ctx, &sq.RequestServiceQuotaIncreaseInput{
		ServiceCode:  aws.String("ec2"),
		QuotaCode:    aws.String("L-1216C47A"),
		DesiredValue: aws.Float64(64),
	})
	if err != nil {
		t.Fatalf("RequestServiceQuotaIncrease: %v", err)
	}

	if aws.ToFloat64(reqOut.RequestedQuota.DesiredValue) != 64 {
		t.Fatalf("DesiredValue = %v, want 64", aws.ToFloat64(reqOut.RequestedQuota.DesiredValue))
	}

	if aws.ToString(reqOut.RequestedQuota.Id) == "" {
		t.Fatal("requested quota has empty Id")
	}

	if reqOut.RequestedQuota.Created == nil {
		t.Fatal("requested quota has nil Created timestamp")
	}

	histOut, err := c.ListRequestedServiceQuotaChangeHistory(ctx,
		&sq.ListRequestedServiceQuotaChangeHistoryInput{ServiceCode: aws.String("ec2")})
	if err != nil {
		t.Fatalf("ListRequestedServiceQuotaChangeHistory: %v", err)
	}

	if len(histOut.RequestedQuotas) != 1 {
		t.Fatalf("history has %d entries, want 1", len(histOut.RequestedQuotas))
	}

	if aws.ToString(histOut.RequestedQuotas[0].Id) != aws.ToString(reqOut.RequestedQuota.Id) {
		t.Fatalf("history entry Id = %q, want %q",
			aws.ToString(histOut.RequestedQuotas[0].Id), aws.ToString(reqOut.RequestedQuota.Id))
	}
}

// TestSDKQuotaRequestAfterRestore proves an increase request reads back the same
// from a provider restored from a snapshot, and that a missing request answers
// NoSuchResourceException.
func TestSDKQuotaRequestAfterRestore(t *testing.T) {
	ctx := t.Context()
	src, dst := awsprovider.New(), awsprovider.New()

	made, err := clientFor(t, src).RequestServiceQuotaIncrease(ctx, &sq.RequestServiceQuotaIncreaseInput{
		ServiceCode: aws.String("vpc"), QuotaCode: aws.String("L-F678F1CE"), DesiredValue: aws.Float64(12),
	})
	if err != nil {
		t.Fatalf("RequestServiceQuotaIncrease: %v", err)
	}

	seg, err := snapshottest.Take(ctx, src.ServiceQuotas, snapshot.Options{})
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}

	if err := dst.ServiceQuotas.Restore(ctx, seg); err != nil {
		t.Fatalf("Restore: %v", err)
	}

	c := clientFor(t, dst)

	got, err := c.GetRequestedServiceQuotaChange(ctx, &sq.GetRequestedServiceQuotaChangeInput{RequestId: made.RequestedQuota.Id})
	if err != nil {
		t.Fatalf("GetRequestedServiceQuotaChange: %v", err)
	}

	if !reflect.DeepEqual(got.RequestedQuota, made.RequestedQuota) {
		t.Fatalf("restored request = %+v, want %+v", got.RequestedQuota, made.RequestedQuota)
	}

	var missing *sqtypes.NoSuchResourceException

	if _, err := c.GetRequestedServiceQuotaChange(ctx, &sq.GetRequestedServiceQuotaChangeInput{
		RequestId: aws.String("missing"),
	}); !errors.As(err, &missing) {
		t.Fatalf("missing request: err = %v, want NoSuchResourceException", err)
	}
}
