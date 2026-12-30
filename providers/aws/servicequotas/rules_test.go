package servicequotas

import (
	"fmt"
	"math"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/services/servicequotas/driver"
)

// The rules a Go caller gets without the server in front of the provider.

func wantValidation(t *testing.T, err error, member string) {
	t.Helper()

	require.Error(t, err)
	assert.True(t, cerrors.IsInvalidArgument(err), "%v", err)
	assert.Equal(t, driver.ReasonValidation, cerrors.ReasonOf(err))
	assert.Contains(t, err.Error(), "'"+member+"' failed to satisfy constraint")
}

func wantReason(t *testing.T, err error, reason string) {
	t.Helper()

	require.Error(t, err)
	assert.Equal(t, reason, cerrors.ReasonOf(err), "%v", err)
}

// codeCalls are the calls that name a service, and a quota when quotaCode is
// true.
func codeCalls(t *testing.T, m *Mock) []struct {
	name      string
	quotaCode bool
	call      func(service, quota string) error
} {
	t.Helper()

	ctx := t.Context()

	return []struct {
		name      string
		quotaCode bool
		call      func(service, quota string) error
	}{
		{"GetServiceQuota", true, func(s, q string) error {
			_, err := m.GetServiceQuota(ctx, s, q)
			return err
		}},
		{"GetServiceQuotaForContext", true, func(s, q string) error {
			_, err := m.GetServiceQuotaForContext(ctx, &driver.GetQuotaInput{ServiceCode: s, QuotaCode: q})
			return err
		}},
		{"GetAWSDefaultServiceQuota", true, func(s, q string) error {
			_, err := m.GetAWSDefaultServiceQuota(ctx, s, q)
			return err
		}},
		{"RequestServiceQuotaIncrease", true, func(s, q string) error {
			_, err := m.RequestServiceQuotaIncrease(ctx, s, q, 1e6)
			return err
		}},
		{"RequestServiceQuotaIncreaseWithOptions", true, func(s, q string) error {
			_, err := m.RequestServiceQuotaIncreaseWithOptions(ctx, &driver.IncreaseInput{ServiceCode: s, QuotaCode: q, DesiredValue: num(1e6)})
			return err
		}},
		{"ListRequestedServiceQuotaChangeHistoryByQuota", true, func(s, q string) error {
			_, _, err := m.ListRequestedServiceQuotaChangeHistoryByQuota(ctx, &driver.HistoryInput{ServiceCode: s, QuotaCode: q})
			return err
		}},
		{"ListServiceQuotasPage", false, func(s, _ string) error {
			_, _, err := m.ListServiceQuotasPage(ctx, &driver.ListQuotasInput{ServiceCode: s})
			return err
		}},
		{"ListAWSDefaultServiceQuotasPage", false, func(s, _ string) error {
			_, _, err := m.ListAWSDefaultServiceQuotasPage(ctx, &driver.ListQuotasInput{ServiceCode: s})
			return err
		}},
	}
}

func TestBlankCodesAreRefused(t *testing.T) {
	m := newRegistry()

	for _, c := range codeCalls(t, m) {
		t.Run(c.name, func(t *testing.T) {
			wantValidation(t, c.call("", ec2Standard), "serviceCode")
			wantValidation(t, c.call("not a code", ec2Standard), "serviceCode")
			wantValidation(t, c.call(strings.Repeat("s", 64), ec2Standard), "serviceCode")

			if c.quotaCode {
				wantValidation(t, c.call("ec2", ""), "quotaCode")
				wantValidation(t, c.call("ec2", "L_1"), "quotaCode")
			}
		})
	}

	assert.Empty(t, history(t, m, "", ""), "a refused request is not recorded")

	_, err := m.GetRequestedServiceQuotaChange(t.Context(), "")
	wantValidation(t, err, "requestId")
	_, err = m.CreateSupportCase(t.Context(), "")
	wantValidation(t, err, "requestId")
	_, err = m.ResolveRequest(t.Context(), "", driver.StatusApproved)
	wantValidation(t, err, "requestId")
}

