package servicequotas_test

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	sq "github.com/aws/aws-sdk-go-v2/service/servicequotas"
	sqtypes "github.com/aws/aws-sdk-go-v2/service/servicequotas/types"
	"github.com/aws/smithy-go"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/stackshy/cloudemu/v2/config"
	awsprovider "github.com/stackshy/cloudemu/v2/providers/aws"
	"github.com/stackshy/cloudemu/v2/providers/aws/servicequotas"
	awsserver "github.com/stackshy/cloudemu/v2/server/aws"
	"github.com/stackshy/cloudemu/v2/services/servicequotas/driver"
)

const (
	ec2Standard = "L-1216C47A"
	esInstances = "L-6408ABDE"
	ec2QuotaARN = "arn:aws:servicequotas:us-east-1:123456789012:ec2/" + ec2Standard
	domainARN   = "arn:aws:es:us-east-1:123456789012:domain/d1"
)

func wantCode(t *testing.T, err error, code string) {
	t.Helper()

	var api smithy.APIError
	require.ErrorAs(t, err, &api)
	assert.Equal(t, code, api.ErrorCode(), err.Error())
}

func increase(code string, desired float64) *sq.RequestServiceQuotaIncreaseInput {
	return &sq.RequestServiceQuotaIncreaseInput{
		ServiceCode: aws.String("ec2"), QuotaCode: aws.String(code), DesiredValue: aws.Float64(desired),
	}
}

func TestSDKListServicesPaginates(t *testing.T) {
	ctx := context.Background()
	c := newServiceQuotasClient(t)
	names := map[string]string{}
	pages := 0

	p := sq.NewListServicesPaginator(c, &sq.ListServicesInput{MaxResults: aws.Int32(10)})
	for p.HasMorePages() {
		out, err := p.NextPage(ctx)
		require.NoError(t, err)
		require.LessOrEqual(t, len(out.Services), 10)

		pages++

		for _, s := range out.Services {
			assert.NotContains(t, names, aws.ToString(s.ServiceCode))
			names[aws.ToString(s.ServiceCode)] = aws.ToString(s.ServiceName)
		}
	}

	assert.Greater(t, pages, 1)
	assert.Equal(t, "AWS Lambda", names["lambda"])
	assert.Equal(t, "Amazon OpenSearch Service", names["es"])

	_, err := c.ListServices(ctx, &sq.ListServicesInput{NextToken: aws.String("bogus")})
	wantCode(t, err, "InvalidPaginationTokenException")
	_, err = c.ListServices(ctx, &sq.ListServicesInput{MaxResults: aws.Int32(101)})
	wantCode(t, err, "ValidationException")
	_, err = c.ListServices(ctx, &sq.ListServicesInput{MaxResults: aws.Int32(0)})
	wantCode(t, err, "ValidationException")
}

func TestSDKQuotaListsPaginate(t *testing.T) {
	ctx := context.Background()
	c := newServiceQuotasClient(t)
	svc := aws.String("vpc")

	all, err := c.ListServiceQuotas(ctx, &sq.ListServiceQuotasInput{ServiceCode: svc})
	require.NoError(t, err)
	assert.Nil(t, all.NextToken)

	first, err := c.ListServiceQuotas(ctx, &sq.ListServiceQuotasInput{ServiceCode: svc, MaxResults: aws.Int32(2)})
	require.NoError(t, err)
	require.Len(t, first.Quotas, 2)
	require.NotNil(t, first.NextToken)

	seen := 0
	p := sq.NewListAWSDefaultServiceQuotasPaginator(c, &sq.ListAWSDefaultServiceQuotasInput{ServiceCode: svc, MaxResults: aws.Int32(7)})

	for p.HasMorePages() {
		out, err := p.NextPage(ctx)
		require.NoError(t, err)

		seen += len(out.Quotas)
	}

	assert.Equal(t, len(all.Quotas), seen)
}

