package servicequotas_test

import (
	"net/http/httptest"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	sq "github.com/aws/aws-sdk-go-v2/service/servicequotas"
	sqtypes "github.com/aws/aws-sdk-go-v2/service/servicequotas/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/stackshy/cloudemu/v2/internal/sdkconfig"
	awsprovider "github.com/stackshy/cloudemu/v2/providers/aws"
	awsserver "github.com/stackshy/cloudemu/v2/server/aws"
	"github.com/stackshy/cloudemu/v2/services/servicequotas/driver"
)

// basicDriver has the methods of driver.ServiceQuotas and none of the optional
// interfaces, because it embeds the interface and not the provider.
type basicDriver struct{ driver.ServiceQuotas }

func basicClient(t *testing.T) *sq.Client {
	t.Helper()

	ts := httptest.NewServer(awsserver.New(awsserver.Drivers{ServiceQuotas: basicDriver{awsprovider.New().ServiceQuotas}}))
	t.Cleanup(ts.Close)

	return sq.NewFromConfig(sdkconfig.AWS("", "us-east-1", "test", "test", ""),
		func(o *sq.Options) { o.BaseEndpoint = aws.String(ts.URL) })
}

func TestBasicDriverAnswersOnOnePage(t *testing.T) {
	ctx := t.Context()
	c, full := basicClient(t), newServiceQuotasClient(t)
	ec2, code := aws.String("ec2"), aws.String(ec2Standard)

	req, err := c.RequestServiceQuotaIncrease(ctx, increase(ec2Standard, 64))
	require.NoError(t, err)
	_, err = full.RequestServiceQuotaIncrease(ctx, increase(ec2Standard, 64))
	require.NoError(t, err)

	q, err := c.GetServiceQuota(ctx, &sq.GetServiceQuotaInput{ServiceCode: ec2, QuotaCode: code})
	require.NoError(t, err)
	assert.InDelta(t, 64, aws.ToFloat64(q.Quota.Value), 0)

	got, err := c.ListServiceQuotas(ctx, &sq.ListServiceQuotasInput{ServiceCode: ec2, QuotaAppliedAtLevel: sqtypes.AppliedLevelEnumAccount})
	require.NoError(t, err)
	want, err := full.ListServiceQuotas(ctx, &sq.ListServiceQuotasInput{ServiceCode: ec2})
	require.NoError(t, err)
	assert.Equal(t, want.Quotas, got.Quotas)
	assert.Nil(t, got.NextToken)

	gotDefaults, err := c.ListAWSDefaultServiceQuotas(ctx, &sq.ListAWSDefaultServiceQuotasInput{ServiceCode: ec2})
	require.NoError(t, err)
	wantDefaults, err := full.ListAWSDefaultServiceQuotas(ctx, &sq.ListAWSDefaultServiceQuotasInput{ServiceCode: ec2})
	require.NoError(t, err)
	assert.Equal(t, wantDefaults.Quotas, gotDefaults.Quotas)

	hist, err := c.ListRequestedServiceQuotaChangeHistory(ctx, &sq.ListRequestedServiceQuotaChangeHistoryInput{})
	require.NoError(t, err)
	require.Len(t, hist.RequestedQuotas, 1)
	assert.Equal(t, req.RequestedQuota.Id, hist.RequestedQuotas[0].Id)

	byQuota, err := c.ListRequestedServiceQuotaChangeHistoryByQuota(ctx,
		&sq.ListRequestedServiceQuotaChangeHistoryByQuotaInput{ServiceCode: ec2, QuotaCode: aws.String("L-0263D0A3")})
	require.NoError(t, err)
	assert.Empty(t, byQuota.RequestedQuotas, "the quota code is used")
}