func TestUnknownCodesAreNotFound(t *testing.T) {
	m := newRegistry()
	ctx := t.Context()

	for _, c := range codeCalls(t, m) {
		t.Run(c.name, func(t *testing.T) {
			assert.True(t, cerrors.IsNotFound(c.call("nope", ec2Standard)))

			if c.quotaCode {
				assert.True(t, cerrors.IsNotFound(c.call("ec2", "L-NOPE")))
			}
		})
	}

	_, err := m.ListServiceQuotas(ctx, "nope")
	assert.True(t, cerrors.IsNotFound(err), "%v", err)
	_, err = m.ListAWSDefaultServiceQuotas(ctx, "nope")
	assert.True(t, cerrors.IsNotFound(err), "%v", err)
	_, err = m.ListRequestedServiceQuotaChangeHistory(ctx, "nope", "")
	assert.True(t, cerrors.IsNotFound(err), "%v", err)
	_, _, err = m.ListRequestedServiceQuotaChangeHistoryPage(ctx, &driver.HistoryInput{ServiceCode: "nope"})
	assert.True(t, cerrors.IsNotFound(err), "%v", err)
}

// The list methods without pages take an empty service code as every service.
func TestListWithoutAServiceCodeListsEveryService(t *testing.T) {
	m := newRegistry()

	assert.Len(t, listAll(t, m, ""), len(defaultQuotas()))
	assert.Len(t, listDefaults(t, m, ""), len(defaultQuotas()))
}

func TestDesiredValueLimits(t *testing.T) {
	m := newRegistry()
	ctx := t.Context()
	key := driver.TemplateKey{Region: "us-east-1", ServiceCode: "ec2", QuotaCode: ec2Standard}

	for _, bad := range []*float64{nil, num(-1), num(1e10 + 1), num(1e12), num(math.NaN()), num(math.Inf(1))} {
		_, err := m.RequestServiceQuotaIncreaseWithOptions(ctx,
			&driver.IncreaseInput{ServiceCode: "ec2", QuotaCode: ec2Standard, DesiredValue: bad})
		wantValidation(t, err, "desiredValue")

		_, err = m.PutServiceQuotaIncreaseRequestIntoTemplate(ctx, &driver.PutTemplateRequestInput{TemplateKey: key, DesiredValue: bad})
		wantValidation(t, err, "desiredValue")

		if bad != nil {
			wantValidation(t, m.SetQuotaValue("ec2", ec2Standard, *bad), "desiredValue")
		}
	}

	_, err := m.RequestServiceQuotaIncrease(ctx, "ec2", ec2Standard, 1e10)
	require.NoError(t, err)
	require.NoError(t, m.SetQuotaValue("ec2", ec2Standard, 1e10))
}

func TestTagRules(t *testing.T) {
	m := newRegistry()
	ctx := t.Context()
	require.NoError(t, m.SetQuotaValue("ec2", ec2Standard, 64))

	arn := arnOf(m, "ec2", ec2Standard)
	value := func(s string) *string { return &s }

	wantValidation(t, m.TagResource(ctx, arn, nil), "tags")
	wantValidation(t, m.TagResource(ctx, arn, []driver.Tag{{Key: "", Value: value("v")}}), "tags.1.member.key")
	wantValidation(t, m.TagResource(ctx, arn, []driver.Tag{{Key: strings.Repeat("k", 129), Value: value("v")}}), "tags.1.member.key")
	wantValidation(t, m.TagResource(ctx, arn, []driver.Tag{{Key: "ok", Value: value("v")}, {Key: "k"}}), "tags.2.member.value")
	wantValidation(t, m.TagResource(ctx, arn, []driver.Tag{{Key: "k", Value: value(strings.Repeat("v", 257))}}), "tags.1.member.value")

	for _, key := range []string{"aws:x", "AWS:x"} {
		wantReason(t, m.TagResource(ctx, arn, []driver.Tag{{Key: key, Value: value("v")}}), driver.ReasonTagPolicyViolation)
	}

	wantValidation(t, m.UntagResource(ctx, arn, nil), "tagKeys")
	wantValidation(t, m.TagResource(ctx, "not-an-arn", []driver.Tag{{Key: "k", Value: value("v")}}), "resourceARN")
	wantValidation(t, m.UntagResource(ctx, "", []string{"k"}), "resourceARN")

	_, err := m.ListTagsForResource(ctx, "not-an-arn")
	wantValidation(t, err, "resourceARN")

	got, err := tagsOf(t, m, "ec2", ec2Standard)
	require.NoError(t, err)
	assert.Empty(t, got, "a refused tag is not stored")

	// The limits count characters, and an empty value is one.
	require.NoError(t, m.TagResource(ctx, arn, []driver.Tag{
		{Key: strings.Repeat("ü", 128), Value: value(strings.Repeat("ü", 256))}, {Key: "empty", Value: value("")},
	}))
}