// A valid service without catalog quotas lists nothing. Only an unknown service
// code, or a quota that is not in the catalog, is an error.
func TestSDKServiceWithoutCatalogQuotas(t *testing.T) {
	ctx := context.Background()
	c := newServiceQuotasClient(t)

	for _, code := range []string{
		"sqs", "sns", "secretsmanager", "ssm", "states", "kinesis", "firehose", "redshift", "sagemaker", "bedrock",
	} {
		svc := aws.String(code)

		applied, err := c.ListServiceQuotas(ctx, &sq.ListServiceQuotasInput{ServiceCode: svc})
		require.NoError(t, err, code)
		assert.NotNil(t, applied.Quotas, code)
		assert.Empty(t, applied.Quotas, code)

		defaults, err := c.ListAWSDefaultServiceQuotas(ctx, &sq.ListAWSDefaultServiceQuotasInput{ServiceCode: svc})
		require.NoError(t, err, code)
		assert.Empty(t, defaults.Quotas, code)

		history, err := c.ListRequestedServiceQuotaChangeHistory(ctx, &sq.ListRequestedServiceQuotaChangeHistoryInput{ServiceCode: svc})
		require.NoError(t, err, code)
		assert.Empty(t, history.RequestedQuotas, code)

		_, err = c.GetServiceQuota(ctx, &sq.GetServiceQuotaInput{ServiceCode: svc, QuotaCode: aws.String("L-0")})
		wantCode(t, err, "NoSuchResourceException")
		_, err = c.RequestServiceQuotaIncrease(ctx, &sq.RequestServiceQuotaIncreaseInput{
			ServiceCode: svc, QuotaCode: aws.String("L-0"), DesiredValue: aws.Float64(1),
		})
		wantCode(t, err, "NoSuchResourceException")
	}

	nope := aws.String("nope")
	_, err := c.ListAWSDefaultServiceQuotas(ctx, &sq.ListAWSDefaultServiceQuotasInput{ServiceCode: nope})
	wantCode(t, err, "NoSuchResourceException")
	_, err = c.ListRequestedServiceQuotaChangeHistory(ctx, &sq.ListRequestedServiceQuotaChangeHistoryInput{ServiceCode: nope})
	wantCode(t, err, "NoSuchResourceException")
}

func TestSDKQuotaInputErrors(t *testing.T) {
	ctx := context.Background()
	c := newServiceQuotasClient(t)
	blank := aws.String("")

	_, err := c.ListServiceQuotas(ctx, &sq.ListServiceQuotasInput{ServiceCode: blank})
	wantCode(t, err, "ValidationException")
	_, err = c.ListAWSDefaultServiceQuotas(ctx, &sq.ListAWSDefaultServiceQuotasInput{ServiceCode: blank})
	wantCode(t, err, "ValidationException")
	_, err = c.GetServiceQuota(ctx, &sq.GetServiceQuotaInput{ServiceCode: blank, QuotaCode: blank})
	wantCode(t, err, "ValidationException")
	assert.Contains(t, err.Error(), "2 validation errors detected")
	_, err = c.GetAWSDefaultServiceQuota(ctx, &sq.GetAWSDefaultServiceQuotaInput{ServiceCode: aws.String("ec2"), QuotaCode: blank})
	wantCode(t, err, "ValidationException")
	_, err = c.ListServiceQuotas(ctx, &sq.ListServiceQuotasInput{ServiceCode: aws.String("ec2"), QuotaAppliedAtLevel: "NOPE"})
	wantCode(t, err, "ValidationException")
	_, err = c.ListServiceQuotas(ctx, &sq.ListServiceQuotasInput{ServiceCode: aws.String("nope")})
	wantCode(t, err, "NoSuchResourceException")
	_, err = c.GetServiceQuota(ctx, &sq.GetServiceQuotaInput{ServiceCode: aws.String("ec2"), QuotaCode: aws.String("L-NOPE")})
	wantCode(t, err, "NoSuchResourceException")
	_, err = c.RequestServiceQuotaIncrease(ctx, increase(ec2Standard, -1))
	wantCode(t, err, "ValidationException")
	_, err = c.RequestServiceQuotaIncrease(ctx, increase(ec2Standard, 1e11))
	wantCode(t, err, "ValidationException")
	_, err = c.RequestServiceQuotaIncrease(ctx, increase(ec2Standard, 1))
	wantCode(t, err, "IllegalArgumentException")
}

