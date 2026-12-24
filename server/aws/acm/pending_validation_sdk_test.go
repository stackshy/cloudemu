package acm_test

import (
	"context"
	"errors"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	awsconfig "github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/credentials"
	awsacm "github.com/aws/aws-sdk-go-v2/service/acm"
	acmtypes "github.com/aws/aws-sdk-go-v2/service/acm/types"

	"github.com/stackshy/cloudemu/v2"
	cloudconfig "github.com/stackshy/cloudemu/v2/config"
	awsserver "github.com/stackshy/cloudemu/v2/server/aws"
)

func newPendingClient(t *testing.T) (*awsacm.Client, *cloudconfig.FakeClock) {
	t.Helper()

	fc := cloudconfig.NewFakeClock(time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC))
	cloud := cloudemu.NewAWS(cloudconfig.WithClock(fc), cloudconfig.WithAsyncSettle())
	ts := httptest.NewServer(awsserver.New(awsserver.Drivers{ACM: cloud.ACM}))
	t.Cleanup(ts.Close)

	cfg, err := awsconfig.LoadDefaultConfig(context.Background(),
		awsconfig.WithRegion("us-east-1"),
		awsconfig.WithCredentialsProvider(credentials.NewStaticCredentialsProvider("test", "test", "")))
	if err != nil {
		t.Fatalf("aws config: %v", err)
	}

	return awsacm.NewFromConfig(cfg, func(o *awsacm.Options) { o.BaseEndpoint = aws.String(ts.URL) }), fc
}

func TestSDKPendingCertificateRequestInProgress(t *testing.T) {
	ctx := context.Background()
	c, fc := newPendingClient(t)

	req, err := c.RequestCertificate(ctx, &awsacm.RequestCertificateInput{DomainName: aws.String("example.com")})
	if err != nil {
		t.Fatalf("RequestCertificate: %v", err)
	}

	var inProgress *acmtypes.RequestInProgressException

	_, err = c.GetCertificate(ctx, &awsacm.GetCertificateInput{CertificateArn: req.CertificateArn})
	if !errors.As(err, &inProgress) {
		t.Fatalf("GetCertificate while pending: %v, want RequestInProgressException", err)
	}

	_, err = c.RenewCertificate(ctx, &awsacm.RenewCertificateInput{CertificateArn: req.CertificateArn})
	if !errors.As(err, &inProgress) {
		t.Fatalf("RenewCertificate while pending: %v, want RequestInProgressException", err)
	}

	fc.Advance(3 * time.Second) // past DefaultCertificateSettle (2s)

	if _, err = c.GetCertificate(ctx, &awsacm.GetCertificateInput{CertificateArn: req.CertificateArn}); err != nil {
		t.Fatalf("GetCertificate once issued: %v", err)
	}
}

func TestSDKResendValidationEmail(t *testing.T) {
	ctx := context.Background()
	c, fc := newPendingClient(t)

	req, err := c.RequestCertificate(ctx, &awsacm.RequestCertificateInput{
		DomainName: aws.String("www.example.com"), ValidationMethod: acmtypes.ValidationMethodEmail,
	})
	if err != nil {
		t.Fatalf("RequestCertificate: %v", err)
	}

	resend := func(domain, validationDomain string) error {
		_, err := c.ResendValidationEmail(ctx, &awsacm.ResendValidationEmailInput{
			CertificateArn: req.CertificateArn, Domain: aws.String(domain), ValidationDomain: aws.String(validationDomain),
		})

		return err
	}

	if err := resend("www.example.com", "example.com"); err != nil {
		t.Fatalf("resend while pending: %v", err)
	}

	var badDomain *acmtypes.InvalidDomainValidationOptionsException
	if err := resend("other.org", "other.org"); !errors.As(err, &badDomain) {
		t.Fatalf("foreign Domain: %v, want InvalidDomainValidationOptionsException", err)
	}

	if err := resend("www.example.com", "other.org"); !errors.As(err, &badDomain) {
		t.Fatalf("foreign ValidationDomain: %v, want InvalidDomainValidationOptionsException", err)
	}

	assertAPIErrorCode(t, resend("www.example.com", ""), "ValidationException")

	fc.Advance(3 * time.Second) // past DefaultCertificateSettle (2s)

	var badState *acmtypes.InvalidStateException
	if err := resend("www.example.com", "example.com"); !errors.As(err, &badState) {
		t.Fatalf("resend once issued: %v, want InvalidStateException", err)
	}
}