func TestTemplateChecksTheRegion(t *testing.T) {
	m := newRegistry()

	for _, region := range []string{"banana", "us-east", "us-east-1a", "xx-east-1"} {
		_, err := putTemplate(t, m, region, "ec2", ec2Standard, 50)
		assert.True(t, cerrors.IsInvalidArgument(err), "%s: %v", region, err)
	}

	_, err := putTemplate(t, m, "", "ec2", ec2Standard, 50)
	wantValidation(t, err, "awsRegion")
	assert.Empty(t, listTemplate(t, m, "", ""))

	_, err = getTemplate(t, m, "", "ec2", ec2Standard)
	wantValidation(t, err, "awsRegion")
	wantValidation(t, deleteTemplate(t, m, "us-east-1", "", ec2Standard), "serviceCode")
}

func TestTemplateOnlyInUSEast1(t *testing.T) {
	m := New(config.NewOptions(config.WithRegion("eu-west-1")))
	ctx := t.Context()

	_, status := m.GetAssociationForServiceQuotaTemplate(ctx)
	_, put := putTemplate(t, m, "us-east-1", "ec2", ec2Standard, 50)
	_, get := getTemplate(t, m, "us-east-1", "ec2", ec2Standard)
	_, _, list := m.ListServiceQuotaIncreaseRequestsInTemplate(ctx, nil)

	for name, err := range map[string]error{
		"associate":    m.AssociateServiceQuotaTemplate(ctx),
		"disassociate": m.DisassociateServiceQuotaTemplate(ctx),
		"status":       status,
		"put":          put,
		"get":          get,
		"delete":       deleteTemplate(t, m, "us-east-1", "ec2", ec2Standard),
		"list":         list,
	} {
		assert.Equal(t, driver.ReasonTemplateRegionNotValid, cerrors.ReasonOf(err), "%s: %v", name, err)
	}
}

func TestHistoryFilters(t *testing.T) {
	m := newRegistry()
	ctx := t.Context()

	_, err := m.RequestServiceQuotaIncrease(ctx, "es", esInstances, 210)
	require.NoError(t, err)
	_, err = m.RequestServiceQuotaIncreaseWithOptions(ctx,
		&driver.IncreaseInput{ServiceCode: "es", QuotaCode: esInstances, DesiredValue: num(250), ContextID: domainARN})
	require.NoError(t, err)
	_, err = m.RequestServiceQuotaIncreaseWithOptions(ctx,
		&driver.IncreaseInput{ServiceCode: "es", QuotaCode: esInstances, DesiredValue: num(300), NoSupportCase: true})
	require.NoError(t, err)

	for _, c := range []struct {
		status driver.Status
		level  string
		want   []float64
	}{
		{"", "", []float64{300, 210}},
		{"", driver.LevelAccount, []float64{300, 210}},
		{"", driver.LevelResource, []float64{250}},
		{"", driver.LevelAll, []float64{300, 250, 210}},
		{driver.StatusApproved, driver.LevelAll, []float64{250, 210}},
		{driver.StatusNotApproved, "", []float64{300}},
		{driver.StatusDenied, driver.LevelAll, nil},
	} {
		in := &driver.HistoryInput{ServiceCode: "es", QuotaCode: esInstances, Status: c.status, RequestedAtLevel: c.level}

		service, _, err := m.ListRequestedServiceQuotaChangeHistoryPage(ctx, in)
		require.NoError(t, err)
		assert.Equal(t, c.want, desiredValues(service), "service history of %q at %q", c.status, c.level)

		quota, _, err := m.ListRequestedServiceQuotaChangeHistoryByQuota(ctx, in)
		require.NoError(t, err)
		assert.Equal(t, c.want, desiredValues(quota), "quota history of %q at %q", c.status, c.level)
	}

	assert.Equal(t, []float64{300, 210}, desiredValues(history(t, m, "es", "")), "without a level, only the account's requests")

	_, _, err = m.ListRequestedServiceQuotaChangeHistoryPage(ctx, &driver.HistoryInput{Status: "NOPE"})
	wantValidation(t, err, "status")
	_, _, err = m.ListRequestedServiceQuotaChangeHistoryPage(ctx, &driver.HistoryInput{RequestedAtLevel: "NOPE"})
	wantValidation(t, err, "quotaRequestedAtLevel")
	_, _, err = m.ListServiceQuotasPage(ctx, &driver.ListQuotasInput{ServiceCode: "es", AppliedAtLevel: "NOPE"})
	wantValidation(t, err, "quotaAppliedAtLevel")
}