// An omitted member never leaves the Go SDK, so this one goes over raw HTTP.
func TestRequestIncreaseWithoutDesiredValue(t *testing.T) {
	ts := httptest.NewServer(awsserver.NewFromProvider(awsprovider.New()))
	defer ts.Close()

	req, err := http.NewRequestWithContext(context.Background(), http.MethodPost, ts.URL,
		strings.NewReader(`{"ServiceCode":"ec2","QuotaCode":"L-1216C47A"}`))
	require.NoError(t, err)
	req.Header.Set("X-Amz-Target", "ServiceQuotasV20190624.RequestServiceQuotaIncrease")

	res, err := http.DefaultClient.Do(req)
	require.NoError(t, err)

	defer res.Body.Close()

	body, err := io.ReadAll(res.Body)
	require.NoError(t, err)
	assert.Equal(t, http.StatusBadRequest, res.StatusCode)
	assert.Contains(t, string(body), "'desiredValue' failed to satisfy constraint: Member must not be null")
}

func TestSDKIncreaseIsApprovedAndApplied(t *testing.T) {
	ctx := context.Background()
	c := newServiceQuotasClient(t)

	req, err := c.RequestServiceQuotaIncrease(ctx, increase(ec2Standard, 64))
	require.NoError(t, err)

	rq := req.RequestedQuota
	assert.Equal(t, sqtypes.RequestStatusPending, rq.Status)
	assert.Equal(t, sqtypes.AppliedLevelEnumAccount, rq.QuotaRequestedAtLevel)
	assert.JSONEq(t, `{"accountId":"123456789012","callerArn":"arn:aws:iam::123456789012:user/test"}`, aws.ToString(rq.Requester))
	assert.Nil(t, rq.QuotaContext)
	assert.Nil(t, rq.CaseId)

	got, err := c.GetRequestedServiceQuotaChange(ctx, &sq.GetRequestedServiceQuotaChangeInput{RequestId: rq.Id})
	require.NoError(t, err)
	assert.Equal(t, sqtypes.RequestStatusApproved, got.RequestedQuota.Status)

	q, err := c.GetServiceQuota(ctx, &sq.GetServiceQuotaInput{ServiceCode: aws.String("ec2"), QuotaCode: aws.String(ec2Standard)})
	require.NoError(t, err)
	assert.InDelta(t, 64, aws.ToFloat64(q.Quota.Value), 0)
	assert.Equal(t, sqtypes.AppliedLevelEnumAccount, q.Quota.QuotaAppliedAtLevel)
	assert.Equal(t, ec2QuotaARN, aws.ToString(q.Quota.QuotaArn))

	_, err = c.GetRequestedServiceQuotaChange(ctx, &sq.GetRequestedServiceQuotaChangeInput{RequestId: aws.String("missing")})
	wantCode(t, err, "NoSuchResourceException")
	_, err = c.GetRequestedServiceQuotaChange(ctx, &sq.GetRequestedServiceQuotaChangeInput{RequestId: aws.String("")})
	wantCode(t, err, "ValidationException")
}

func TestSDKSupportCase(t *testing.T) {
	ctx := context.Background()
	p := awsprovider.New()
	p.ServiceQuotas.SetReviewDelay(servicequotas.ManualReview)
	c := clientFor(t, p)

	req, err := c.RequestServiceQuotaIncrease(ctx, increase(ec2Standard, 64))
	require.NoError(t, err)
	_, err = c.RequestServiceQuotaIncrease(ctx, increase(ec2Standard, 65))
	wantCode(t, err, "ResourceAlreadyExistsException")

	in := &sq.CreateSupportCaseInput{RequestId: req.RequestedQuota.Id}
	_, err = c.CreateSupportCase(ctx, in)
	require.NoError(t, err)

	got, err := c.GetRequestedServiceQuotaChange(ctx, &sq.GetRequestedServiceQuotaChangeInput{RequestId: in.RequestId})
	require.NoError(t, err)
	assert.Equal(t, sqtypes.RequestStatusCaseOpened, got.RequestedQuota.Status)
	assert.NotEmpty(t, aws.ToString(got.RequestedQuota.CaseId))

	_, err = c.CreateSupportCase(ctx, in)
	wantCode(t, err, "ResourceAlreadyExistsException")
	_, err = p.ServiceQuotas.ResolveRequest(ctx, aws.ToString(in.RequestId), driver.StatusDenied)
	require.NoError(t, err)
	_, err = c.CreateSupportCase(ctx, in)
	wantCode(t, err, "InvalidResourceStateException")
	_, err = c.CreateSupportCase(ctx, &sq.CreateSupportCaseInput{RequestId: aws.String("missing")})
	wantCode(t, err, "NoSuchResourceException")
	_, err = c.CreateSupportCase(ctx, &sq.CreateSupportCaseInput{RequestId: aws.String("")})
	wantCode(t, err, "ValidationException")
}

