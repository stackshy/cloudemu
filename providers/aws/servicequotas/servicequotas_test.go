package servicequotas

import (
	"slices"
	"testing"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/servicequotas/driver"
)

const (
	testService = "ec2"
	testQuota   = "L-1216C47A"
)

func newMock() (*Mock, *config.FakeClock) {
	clock := config.NewFakeClock(time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC))

	return New(config.NewOptions(
		config.WithClock(clock), config.WithRegion("eu-west-1"), config.WithAccountID("123456789012"))), clock
}

func requireNoError(t *testing.T, err error) {
	t.Helper()

	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
}

func getQuota(t *testing.T, m *Mock, serviceCode, quotaCode string) *driver.Quota {
	t.Helper()

	q, err := m.GetServiceQuota(t.Context(), serviceCode, quotaCode)
	requireNoError(t, err)

	return q
}

func TestDefaultServiceQuotas(t *testing.T) {
	m, _ := newMock()

	want := driver.Quota{
		ARN:         "arn:aws:servicequotas:eu-west-1:123456789012:lambda/L-B99A9384",
		ServiceCode: "lambda", ServiceName: "AWS Lambda", QuotaCode: "L-B99A9384", QuotaName: "Concurrent executions",
		Unit: "None", DefaultValue: 1000, Value: 1000, Adjustable: true,
		AppliedAtLevel: driver.LevelAccount,
	}
	if q := getQuota(t, m, "lambda", "L-B99A9384"); *q != want {
		t.Fatalf("quota = %+v, want %+v", *q, want)
	}

	if q := getQuota(t, m, "iam", "L-FE177D64"); !q.GlobalQuota {
		t.Fatal("the IAM roles quota is not global")
	}

	if _, err := m.GetServiceQuota(t.Context(), testService, "L-NOPE"); !cerrors.IsNotFound(err) {
		t.Fatalf("unknown quota: err = %v, want NotFound", err)
	}

	if _, err := m.GetAWSDefaultServiceQuota(t.Context(), testService, "L-NOPE"); !cerrors.IsNotFound(err) {
		t.Fatalf("default of an unknown quota: err = %v, want NotFound", err)
	}
}

func TestListServiceQuotas(t *testing.T) {
	m, _ := newMock()

	vpc, err := m.ListServiceQuotas(t.Context(), "vpc")
	requireNoError(t, err)

	want := 0

	for _, q := range defaultQuotas() {
		if q.ServiceCode == "vpc" {
			want++
		}
	}

	if want < 3 || len(vpc) != want {
		t.Fatalf("vpc quotas = %d, want the %d of the catalog, at least 3", len(vpc), want)
	}

	m.SetQuota(&driver.Quota{ServiceCode: "aaa", QuotaCode: "L-1", DefaultValue: 7})

	all, err := m.ListServiceQuotas(t.Context(), "")
	requireNoError(t, err)

	if len(all) != len(defaultQuotas())+1 {
		t.Fatalf("all quotas = %d, want %d", len(all), len(defaultQuotas())+1)
	}

	if !slices.IsSortedFunc(all, func(a, b driver.Quota) int {
		return slices.Compare([]string{a.ServiceCode, a.QuotaCode}, []string{b.ServiceCode, b.QuotaCode})
	}) {
		t.Fatalf("quotas are not ordered by service and code: %+v", all)
	}
}

