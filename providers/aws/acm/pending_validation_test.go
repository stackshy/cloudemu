package acm_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/providers/aws/acm"
	"github.com/stackshy/cloudemu/v2/services/acm/driver"
)

const (
	settled = 3 * time.Second // past DefaultCertificateSettle (2s)

	// validation stands for the untagged InvalidArgument the server sends as ValidationException.
	validation = "ValidationException"
)

func newPendingMock(t *testing.T) (*acm.Mock, *config.FakeClock) {
	t.Helper()

	fc := config.NewFakeClock(time.Unix(0, 0))

	return acm.New(config.NewOptions(config.WithClock(fc), config.WithRegion("us-east-1"),
		config.WithAccountID("000000000000"), config.WithAsyncSettle())), fc
}

func requestCert(t *testing.T, m *acm.Mock, method string, domains ...string) string {
	t.Helper()

	arn, err := m.RequestCertificate(context.Background(), driver.RequestCertificateInput{
		DomainName: domains[0], SubjectAlternativeNames: domains[1:], ValidationMethod: method,
	})
	if err != nil {
		t.Fatalf("RequestCertificate: %v", err)
	}

	return arn
}

// assertException checks the ACM exception err carries; "" wants success.
func assertException(t *testing.T, err error, want string) {
	t.Helper()

	if want == "" {
		if err != nil {
			t.Fatalf("err = %v, want none", err)
		}

		return
	}

	got := ""

	var apiErr *driver.APIError
	if errors.As(err, &apiErr) {
		got = apiErr.Exception
	} else if cerrors.IsInvalidArgument(err) {
		got = validation
	}

	if got != want {
		t.Fatalf("err = %v, want %s", err, want)
	}
}

func TestPendingCertificateRequestInProgress(t *testing.T) {
	ctx := context.Background()
	m, fc := newPendingMock(t)
	arn := requestCert(t, m, driver.ValidationDNS, "example.com")
	before, _ := m.DescribeCertificate(ctx, arn)

	_, _, err := m.GetCertificate(ctx, arn)
	assertException(t, err, driver.ExRequestInProgress)
	assertException(t, m.RenewCertificate(ctx, arn), driver.ExRequestInProgress)

	if after, _ := m.DescribeCertificate(ctx, arn); after.Serial != before.Serial {
		t.Fatalf("refused renewal changed the serial from %s to %s", before.Serial, after.Serial)
	}

	fc.Advance(settled)

	_, _, err = m.GetCertificate(ctx, arn)
	assertException(t, err, "")
	assertException(t, m.RenewCertificate(ctx, arn), "")
}

func TestResendValidationEmailState(t *testing.T) {
	ctx := context.Background()
	m, fc := newPendingMock(t)
	arn := requestCert(t, m, driver.ValidationEmail, "www.example.com")

	resend := func() []error {
		return []error{
			m.ResendValidationEmail(ctx, arn),
			m.ResendValidationEmailFor(ctx, arn, "www.example.com", "example.com"),
		}
	}

	for _, err := range resend() {
		assertException(t, err, "")
	}

	fc.Advance(settled)

	for _, err := range resend() {
		assertException(t, err, driver.ExInvalidState)
	}

	if _, err := m.RevokeCertificate(ctx, arn, "SUPERSEDED"); err != nil {
		t.Fatalf("RevokeCertificate: %v", err)
	}

	for _, err := range resend() {
		assertException(t, err, driver.ExInvalidState)
	}
}

func TestResendValidationEmailDomains(t *testing.T) {
	m, _ := newPendingMock(t)
	arn := requestCert(t, m, driver.ValidationEmail, "site.sub.example.com", "*.example.net")

	tests := []struct {
		name, domain, validationDomain, want string
	}{
		{"same domain", "site.sub.example.com", "site.sub.example.com", ""},
		{"parent", "site.sub.example.com", "sub.example.com", ""},
		{"grandparent", "site.sub.example.com", "example.com", ""},
		{"letter case", "Site.Sub.Example.com", "EXAMPLE.com", ""},
		{"wildcard name, base domain", "*.example.net", "example.net", ""},
		{"wildcard name itself", "*.example.net", "*.example.net", ""},
		{"foreign domain", "other.org", "other.org", driver.ExInvalidDomainValidationOptions},
		{"parent not on the certificate", "example.com", "example.com", driver.ExInvalidDomainValidationOptions},
		{"foreign validation domain", "site.sub.example.com", "other.org", driver.ExInvalidDomainValidationOptions},
		{"subdomain as validation domain", "site.sub.example.com", "a.site.sub.example.com", driver.ExInvalidDomainValidationOptions},
		{"suffix without a label boundary", "site.sub.example.com", "ample.com", driver.ExInvalidDomainValidationOptions},
		{"no domain", "", "example.com", validation},
		{"no validation domain", "site.sub.example.com", "", validation},
		{"malformed domain", "not a domain", "example.com", validation},
		{"malformed validation domain", "site.sub.example.com", "com", validation},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assertException(t, m.ResendValidationEmailFor(context.Background(), arn, tt.domain, tt.validationDomain), tt.want)
		})
	}
}