func TestSDKHistoryFiltersAndPages(t *testing.T) {
	ctx := context.Background()
	c := newServiceQuotasClient(t)

	for i := range 3 {
		_, err := c.RequestServiceQuotaIncrease(ctx, increase(ec2Standard, float64(10+i)))
		require.NoError(t, err)
	}

	refused := increase("L-0263D0A3", 10)
	refused.SupportCaseAllowed = aws.Bool(false)
	_, err := c.RequestServiceQuotaIncrease(ctx, refused)
	require.NoError(t, err)

	byQuota := &sq.ListRequestedServiceQuotaChangeHistoryByQuotaInput{
		ServiceCode: aws.String("ec2"), QuotaCode: aws.String(ec2Standard), MaxResults: aws.Int32(2),
	}
	first, err := c.ListRequestedServiceQuotaChangeHistoryByQuota(ctx, byQuota)
	require.NoError(t, err)
	require.Len(t, first.RequestedQuotas, 2)
	assert.InDelta(t, 12, aws.ToFloat64(first.RequestedQuotas[0].DesiredValue), 0)

	byQuota.NextToken = first.NextToken
	last, err := c.ListRequestedServiceQuotaChangeHistoryByQuota(ctx, byQuota)
	require.NoError(t, err)
	assert.Len(t, last.RequestedQuotas, 1)
	assert.Nil(t, last.NextToken)

	out, err := c.ListRequestedServiceQuotaChangeHistory(ctx, &sq.ListRequestedServiceQuotaChangeHistoryInput{
		Status: sqtypes.RequestStatusNotApproved,
	})
	require.NoError(t, err)
	require.Len(t, out.RequestedQuotas, 1)
	assert.Equal(t, "L-0263D0A3", aws.ToString(out.RequestedQuotas[0].QuotaCode))

	_, err = c.ListRequestedServiceQuotaChangeHistory(ctx, &sq.ListRequestedServiceQuotaChangeHistoryInput{Status: "NOPE"})
	wantCode(t, err, "ValidationException")
	_, err = c.ListRequestedServiceQuotaChangeHistory(ctx, &sq.ListRequestedServiceQuotaChangeHistoryInput{ServiceCode: aws.String("nope")})
	wantCode(t, err, "NoSuchResourceException")

	byQuota.NextToken, byQuota.QuotaCode = nil, aws.String("L-NOPE")
	_, err = c.ListRequestedServiceQuotaChangeHistoryByQuota(ctx, byQuota)
	wantCode(t, err, "NoSuchResourceException")

	byQuota.QuotaCode = aws.String("")
	_, err = c.ListRequestedServiceQuotaChangeHistoryByQuota(ctx, byQuota)
	wantCode(t, err, "ValidationException")
}