// What the basic methods cannot take is refused, not dropped.
func TestBasicDriverRefusesWhatItCannotDo(t *testing.T) {
	ctx := t.Context()
	c := basicClient(t)
	ec2, code, blank := aws.String("ec2"), aws.String(ec2Standard), aws.String("")
	one, token := aws.Int32(1), aws.String("t")

	noCase, forResource := increase(ec2Standard, 64), increase(ec2Standard, 64)
	noCase.SupportCaseAllowed = aws.Bool(false)
	forResource.ContextId = aws.String(domainARN)

	get := func(in *sq.GetServiceQuotaInput) error {
		_, err := c.GetServiceQuota(ctx, in)
		return err
	}
	list := func(in *sq.ListServiceQuotasInput) error {
		_, err := c.ListServiceQuotas(ctx, in)
		return err
	}
	defaults := func(in *sq.ListAWSDefaultServiceQuotasInput) error {
		_, err := c.ListAWSDefaultServiceQuotas(ctx, in)
		return err
	}
	request := func(in *sq.RequestServiceQuotaIncreaseInput) error {
		_, err := c.RequestServiceQuotaIncrease(ctx, in)
		return err
	}
	history := func(in *sq.ListRequestedServiceQuotaChangeHistoryInput) error {
		_, err := c.ListRequestedServiceQuotaChangeHistory(ctx, in)
		return err
	}
	byQuota := func(in *sq.ListRequestedServiceQuotaChangeHistoryByQuotaInput) error {
		_, err := c.ListRequestedServiceQuotaChangeHistoryByQuota(ctx, in)
		return err
	}

	_, services := c.ListServices(ctx, &sq.ListServicesInput{})
	_, supportCase := c.CreateSupportCase(ctx, &sq.CreateSupportCaseInput{RequestId: aws.String("r")})
	_, tags := c.ListTagsForResource(ctx, &sq.ListTagsForResourceInput{ResourceARN: aws.String(ec2QuotaARN)})
	_, template := c.AssociateServiceQuotaTemplate(ctx, &sq.AssociateServiceQuotaTemplateInput{})

	for name, err := range map[string]error{
		"get context":        get(&sq.GetServiceQuotaInput{ServiceCode: ec2, QuotaCode: code, ContextId: aws.String(domainARN)}),
		"list quota":         list(&sq.ListServiceQuotasInput{ServiceCode: ec2, QuotaCode: code}),
		"list level":         list(&sq.ListServiceQuotasInput{ServiceCode: ec2, QuotaAppliedAtLevel: sqtypes.AppliedLevelEnumAll}),
		"list size":          list(&sq.ListServiceQuotasInput{ServiceCode: ec2, MaxResults: one}),
		"list token":         list(&sq.ListServiceQuotasInput{ServiceCode: ec2, NextToken: token}),
		"defaults size":      defaults(&sq.ListAWSDefaultServiceQuotasInput{ServiceCode: ec2, MaxResults: one}),
		"defaults token":     defaults(&sq.ListAWSDefaultServiceQuotasInput{ServiceCode: ec2, NextToken: token}),
		"request context":    request(forResource),
		"request no case":    request(noCase),
		"history status":     history(&sq.ListRequestedServiceQuotaChangeHistoryInput{Status: sqtypes.RequestStatusDenied}),
		"history level":      history(&sq.ListRequestedServiceQuotaChangeHistoryInput{QuotaRequestedAtLevel: sqtypes.AppliedLevelEnumAll}),
		"history size":       history(&sq.ListRequestedServiceQuotaChangeHistoryInput{MaxResults: one}),
		"history token":      history(&sq.ListRequestedServiceQuotaChangeHistoryInput{NextToken: token}),
		"quota history size": byQuota(&sq.ListRequestedServiceQuotaChangeHistoryByQuotaInput{ServiceCode: ec2, QuotaCode: code, MaxResults: one}),
		"services":           services,
		"support case":       supportCase,
		"tags":               tags,
		"template":           template,
	} {
		t.Run(name, func(t *testing.T) { wantCode(t, err, "UnknownOperationException") })
	}

	// Without these codes the basic methods would list everything.
	for name, err := range map[string]error{
		"list":          list(&sq.ListServiceQuotasInput{ServiceCode: blank}),
		"defaults":      defaults(&sq.ListAWSDefaultServiceQuotasInput{ServiceCode: blank}),
		"quota history": byQuota(&sq.ListRequestedServiceQuotaChangeHistoryByQuotaInput{ServiceCode: ec2, QuotaCode: blank}),
	} {
		t.Run("blank code "+name, func(t *testing.T) { wantCode(t, err, "UnknownOperationException") })
	}

	// The driver itself refuses the blank codes of the other operations.
	wantCode(t, get(&sq.GetServiceQuotaInput{ServiceCode: blank, QuotaCode: code}), "ValidationException")

	hist, err := c.ListRequestedServiceQuotaChangeHistory(ctx, &sq.ListRequestedServiceQuotaChangeHistoryInput{})
	require.NoError(t, err)
	assert.Empty(t, hist.RequestedQuotas, "a refused increase is not recorded")
}