func TestSetServiceQuotaValue(t *testing.T) {
	ctx := t.Context()
	m, _ := newMock()

	requireNoError(t, m.SetQuotaValue("s3", "L-DC2B2D3D", 250))

	if q := getQuota(t, m, "s3", "L-DC2B2D3D"); q.Value != 250 || q.DefaultValue != 10000 {
		t.Fatalf("applied quota = %+v, want value 250 over the default 10000", q)
	}

	def, err := m.GetAWSDefaultServiceQuota(ctx, "s3", "L-DC2B2D3D")
	requireNoError(t, err)

	if def.Value != 10000 {
		t.Fatalf("default value = %v, want 10000", def.Value)
	}

	defaults, err := m.ListAWSDefaultServiceQuotas(ctx, "s3")
	requireNoError(t, err)

	applied, err := m.ListServiceQuotas(ctx, "s3")
	requireNoError(t, err)

	if d, a := valueOf(t, defaults, "L-DC2B2D3D"), valueOf(t, applied, "L-DC2B2D3D"); len(defaults) != len(applied) || d != 10000 || a != 250 {
		t.Fatalf("defaults = %+v, applied = %+v, want the quota at 10000 and at 250", defaults, applied)
	}

	m.SetQuota(&driver.Quota{ServiceCode: "svc", QuotaCode: "L-fixed", DefaultValue: 7})

	if q := getQuota(t, m, "svc", "L-fixed"); q.Value != 7 {
		t.Fatalf("value of an added quota = %v, want its default 7", q.Value)
	}

	if err := m.SetQuotaValue("svc", "L-missing", 10); !cerrors.IsNotFound(err) {
		t.Fatalf("missing quota: err = %v, want NotFound", err)
	}

	if err := m.SetQuotaValue("svc", "L-fixed", 10); !cerrors.IsInvalidArgument(err) {
		t.Fatalf("fixed quota: err = %v, want InvalidArgument", err)
	}
}

func TestRequestServiceQuotaIncrease(t *testing.T) {
	ctx := t.Context()
	m, clock := newMock()

	first, err := m.RequestServiceQuotaIncrease(ctx, testService, testQuota, 64)
	requireNoError(t, err)

	if first.Status != driver.StatusPending || first.DesiredValue != 64 || !first.Created.Equal(clock.Now()) {
		t.Fatalf("request = %+v, want 64 pending since %v", first, clock.Now())
	}

	second, err := m.RequestServiceQuotaIncrease(ctx, testService, testQuota, 128)
	requireNoError(t, err)

	// Both were approved after they were recorded, at the same time of the clock.
	first.Status, second.Status = driver.StatusApproved, driver.StatusApproved

	got, err := m.GetRequestedServiceQuotaChange(ctx, first.ID)
	requireNoError(t, err)

	if *got != *first {
		t.Fatalf("request read by id = %+v, want %+v", got, first)
	}

	for _, codes := range [][2]string{{"", ""}, {testService, ""}, {testService, testQuota}} {
		hist, err := m.ListRequestedServiceQuotaChangeHistory(ctx, codes[0], codes[1])
		requireNoError(t, err)

		if len(hist) != 2 || hist[0] != *second || hist[1] != *first {
			t.Fatalf("history of %v = %+v, want both requests, newest first", codes, hist)
		}
	}

	for _, codes := range [][2]string{{"lambda", ""}, {testService, "L-0263D0A3"}} {
		hist, err := m.ListRequestedServiceQuotaChangeHistory(ctx, codes[0], codes[1])
		requireNoError(t, err)

		if len(hist) != 0 {
			t.Fatalf("history of %v = %+v, want none", codes, hist)
		}
	}

	if hist, err := m.ListRequestedServiceQuotaChangeHistory(ctx, testService, "L-other"); !cerrors.IsNotFound(err) || len(hist) != 0 {
		t.Fatalf("history of an unknown quota = %+v, %v, want NotFound", hist, err)
	}
}

func TestRequestServiceQuotaIncreaseErrors(t *testing.T) {
	ctx := t.Context()
	m, _ := newMock()
	m.SetQuota(&driver.Quota{ServiceCode: "svc", QuotaCode: "L-adj", DefaultValue: 10, Adjustable: true})
	m.SetQuota(&driver.Quota{ServiceCode: "svc", QuotaCode: "L-fixed", DefaultValue: 10})

	if _, err := m.RequestServiceQuotaIncrease(ctx, "svc", "L-missing", 20); !cerrors.IsNotFound(err) {
		t.Fatalf("missing quota: err = %v, want NotFound", err)
	}

	if _, err := m.RequestServiceQuotaIncrease(ctx, "svc", "L-fixed", 20); !cerrors.IsInvalidArgument(err) {
		t.Fatalf("fixed quota: err = %v, want InvalidArgument", err)
	}

	if _, err := m.RequestServiceQuotaIncrease(ctx, "svc", "L-adj", 10); !cerrors.IsInvalidArgument(err) {
		t.Fatalf("value not above the applied one: err = %v, want InvalidArgument", err)
	}

	if _, err := m.GetRequestedServiceQuotaChange(ctx, "1"); !cerrors.IsNotFound(err) {
		t.Fatalf("missing request: err = %v, want NotFound", err)
	}
}