func TestSDKResourceLevelQuotaAndPeriod(t *testing.T) {
	ctx := context.Background()
	c := newServiceQuotasClient(t)
	es, code := aws.String("es"), aws.String(esInstances)

	req, err := c.RequestServiceQuotaIncrease(ctx, &sq.RequestServiceQuotaIncreaseInput{
		ServiceCode: es, QuotaCode: code, DesiredValue: aws.Float64(250), ContextId: aws.String(domainARN),
	})
	require.NoError(t, err)
	assert.Equal(t, sqtypes.AppliedLevelEnumResource, req.RequestedQuota.QuotaRequestedAtLevel)
	require.NotNil(t, req.RequestedQuota.QuotaContext)
	assert.Equal(t, domainARN, aws.ToString(req.RequestedQuota.QuotaContext.ContextId))
	assert.Equal(t, sqtypes.QuotaContextScopeResource, req.RequestedQuota.QuotaContext.ContextScope)
	assert.Equal(t, "AWS::OpenSearchService::Domain", aws.ToString(req.RequestedQuota.QuotaContext.ContextScopeType))

	own, err := c.GetServiceQuota(ctx, &sq.GetServiceQuotaInput{ServiceCode: es, QuotaCode: code, ContextId: aws.String(domainARN)})
	require.NoError(t, err)
	assert.InDelta(t, 250, aws.ToFloat64(own.Quota.Value), 0)

	list, err := c.ListServiceQuotas(ctx, &sq.ListServiceQuotasInput{
		ServiceCode: es, QuotaCode: code, QuotaAppliedAtLevel: sqtypes.AppliedLevelEnumAll,
	})
	require.NoError(t, err)
	require.Len(t, list.Quotas, 2)
	assert.Equal(t, "*", aws.ToString(list.Quotas[0].QuotaContext.ContextId))

	def, err := c.GetAWSDefaultServiceQuota(ctx, &sq.GetAWSDefaultServiceQuotaInput{ServiceCode: es, QuotaCode: code})
	require.NoError(t, err)
	assert.Empty(t, def.Quota.QuotaAppliedAtLevel)
	assert.Nil(t, def.Quota.QuotaContext.ContextId)

	// The history shows account-level requests unless another level is asked for.
	in := &sq.ListRequestedServiceQuotaChangeHistoryInput{ServiceCode: es}
	hist, err := c.ListRequestedServiceQuotaChangeHistory(ctx, in)
	require.NoError(t, err)
	assert.Empty(t, hist.RequestedQuotas)

	in.QuotaRequestedAtLevel = sqtypes.AppliedLevelEnumResource
	hist, err = c.ListRequestedServiceQuotaChangeHistory(ctx, in)
	require.NoError(t, err)
	assert.Len(t, hist.RequestedQuotas, 1)

	rate, err := c.GetServiceQuota(ctx, &sq.GetServiceQuotaInput{ServiceCode: aws.String("kms"), QuotaCode: aws.String("L-32B67F4A")})
	require.NoError(t, err)
	require.NotNil(t, rate.Quota.Period)
	assert.Equal(t, sqtypes.PeriodUnitSecond, rate.Quota.Period.PeriodUnit)
	assert.Equal(t, int32(1), aws.ToInt32(rate.Quota.Period.PeriodValue))
}

