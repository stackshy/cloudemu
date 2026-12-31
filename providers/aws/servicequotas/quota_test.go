package servicequotas

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/servicequotas/driver"
)

func newRegistry() *Mock { return New(config.NewOptions()) }

func listAll(t *testing.T, m *Mock, serviceCode string) []driver.Quota {
	t.Helper()

	quotas, err := m.ListServiceQuotas(t.Context(), serviceCode)
	require.NoError(t, err)

	return quotas
}

func listDefaults(t *testing.T, m *Mock, serviceCode string) []driver.Quota {
	t.Helper()

	quotas, err := m.ListAWSDefaultServiceQuotas(t.Context(), serviceCode)
	require.NoError(t, err)

	return quotas
}

func history(t *testing.T, m *Mock, serviceCode, quotaCode string) []driver.ChangeRequest {
	t.Helper()

	reqs, err := m.ListRequestedServiceQuotaChangeHistory(t.Context(), serviceCode, quotaCode)
	require.NoError(t, err)

	return reqs
}

func hasService(m *Mock, code string) bool {
	m.mu.RLock()
	defer m.mu.RUnlock()

	return m.knownService(code) == nil
}

func TestNewAWSDefaultsSeedsQuotas(t *testing.T) {
	r := newRegistry()

	q, err := r.GetServiceQuota(t.Context(), "lambda", "L-B99A9384")
	require.NoError(t, err)
	assert.Equal(t, float64(1000), q.Value)
	assert.Equal(t, float64(1000), q.DefaultValue)
	assert.True(t, q.Adjustable)
	assert.Equal(t, "Concurrent executions", q.QuotaName)

	// A global quota is flagged as such.
	iam, err := r.GetServiceQuota(t.Context(), "iam", "L-FE177D64")
	require.NoError(t, err)
	assert.True(t, iam.GlobalQuota)
}

func TestGetUnknownQuota(t *testing.T) {
	r := newRegistry()

	_, err := r.GetServiceQuota(t.Context(), "ec2", "L-NOPE")
	require.Error(t, err)
	assert.True(t, cerrors.IsNotFound(err))
}

func TestListFiltersByService(t *testing.T) {
	r := newRegistry()

	vpc := listAll(t, r, "vpc")
	assert.NotEmpty(t, vpc)

	for i := range vpc {
		assert.Equal(t, "vpc", vpc[i].ServiceCode)
	}

	// Results are sorted by quota code within a service.
	for i := 1; i < len(vpc); i++ {
		assert.LessOrEqual(t, vpc[i-1].QuotaCode, vpc[i].QuotaCode)
	}

	all := listAll(t, r, "")
	assert.Greater(t, len(all), len(vpc))
}

func TestListDefaultsIgnoresOverride(t *testing.T) {
	r := newRegistry()

	err := r.SetQuotaValue("s3", "L-DC2B2D3D", 999)
	require.NoError(t, err)

	assert.Equal(t, float64(10000), valueOf(t, listDefaults(t, r, "s3"), "L-DC2B2D3D"),
		"defaults list reports the default, not the override")
	assert.Equal(t, float64(999), valueOf(t, listAll(t, r, "s3"), "L-DC2B2D3D"), "applied list reflects the override")
}

func valueOf(t *testing.T, quotas []driver.Quota, code string) float64 {
	t.Helper()

	for i := range quotas {
		if quotas[i].QuotaCode == code {
			return quotas[i].Value
		}
	}

	t.Fatalf("quota %s is not listed", code)

	return 0
}

func TestSetInitializesAppliedValue(t *testing.T) {
	r := newRegistry()
	r.SetQuota(&driver.Quota{ServiceCode: "svc", QuotaCode: "L-1", DefaultValue: 7, Adjustable: true})

	q, err := r.GetServiceQuota(t.Context(), "svc", "L-1")
	require.NoError(t, err)
	assert.Equal(t, float64(7), q.Value, "applied value defaults to DefaultValue")
}

func TestDefaultIgnoresOverride(t *testing.T) {
	r := newRegistry()

	err := r.SetQuotaValue("s3", "L-DC2B2D3D", 250)
	require.NoError(t, err)

	applied, err := r.GetServiceQuota(t.Context(), "s3", "L-DC2B2D3D")
	require.NoError(t, err)
	assert.Equal(t, float64(250), applied.Value)

	def, err := r.GetAWSDefaultServiceQuota(t.Context(), "s3", "L-DC2B2D3D")
	require.NoError(t, err)
	assert.Equal(t, float64(10000), def.Value, "Default reports the original default, not the override")
}

func TestSetOverrideErrors(t *testing.T) {
	r := newRegistry()
	r.SetQuota(&driver.Quota{ServiceCode: "svc", QuotaCode: "L-fixed", DefaultValue: 1, Adjustable: false})

	err := r.SetQuotaValue("svc", "L-missing", 10)
	assert.True(t, cerrors.IsNotFound(err))

	err = r.SetQuotaValue("svc", "L-fixed", 10)
	assert.True(t, cerrors.IsInvalidArgument(err), "non-adjustable quota cannot be overridden")
}

func TestRequestIncreaseRecordsHistory(t *testing.T) {
	clock := config.NewFakeClock(time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC))
	r := New(config.NewOptions(config.WithClock(clock)))

	cr, err := r.RequestServiceQuotaIncrease(t.Context(), "ec2", "L-1216C47A", 64)
	require.NoError(t, err)
	assert.Equal(t, driver.StatusPending, cr.Status)
	assert.Equal(t, float64(64), cr.DesiredValue)
	assert.NotEmpty(t, cr.ID)
	assert.Equal(t, clock.Now(), cr.Created)

	// A second request returns a distinct id and sorts newest-first.
	cr2, err := r.RequestServiceQuotaIncrease(t.Context(), "ec2", "L-1216C47A", 128)
	require.NoError(t, err)
	assert.NotEqual(t, cr.ID, cr2.ID)

	hist := history(t, r, "ec2", "")
	require.Len(t, hist, 2)
	assert.Equal(t, cr2.ID, hist[0].ID, "newest first")

	// Filtering by quota code narrows further; a different service is empty.
	assert.Len(t, history(t, r, "ec2", "L-1216C47A"), 2)
	assert.Empty(t, history(t, r, "lambda", ""))
}

func TestRequestIncreaseValidation(t *testing.T) {
	r := newRegistry()
	r.SetQuota(&driver.Quota{ServiceCode: "svc", QuotaCode: "L-adj", DefaultValue: 10, Adjustable: true})
	r.SetQuota(&driver.Quota{ServiceCode: "svc", QuotaCode: "L-fixed", DefaultValue: 10, Adjustable: false})

	_, err := r.RequestServiceQuotaIncrease(t.Context(), "svc", "L-missing", 20)
	assert.True(t, cerrors.IsNotFound(err))

	_, err = r.RequestServiceQuotaIncrease(t.Context(), "svc", "L-fixed", 20)
	assert.True(t, cerrors.IsInvalidArgument(err))

	// Desired must exceed the applied value.
	_, err = r.RequestServiceQuotaIncrease(t.Context(), "svc", "L-adj", 5)
	assert.True(t, cerrors.IsInvalidArgument(err))
}