func desiredValues(reqs []driver.ChangeRequest) []float64 {
	var out []float64
	for i := range reqs {
		out = append(out, reqs[i].DesiredValue)
	}

	return out
}

func TestListsPageInTheProvider(t *testing.T) {
	m := newRegistry()
	ctx := t.Context()

	for i := range 12 {
		_, err := m.RequestServiceQuotaIncrease(ctx, "ec2", ec2Standard, float64(100+i))
		require.NoError(t, err)

		_, err = putTemplate(t, m, fmt.Sprintf("us-west-%d", i%10+1), "ec2", ec2Standard, 50)
		require.NoError(t, err)
	}

	for name, l := range map[string]struct {
		want int
		list func(p driver.Page) ([]string, string, error)
	}{
		"ListServices": {len(m.services()), func(p driver.Page) ([]string, string, error) {
			out, next, err := m.ListServices(ctx, &driver.ListServicesInput{Page: p})
			return keys(out, func(s driver.Service) string { return s.Code }), next, err
		}},
		"ListServiceQuotasPage": {len(listAll(t, m, "vpc")), func(p driver.Page) ([]string, string, error) {
			out, next, err := m.ListServiceQuotasPage(ctx, &driver.ListQuotasInput{ServiceCode: "vpc", Page: p})
			return keys(out, func(q driver.Quota) string { return q.QuotaCode }), next, err
		}},
		"ListAWSDefaultServiceQuotasPage": {len(listAll(t, m, "vpc")), func(p driver.Page) ([]string, string, error) {
			out, next, err := m.ListAWSDefaultServiceQuotasPage(ctx, &driver.ListQuotasInput{ServiceCode: "vpc", Page: p})
			return keys(out, func(q driver.Quota) string { return q.QuotaCode }), next, err
		}},
		"ListRequestedServiceQuotaChangeHistoryPage": {12, func(p driver.Page) ([]string, string, error) {
			out, next, err := m.ListRequestedServiceQuotaChangeHistoryPage(ctx, &driver.HistoryInput{Page: p})
			// Newest first: the highest value was asked for last.
			return keys(out, func(r driver.ChangeRequest) string { return fmt.Sprint(1000 - r.DesiredValue) }), next, err
		}},
		"ListServiceQuotaIncreaseRequestsInTemplate": {10, func(p driver.Page) ([]string, string, error) {
			out, next, err := m.ListServiceQuotaIncreaseRequestsInTemplate(ctx, &driver.ListTemplateRequestsInput{Page: p})
			return keys(out, func(r driver.TemplateRequest) string { return r.Region }), next, err
		}},
	} {
		t.Run(name, func(t *testing.T) {
			var all []string

			token, size := "", 5

			for {
				page, next, err := l.list(driver.Page{MaxResults: &size, NextToken: token})
				require.NoError(t, err)
				require.LessOrEqual(t, len(page), size)

				all = append(all, page...)

				if token = next; token == "" {
					break
				}
			}

			assert.Len(t, all, l.want)
			assert.IsIncreasing(t, all, "in order, and none twice")

			page, _, err := l.list(driver.Page{})
			require.NoError(t, err)
			assert.Len(t, page, min(l.want, 100), "a page has up to 100 items without a size")

			for _, bad := range []int{0, 101} {
				_, _, err = l.list(driver.Page{MaxResults: &bad})
				wantValidation(t, err, "maxResults")
			}

			_, _, err = l.list(driver.Page{NextToken: "bogus"})
			wantReason(t, err, driver.ReasonInvalidPageToken)
		})
	}
}