func TestSDKTags(t *testing.T) {
	ctx := context.Background()
	c := newServiceQuotasClient(t)
	arn := aws.String(ec2QuotaARN)
	one := []sqtypes.Tag{{Key: aws.String("team"), Value: aws.String("a")}, {Key: aws.String("empty"), Value: aws.String("")}}

	_, err := c.TagResource(ctx, &sq.TagResourceInput{ResourceARN: arn, Tags: one})
	wantCode(t, err, "NoSuchResourceException") // still at its default value

	_, err = c.RequestServiceQuotaIncrease(ctx, increase(ec2Standard, 64))
	require.NoError(t, err)
	_, err = c.TagResource(ctx, &sq.TagResourceInput{ResourceARN: arn, Tags: one})
	require.NoError(t, err)
	_, err = c.UntagResource(ctx, &sq.UntagResourceInput{ResourceARN: arn, TagKeys: []string{"empty"}})
	require.NoError(t, err)

	out, err := c.ListTagsForResource(ctx, &sq.ListTagsForResourceInput{ResourceARN: arn})
	require.NoError(t, err)
	require.Len(t, out.Tags, 1)
	assert.Equal(t, "team", aws.ToString(out.Tags[0].Key))
	assert.Equal(t, "a", aws.ToString(out.Tags[0].Value))

	many := make([]sqtypes.Tag, 50)
	for i := range many {
		many[i] = sqtypes.Tag{Key: aws.String(fmt.Sprintf("k%d", i)), Value: aws.String("v")}
	}

	_, err = c.TagResource(ctx, &sq.TagResourceInput{ResourceARN: arn, Tags: many})
	wantCode(t, err, "TooManyTagsException")

	for key, code := range map[string]string{
		"aws:x": "TagPolicyViolationException", "": "ValidationException", strings.Repeat("k", 129): "ValidationException",
	} {
		_, err = c.TagResource(ctx, &sq.TagResourceInput{ResourceARN: arn, Tags: []sqtypes.Tag{{Key: aws.String(key), Value: aws.String("v")}}})
		wantCode(t, err, code)
	}

	_, err = c.TagResource(ctx, &sq.TagResourceInput{ResourceARN: arn, Tags: []sqtypes.Tag{}})
	wantCode(t, err, "ValidationException")
	_, err = c.TagResource(ctx, &sq.TagResourceInput{
		ResourceARN: arn, Tags: []sqtypes.Tag{{Key: aws.String("k"), Value: aws.String(strings.Repeat("v", 257))}},
	})
	wantCode(t, err, "ValidationException")

	for bad, code := range map[string]string{
		"not-an-arn": "ValidationException",
		"arn:aws:servicequotas:us-east-1:123456789012:ec2/L-NOPE":     "NoSuchResourceException",
		"arn:aws:servicequotas:us-west-2:123456789012:ec2/L-1216C47A": "NoSuchResourceException",
	} {
		_, err = c.ListTagsForResource(ctx, &sq.ListTagsForResourceInput{ResourceARN: aws.String(bad)})
		wantCode(t, err, code)
		_, err = c.UntagResource(ctx, &sq.UntagResourceInput{ResourceARN: aws.String(bad), TagKeys: []string{"k"}})
		wantCode(t, err, code)
	}
}