func keys[T any](items []T, key func(T) string) []string {
	out := make([]string, 0, len(items))
	for _, item := range items {
		out = append(out, key(item))
	}

	return out
}

// A nil input is one without members: a Go caller gets an error or everything,
// not a panic.
func TestNilInputs(t *testing.T) {
	m := newRegistry()
	ctx := t.Context()

	m.SetQuota(nil)

	_, err := m.GetServiceQuotaForContext(ctx, nil)
	wantValidation(t, err, "serviceCode")
	_, _, err = m.ListServiceQuotasPage(ctx, nil)
	wantValidation(t, err, "serviceCode")
	_, _, err = m.ListAWSDefaultServiceQuotasPage(ctx, nil)
	wantValidation(t, err, "serviceCode")
	_, err = m.RequestServiceQuotaIncreaseWithOptions(ctx, nil)
	wantValidation(t, err, "desiredValue")
	_, _, err = m.ListRequestedServiceQuotaChangeHistoryByQuota(ctx, nil)
	wantValidation(t, err, "quotaCode")
	_, err = m.PutServiceQuotaIncreaseRequestIntoTemplate(ctx, nil)
	wantValidation(t, err, "awsRegion")

	services, _, err := m.ListServices(ctx, nil)
	require.NoError(t, err)
	assert.Len(t, services, 100)

	_, _, err = m.ListRequestedServiceQuotaChangeHistoryPage(ctx, nil)
	require.NoError(t, err)
	_, _, err = m.ListServiceQuotaIncreaseRequestsInTemplate(ctx, nil)
	require.NoError(t, err)
}

// Each change of a status is reported without the lock, so whoever gets the
// event can call the service.
func TestStatusChangesAreReportedOutsideTheLock(t *testing.T) {
	m := newRegistry()
	ctx := t.Context()
	trail := &fakeTrail{onRecord: func() { assert.NoError(t, m.SetQuotaValue("s3", "L-DC2B2D3D", 12000)) }}
	m.SetTrail(trail)
	m.SetEventPublisher(trail)

	_, err := m.RequestServiceQuotaIncrease(ctx, "ec2", ec2Standard, 64)
	require.NoError(t, err)

	m.SetReviewDelay(ManualReview)

	cr, err := m.RequestServiceQuotaIncrease(ctx, "ec2", ec2Standard, 128)
	require.NoError(t, err)
	_, err = m.CreateSupportCase(ctx, cr.ID)
	require.NoError(t, err)
	_, err = m.ResolveRequest(ctx, cr.ID, driver.StatusDenied)
	require.NoError(t, err)

	var statuses []string
	for _, r := range trail.published {
		statuses = append(statuses, r.ServiceEventDetails.NewStatus)
	}

	assert.Equal(t, []string{"APPROVED", "CASE_OPENED", "DENIED"}, statuses)
	assert.Len(t, trail.history, len(statuses))
}

// An applied value for a quota this build does not have is not kept.
func TestRestoreDropsAnUnknownAppliedValue(t *testing.T) {
	m := newRegistry()
	require.NoError(t, m.Restore(t.Context(), snapshot.Segment{State: []byte(`{"applied":{"gone/L-0":4,"ec2/L-1216C47A":64}}`)}))

	state, err := takeState(t.Context(), m)
	require.NoError(t, err)
	assert.JSONEq(t, `{"applied":{"ec2/L-1216C47A":64}}`, string(state))
}