func TestSDKTemplate(t *testing.T) {
	ctx := context.Background()
	c := newServiceQuotasClient(t)
	region, svc, code := aws.String("us-west-2"), aws.String("ec2"), aws.String(ec2Standard)

	assoc, err := c.GetAssociationForServiceQuotaTemplate(ctx, &sq.GetAssociationForServiceQuotaTemplateInput{})
	require.NoError(t, err)
	assert.Equal(t, sqtypes.ServiceQuotaTemplateAssociationStatusDisassociated, assoc.ServiceQuotaTemplateAssociationStatus)
	_, err = c.DisassociateServiceQuotaTemplate(ctx, &sq.DisassociateServiceQuotaTemplateInput{})
	wantCode(t, err, "ServiceQuotaTemplateNotInUseException")
	_, err = c.AssociateServiceQuotaTemplate(ctx, &sq.AssociateServiceQuotaTemplateInput{})
	require.NoError(t, err)
	assoc, err = c.GetAssociationForServiceQuotaTemplate(ctx, &sq.GetAssociationForServiceQuotaTemplateInput{})
	require.NoError(t, err)
	assert.Equal(t, sqtypes.ServiceQuotaTemplateAssociationStatusAssociated, assoc.ServiceQuotaTemplateAssociationStatus)
	_, err = c.DisassociateServiceQuotaTemplate(ctx, &sq.DisassociateServiceQuotaTemplateInput{})
	require.NoError(t, err)

	put := &sq.PutServiceQuotaIncreaseRequestIntoTemplateInput{
		AwsRegion: region, ServiceCode: svc, QuotaCode: code, DesiredValue: aws.Float64(50),
	}
	added, err := c.PutServiceQuotaIncreaseRequestIntoTemplate(ctx, put)
	require.NoError(t, err)
	assert.Equal(t, "us-west-2", aws.ToString(added.ServiceQuotaIncreaseRequestInTemplate.AwsRegion))

	got, err := c.GetServiceQuotaIncreaseRequestFromTemplate(ctx, &sq.GetServiceQuotaIncreaseRequestFromTemplateInput{
		AwsRegion: region, ServiceCode: svc, QuotaCode: code,
	})
	require.NoError(t, err)
	assert.Equal(t, added.ServiceQuotaIncreaseRequestInTemplate, got.ServiceQuotaIncreaseRequestInTemplate)

	vpc, err := c.ListServiceQuotas(ctx, &sq.ListServiceQuotasInput{ServiceCode: aws.String("vpc")})
	require.NoError(t, err)

	putVPC := func(q *sqtypes.ServiceQuota) error {
		_, err := c.PutServiceQuotaIncreaseRequestIntoTemplate(ctx, &sq.PutServiceQuotaIncreaseRequestIntoTemplateInput{
			AwsRegion: region, ServiceCode: q.ServiceCode, QuotaCode: q.QuotaCode, DesiredValue: aws.Float64(aws.ToFloat64(q.Value) + 1),
		})

		return err
	}

	for i := range 9 {
		require.NoError(t, putVPC(&vpc.Quotas[i]))
	}

	wantCode(t, putVPC(&vpc.Quotas[9]), "QuotaExceededException")

	list, err := c.ListServiceQuotaIncreaseRequestsInTemplate(ctx, &sq.ListServiceQuotaIncreaseRequestsInTemplateInput{
		AwsRegion: region, MaxResults: aws.Int32(4),
	})
	require.NoError(t, err)
	assert.Len(t, list.ServiceQuotaIncreaseRequestInTemplateList, 4)
	assert.NotNil(t, list.NextToken)

	del := &sq.DeleteServiceQuotaIncreaseRequestFromTemplateInput{AwsRegion: region, ServiceCode: svc, QuotaCode: code}
	_, err = c.DeleteServiceQuotaIncreaseRequestFromTemplate(ctx, del)
	require.NoError(t, err)
	_, err = c.DeleteServiceQuotaIncreaseRequestFromTemplate(ctx, del)
	wantCode(t, err, "NoSuchResourceException")

	put.AwsRegion = aws.String("")
	_, err = c.PutServiceQuotaIncreaseRequestIntoTemplate(ctx, put)
	wantCode(t, err, "ValidationException")
}

// Only the shape of a Region is checked, so a Region newer than this code works.
func TestSDKTemplateRejectsAnUnknownRegion(t *testing.T) {
	ctx := context.Background()
	c := newServiceQuotasClient(t)
	put := func(region string) error {
		_, err := c.PutServiceQuotaIncreaseRequestIntoTemplate(ctx, &sq.PutServiceQuotaIncreaseRequestIntoTemplateInput{
			AwsRegion: aws.String(region), ServiceCode: aws.String("ec2"), QuotaCode: aws.String(ec2Standard), DesiredValue: aws.Float64(50),
		})

		return err
	}

	for _, region := range []string{"banana", "us-east", "us-east-1a", "xx-east-1", "us-gov-west-1", "cn-north-1"} {
		wantCode(t, put(region), "IllegalArgumentException")
	}

	list, err := c.ListServiceQuotaIncreaseRequestsInTemplate(ctx, &sq.ListServiceQuotaIncreaseRequestsInTemplateInput{})
	require.NoError(t, err)
	assert.Empty(t, list.ServiceQuotaIncreaseRequestInTemplateList)

	for _, region := range []string{"us-east-1", "ap-southeast-7", "il-central-1", "mx-central-1"} {
		require.NoError(t, put(region), region)
	}
}

func TestSDKTemplateOutsideUSEast1(t *testing.T) {
	ts := httptest.NewServer(awsserver.NewFromProvider(awsprovider.New(config.WithRegion("eu-west-1"))))
	t.Cleanup(ts.Close)

	c := sq.New(sq.Options{Region: "eu-west-1", BaseEndpoint: aws.String(ts.URL), Credentials: aws.AnonymousCredentials{}})

	_, err := c.AssociateServiceQuotaTemplate(context.Background(), &sq.AssociateServiceQuotaTemplateInput{})

	var want *sqtypes.TemplatesNotAvailableInRegionException
	assert.True(t, errors.As(err, &want), "%v", err)
}
