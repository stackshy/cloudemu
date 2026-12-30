package servicequotas

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/idgen"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
	ctdriver "github.com/stackshy/cloudemu/v2/services/cloudtrail/driver"
	"github.com/stackshy/cloudemu/v2/services/servicequotas/driver"
)

const (
	ec2Standard = "L-1216C47A"
	esInstances = "L-6408ABDE"
	domainARN   = "arn:aws:es:us-east-1:123456789012:domain/d1"
)

func num(v float64) *float64 { return &v }

func newClocked(delay time.Duration) (*Mock, *config.FakeClock) {
	clock := config.NewFakeClock(time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC))
	r := New(config.NewOptions(config.WithClock(clock)))
	r.SetReviewDelay(delay)

	return r, clock
}

func getApplied(t *testing.T, m *Mock, serviceCode, quotaCode, contextID string) (*driver.Quota, error) {
	t.Helper()

	return m.GetServiceQuotaForContext(t.Context(), &driver.GetQuotaInput{
		ServiceCode: serviceCode, QuotaCode: quotaCode, ContextID: contextID,
	})
}

func listApplied(t *testing.T, m *Mock, serviceCode, quotaCode, level string) []driver.Quota {
	t.Helper()

	quotas, next, err := m.ListServiceQuotasPage(t.Context(), &driver.ListQuotasInput{
		ServiceCode: serviceCode, QuotaCode: quotaCode, AppliedAtLevel: level,
	})
	require.NoError(t, err)
	require.Empty(t, next)

	return quotas
}

func arnOf(m *Mock, serviceCode, quotaCode string) string {
	return idgen.AWSARN(arnService, m.opts.Region, m.opts.AccountID, quotaKey(serviceCode, quotaCode))
}

func tagQuota(t *testing.T, m *Mock, serviceCode, quotaCode string, tags map[string]string) error {
	t.Helper()

	in := make([]driver.Tag, 0, len(tags))
	for k, v := range tags {
		in = append(in, driver.Tag{Key: k, Value: &v})
	}

	return m.TagResource(t.Context(), arnOf(m, serviceCode, quotaCode), in)
}

func untagQuota(t *testing.T, m *Mock, serviceCode, quotaCode string, keys []string) error {
	t.Helper()

	return m.UntagResource(t.Context(), arnOf(m, serviceCode, quotaCode), keys)
}

func tagsOf(t *testing.T, m *Mock, serviceCode, quotaCode string) (map[string]string, error) {
	t.Helper()

	tags, err := m.ListTagsForResource(t.Context(), arnOf(m, serviceCode, quotaCode))
	out := map[string]string{}

	for _, tag := range tags {
		out[tag.Key] = *tag.Value
	}

	return out, err
}

func putTemplate(t *testing.T, m *Mock, region, serviceCode, quotaCode string, desired float64) (*driver.TemplateRequest, error) {
	t.Helper()

	return m.PutServiceQuotaIncreaseRequestIntoTemplate(t.Context(), &driver.PutTemplateRequestInput{
		TemplateKey: driver.TemplateKey{Region: region, ServiceCode: serviceCode, QuotaCode: quotaCode}, DesiredValue: &desired,
	})
}

func getTemplate(t *testing.T, m *Mock, region, serviceCode, quotaCode string) (*driver.TemplateRequest, error) {
	t.Helper()

	return m.GetServiceQuotaIncreaseRequestFromTemplate(t.Context(),
		driver.TemplateKey{Region: region, ServiceCode: serviceCode, QuotaCode: quotaCode})
}

func deleteTemplate(t *testing.T, m *Mock, region, serviceCode, quotaCode string) error {
	t.Helper()

	return m.DeleteServiceQuotaIncreaseRequestFromTemplate(t.Context(),
		driver.TemplateKey{Region: region, ServiceCode: serviceCode, QuotaCode: quotaCode})
}

func listTemplate(t *testing.T, m *Mock, region, serviceCode string) []driver.TemplateRequest {
	t.Helper()

	reqs, _, err := m.ListServiceQuotaIncreaseRequestsInTemplate(t.Context(),
		&driver.ListTemplateRequestsInput{Region: region, ServiceCode: serviceCode})
	require.NoError(t, err)

	return reqs
}

func templateAssociated(t *testing.T, m *Mock) bool {
	t.Helper()

	status, err := m.GetAssociationForServiceQuotaTemplate(t.Context())
	require.NoError(t, err)

	return status == driver.TemplateAssociated
}

func takeState(ctx context.Context, m *Mock) (json.RawMessage, error) {
	seg, err := snapshottest.Take(ctx, m, snapshot.Options{})

	return seg.State, err
}

// fakeTrail is a CloudTrail with one trail that logs, and the bus it feeds.
type fakeTrail struct {
	history   []ctdriver.Event
	published []*statusRecord
	onRecord  func()
}

func (f *fakeTrail) RecordEvent(e *ctdriver.Event) {
	if f.onRecord != nil {
		f.onRecord()
	}

	f.history = append(f.history, *e)
}

func (*fakeTrail) DescribeTrails(context.Context, []string) ([]ctdriver.Trail, error) {
	return []ctdriver.Trail{{Name: "main"}}, nil
}

func (*fakeTrail) GetTrailStatus(context.Context, string) (*ctdriver.TrailStatus, error) {
	return &ctdriver.TrailStatus{IsLogging: true}, nil
}

func (f *fakeTrail) PublishServiceEvent(_ context.Context, _, _ string, detail any, _ []string) {
	record, _ := detail.(*statusRecord)
	f.published = append(f.published, record)
}

func TestCatalogIsWellFormed(t *testing.T) {
	r := newRegistry()
	code := regexp.MustCompile(`^L-[0-9A-F]{8}$`)
	seen := map[string]string{}

	all := listAll(t, r, "")
	require.Greater(t, len(all), 500)

	for i := range all {
		q := &all[i]
		assert.Regexp(t, code, q.QuotaCode)
		assert.NotEmpty(t, q.QuotaName, q.QuotaCode)
		assert.NotEmpty(t, q.ServiceName, q.QuotaCode)
		assert.GreaterOrEqual(t, q.DefaultValue, float64(0), q.QuotaCode)
		assert.Empty(t, seen[q.QuotaCode], "%s is listed twice", q.QuotaCode)
		seen[q.QuotaCode] = q.ServiceCode
	}

	services := r.services()
	require.Greater(t, len(services), 30)

	for i := 1; i < len(services); i++ {
		assert.Less(t, services[i-1].Code, services[i].Code)
	}

	assert.True(t, hasService(r, "ec2"))
	assert.False(t, hasService(r, "nope"))
}

func TestApprovalAppliesTheValue(t *testing.T) {
	r, _ := newClocked(0)

	cr, err := r.RequestServiceQuotaIncrease(t.Context(), "ec2", ec2Standard, 64)
	require.NoError(t, err)
	assert.Equal(t, driver.StatusPending, cr.Status, "the request is returned as recorded")

	got, err := r.GetRequestedServiceQuotaChange(t.Context(), cr.ID)
	require.NoError(t, err)
	assert.Equal(t, driver.StatusApproved, got.Status)

	q, err := r.GetServiceQuota(t.Context(), "ec2", ec2Standard)
	require.NoError(t, err)
	assert.Equal(t, float64(64), q.Value)
	assert.Equal(t, float64(5), q.DefaultValue)
}

func TestReviewDelayAndTick(t *testing.T) {
	r, clock := newClocked(3 * time.Second)

	trail := &fakeTrail{onRecord: func() {
		// The event is sent without the lock, so the receiver can change the service.
		assert.NoError(t, r.SetQuotaValue("s3", "L-DC2B2D3D", 12000))
	}}
	r.SetTrail(trail)
	r.SetEventPublisher(trail)

	cr, err := r.RequestServiceQuotaIncrease(t.Context(), "ec2", ec2Standard, 64)
	require.NoError(t, err)

	q, err := r.GetServiceQuota(t.Context(), "ec2", ec2Standard)
	require.NoError(t, err)
	assert.Equal(t, float64(5), q.Value, "a pending request changes nothing")

	_, err = r.RequestServiceQuotaIncrease(t.Context(), "ec2", ec2Standard, 128)
	assert.True(t, cerrors.IsAlreadyExists(err), "one open request per quota: %v", err)
	assert.False(t, r.Tick(t.Context(), clock.Now()))

	clock.Advance(3 * time.Second)
	assert.True(t, r.Tick(t.Context(), clock.Now()))
	assert.False(t, r.Tick(t.Context(), clock.Now()))

	require.Len(t, trail.history, 1)
	require.Len(t, trail.published, 1)
	assert.Equal(t, cr.ID, trail.published[0].ServiceEventDetails.RequestID)
	assert.Equal(t, string(driver.StatusApproved), trail.published[0].ServiceEventDetails.NewStatus)
	assert.Equal(t, clock.Now().Format(time.RFC3339), trail.published[0].EventTime)

	got, err := r.GetRequestedServiceQuotaChange(t.Context(), cr.ID)
	require.NoError(t, err)
	assert.Equal(t, clock.Now(), got.LastUpdated)
}

func TestManualReview(t *testing.T) {
	ctx := context.Background()
	r, clock := newClocked(ManualReview)

	cr, err := r.RequestServiceQuotaIncrease(t.Context(), "ec2", ec2Standard, 64)
	require.NoError(t, err)
	clock.Advance(1000 * time.Hour)
	assert.False(t, r.Tick(t.Context(), clock.Now()))

	_, err = r.ResolveRequest(ctx, cr.ID, driver.StatusPending)
	assert.True(t, cerrors.IsInvalidArgument(err))

	_, err = r.ResolveRequest(ctx, "missing", driver.StatusDenied)
	assert.True(t, cerrors.IsNotFound(err))

	withCase, err := r.CreateSupportCase(ctx, cr.ID)
	require.NoError(t, err)
	assert.Equal(t, driver.StatusCaseOpened, withCase.Status)
	assert.NotEmpty(t, withCase.CaseID)

	_, err = r.CreateSupportCase(ctx, cr.ID)
	assert.True(t, cerrors.IsAlreadyExists(err))

	denied, err := r.ResolveRequest(ctx, cr.ID, driver.StatusDenied)
	require.NoError(t, err)
	assert.Equal(t, driver.StatusDenied, denied.Status)
	assert.Equal(t, withCase.CaseID, denied.CaseID)

	q, err := r.GetServiceQuota(t.Context(), "ec2", ec2Standard)
	require.NoError(t, err)
	assert.Equal(t, float64(5), q.Value)

	_, err = r.ResolveRequest(ctx, cr.ID, driver.StatusApproved)
	assert.True(t, cerrors.IsFailedPrecondition(err), "a decided request cannot change")
	_, err = r.CreateSupportCase(ctx, cr.ID)
	assert.True(t, cerrors.IsFailedPrecondition(err))

	next, err := r.RequestServiceQuotaIncrease(t.Context(), "ec2", ec2Standard, 65)
	require.NoError(t, err)
	_, err = r.ResolveRequest(ctx, next.ID, driver.StatusApproved)
	require.NoError(t, err)

	q, err = r.GetServiceQuota(t.Context(), "ec2", ec2Standard)
	require.NoError(t, err)
	assert.Equal(t, float64(65), q.Value)
}

func TestSupportCaseNotAllowed(t *testing.T) {
	r, _ := newClocked(0)

	cr, err := r.RequestServiceQuotaIncreaseWithOptions(context.Background(), &driver.IncreaseInput{
		ServiceCode: "ec2", QuotaCode: ec2Standard, DesiredValue: num(10), NoSupportCase: true,
	})
	require.NoError(t, err)

	got, err := r.GetRequestedServiceQuotaChange(t.Context(), cr.ID)
	require.NoError(t, err)
	assert.Equal(t, driver.StatusNotApproved, got.Status)

	q, err := r.GetServiceQuota(t.Context(), "ec2", ec2Standard)
	require.NoError(t, err)
	assert.Equal(t, float64(5), q.Value)
}

func TestResourceLevelQuota(t *testing.T) {
	ctx := context.Background()
	r, _ := newClocked(0)
	in := driver.IncreaseInput{ServiceCode: "es", QuotaCode: esInstances, DesiredValue: num(250), ContextID: domainARN}

	_, err := r.RequestServiceQuotaIncreaseWithOptions(ctx, &in)
	require.NoError(t, err)

	own, err := getApplied(t, r, "es", esInstances, domainARN)
	require.NoError(t, err)
	assert.Equal(t, float64(250), own.Value)
	assert.Equal(t, driver.LevelResource, own.AppliedAtLevel)
	assert.Equal(t, domainARN, own.Context.ID)

	other, err := getApplied(t, r, "es", esInstances, domainARN+"2")
	require.NoError(t, err)
	assert.Equal(t, float64(200), other.Value)
	assert.Equal(t, driver.LevelAccount, other.AppliedAtLevel)
	assert.Equal(t, driver.ContextAll, other.Context.ID)

	assert.Len(t, listApplied(t, r, "es", esInstances, ""), 1)
	assert.Len(t, listApplied(t, r, "es", "", driver.LevelResource), 1)
	assert.Len(t, listApplied(t, r, "es", esInstances, driver.LevelAll), 2)

	in.DesiredValue = num(250)
	_, err = r.RequestServiceQuotaIncreaseWithOptions(ctx, &in)
	assert.True(t, cerrors.IsInvalidArgument(err), "must exceed the resource's own value")

	bad := in
	bad.ContextID, bad.DesiredValue = "not-an-arn", num(300)
	cr, err := r.RequestServiceQuotaIncreaseWithOptions(ctx, &bad)
	require.NoError(t, err)
	got, err := r.GetRequestedServiceQuotaChange(t.Context(), cr.ID)
	require.NoError(t, err)
	assert.Equal(t, driver.StatusInvalidRequest, got.Status)

	_, err = r.RequestServiceQuotaIncreaseWithOptions(ctx, &driver.IncreaseInput{ServiceCode: "ec2", QuotaCode: ec2Standard, DesiredValue: num(9), ContextID: domainARN})
	assert.True(t, cerrors.IsInvalidArgument(err), "an account-level quota takes no resource")
	_, err = getApplied(t, r, "ec2", ec2Standard, domainARN)
	assert.True(t, cerrors.IsInvalidArgument(err))
}

func TestTags(t *testing.T) {
	r, _ := newClocked(0)

	assert.True(t, cerrors.IsNotFound(tagQuota(t, r, "ec2", ec2Standard, map[string]string{"a": "1"})), "a default quota cannot be tagged")
	assert.True(t, cerrors.IsNotFound(tagQuota(t, r, "ec2", "L-NOPE", map[string]string{"a": "1"})))
	assert.True(t, cerrors.IsNotFound(untagQuota(t, r, "ec2", "L-NOPE", []string{"a"})))

	_, err := tagsOf(t, r, "ec2", "L-NOPE")
	assert.True(t, cerrors.IsNotFound(err))

	_, err = r.RequestServiceQuotaIncrease(t.Context(), "ec2", ec2Standard, 64)
	require.NoError(t, err)

	in := map[string]string{"a": "1", "b": "2"}
	require.NoError(t, tagQuota(t, r, "ec2", ec2Standard, in))

	in["a"] = "changed by the caller"
	got, err := tagsOf(t, r, "ec2", ec2Standard)
	require.NoError(t, err)
	assert.Equal(t, map[string]string{"a": "1", "b": "2"}, got)

	got["a"] = "changed by the reader"

	many := map[string]string{}
	for i := range 49 {
		many[fmt.Sprintf("k%d", i)] = ""
	}

	err = tagQuota(t, r, "ec2", ec2Standard, many)
	assert.Equal(t, cerrors.ResourceExhausted, cerrors.GetCode(err))
	require.NoError(t, untagQuota(t, r, "ec2", ec2Standard, []string{"b", "missing"}))

	got, err = tagsOf(t, r, "ec2", ec2Standard)
	require.NoError(t, err)
	assert.Equal(t, map[string]string{"a": "1"}, got)
}

func TestTemplate(t *testing.T) {
	r, _ := newClocked(0)

	assert.False(t, templateAssociated(t, r))
	assert.True(t, cerrors.IsFailedPrecondition(r.DisassociateServiceQuotaTemplate(t.Context())))
	require.NoError(t, r.AssociateServiceQuotaTemplate(t.Context()))
	assert.True(t, templateAssociated(t, r))
	require.NoError(t, r.DisassociateServiceQuotaTemplate(t.Context()))

	_, err := putTemplate(t, r, "us-east-1", "ec2", ec2Standard, 5)
	assert.True(t, cerrors.IsInvalidArgument(err), "must exceed the default")
	_, err = putTemplate(t, r, "us-east-1", "ec2", "L-NOPE", 5)
	assert.True(t, cerrors.IsNotFound(err))

	vpc := listAll(t, r, "vpc")
	for i := range 10 {
		_, err = putTemplate(t, r, "us-west-2", "vpc", vpc[i].QuotaCode, vpc[i].DefaultValue+1)
		require.NoError(t, err)
	}

	_, err = putTemplate(t, r, "us-east-1", "ec2", ec2Standard, 50)
	assert.Equal(t, cerrors.ResourceExhausted, cerrors.GetCode(err))
	_, err = putTemplate(t, r, "us-west-2", "vpc", vpc[0].QuotaCode, vpc[0].DefaultValue+9)
	require.NoError(t, err, "replacing an entry needs no room")

	got, err := getTemplate(t, r, "us-west-2", "vpc", vpc[0].QuotaCode)
	require.NoError(t, err)
	assert.Equal(t, vpc[0].DefaultValue+9, got.DesiredValue)

	assert.Len(t, listTemplate(t, r, "", ""), 10)
	assert.Empty(t, listTemplate(t, r, "us-east-1", ""))
	assert.Empty(t, listTemplate(t, r, "", "ec2"))

	require.NoError(t, deleteTemplate(t, r, "us-west-2", "vpc", vpc[0].QuotaCode))
	assert.True(t, cerrors.IsNotFound(deleteTemplate(t, r, "us-west-2", "vpc", vpc[0].QuotaCode)))
	_, err = getTemplate(t, r, "us-west-2", "vpc", vpc[0].QuotaCode)
	assert.True(t, cerrors.IsNotFound(err))
}

func TestSnapshotRoundTrip(t *testing.T) {
	ctx := context.Background()
	src, clock := newClocked(time.Minute)

	src.SetQuota(&driver.Quota{ServiceCode: "mine", ServiceName: "Mine", QuotaCode: "L-1", DefaultValue: 3, Adjustable: true})
	err := src.SetQuotaValue("s3", "L-DC2B2D3D", 12000)
	require.NoError(t, err)
	require.NoError(t, tagQuota(t, src, "s3", "L-DC2B2D3D", map[string]string{"team": "a"}))
	require.NoError(t, src.AssociateServiceQuotaTemplate(t.Context()))
	_, err = putTemplate(t, src, "us-east-1", "ec2", ec2Standard, 50)
	require.NoError(t, err)

	pending, err := src.RequestServiceQuotaIncreaseWithOptions(ctx, &driver.IncreaseInput{ServiceCode: "es", QuotaCode: esInstances, DesiredValue: num(300), ContextID: domainARN})
	require.NoError(t, err)

	raw, err := takeState(ctx, src)
	require.NoError(t, err)

	dst := New(config.NewOptions(config.WithClock(clock)))
	require.NoError(t, dst.Restore(ctx, snapshot.Segment{State: raw}))

	again, err := takeState(ctx, dst)
	require.NoError(t, err)
	assert.JSONEq(t, string(raw), string(again))

	assert.True(t, hasService(dst, "mine"))
	assert.True(t, templateAssociated(t, dst))

	tags, err := tagsOf(t, dst, "s3", "L-DC2B2D3D")
	require.NoError(t, err)
	assert.Equal(t, map[string]string{"team": "a"}, tags)

	got, err := dst.GetRequestedServiceQuotaChange(t.Context(), pending.ID)
	require.NoError(t, err)
	assert.Equal(t, pending, got)

	clock.Advance(time.Minute)

	q, err := getApplied(t, dst, "es", esInstances, domainARN)
	require.NoError(t, err)
	assert.Equal(t, float64(300), q.Value, "a review in progress finishes after a restore")

	// An empty snapshot still leaves a usable registry.
	require.NoError(t, dst.Restore(ctx, snapshot.Segment{State: json.RawMessage(`{"applied":{"gone/L-0":4}}`)}))
	assert.False(t, hasService(dst, "mine"))
	assert.Empty(t, history(t, dst, "", ""))
	_, err = putTemplate(t, dst, "us-east-1", "ec2", ec2Standard, 50)
	require.NoError(t, err)
	assert.Error(t, dst.Restore(ctx, snapshot.Segment{State: json.RawMessage(`[`)}))
}

func TestConcurrentUse(t *testing.T) {
	ctx := context.Background()
	r, _ := newClocked(0)

	var wg sync.WaitGroup
	for i := range 8 {
		wg.Go(func() {
			for j := range 20 {
				_, _ = r.RequestServiceQuotaIncrease(t.Context(), "ec2", ec2Standard, float64(100*j+i+6))
				_ = tagQuota(t, r, "ec2", ec2Standard, map[string]string{"k": "v"})
				_, _ = tagsOf(t, r, "ec2", ec2Standard)
				_ = listApplied(t, r, "ec2", "", driver.LevelAll)
				_, _ = putTemplate(t, r, "us-east-1", "ec2", ec2Standard, 50)
				_, _ = takeState(ctx, r)
				r.Tick(t.Context(), time.Now())
			}
		})
	}

	wg.Wait()
	assert.NotEmpty(t, history(t, r, "ec2", ec2Standard))
}

// A service without catalog quotas is still a service of the registry. The codes
// here are all of those the emulator serves that Service Quotas integrates with.
func TestServicesWithoutCatalogQuotasAreKnown(t *testing.T) {
	r := newRegistry()
	names := map[string]string{}

	for _, s := range r.services() {
		assert.NotContains(t, names, s.Code)
		assert.NotEmpty(t, s.Name, s.Code)
		names[s.Code] = s.Name
	}

	for _, code := range []string{
		"aoss", "appflow", "appsync", "aps", "bedrock", "cassandra", "ce", "cloudtrail", "codeartifact", "config",
		"elasticmapreduce", "firehose", "fis", "geo", "globalaccelerator", "grafana", "guardduty", "healthlake", "kendra",
		"kinesis", "kinesisvideo", "memorydb", "redshift", "resource-explorer-2", "sagemaker", "scheduler",
		"secretsmanager", "servicequotas", "sns", "sqs", "ssm", "states", "timestream", "vpc-lattice",
	} {
		assert.NotEmpty(t, names[code], code)
		assert.True(t, hasService(r, code), code)
		assert.Empty(t, listAll(t, r, code), code)
	}

	assert.Equal(t, "AWS Secrets Manager", names["secretsmanager"])
	assert.False(t, hasService(r, "unknown"), "a code that is no service")

	// A quota a caller adds does not rename or repeat the service.
	r.SetQuota(&driver.Quota{ServiceCode: "secretsmanager", ServiceName: "A", QuotaCode: "L-1", DefaultValue: 1})
	assert.Len(t, r.services(), len(names))
	assert.Contains(t, r.services(), driver.Service{Code: "secretsmanager", Name: "AWS Secrets Manager"})
}

func TestCatalogHasEC2SpotAndAcceleratedQuotas(t *testing.T) {
	r := newRegistry()

	for code, want := range map[string]float64{
		"L-34B43A08": 5, // Standard Spot requests
		"L-3819A6DF": 0, // G and VT Spot requests
		"L-7212CCBC": 0, // P Spot requests
		"L-DB2E81BA": 0, // On-Demand G and VT
		"L-417A185B": 0, // On-Demand P
	} {
		q, err := r.GetServiceQuota(t.Context(), "ec2", code)
		require.NoError(t, err, code)
		assert.InDelta(t, want, q.DefaultValue, 0, code)
		assert.True(t, q.Adjustable, code)

		_, err = r.RequestServiceQuotaIncrease(t.Context(), "ec2", code, 64)
		require.NoError(t, err, code)

		q, err = r.GetServiceQuota(t.Context(), "ec2", code)
		require.NoError(t, err, code)
		assert.InDelta(t, 64, q.Value, 0, code)
	}
}

func TestRestoreBringsBackAReplacedBuiltInQuota(t *testing.T) {
	ctx := context.Background()

	for name, override := range map[string]float64{"default value": 0, "applied value": 80} {
		t.Run(name, func(t *testing.T) {
			r := newRegistry()

			if override != 0 {
				err := r.SetQuotaValue("ec2", ec2Standard, override)
				require.NoError(t, err)
			}

			want, err := r.GetServiceQuota(t.Context(), "ec2", ec2Standard)
			require.NoError(t, err)

			before, err := takeState(ctx, r)
			require.NoError(t, err)

			r.SetQuota(&driver.Quota{ServiceCode: "ec2", ServiceName: "Mine", QuotaCode: ec2Standard, DefaultValue: 9})
			require.NoError(t, r.Restore(ctx, snapshot.Segment{State: before}))

			got, err := r.GetServiceQuota(t.Context(), "ec2", ec2Standard)
			require.NoError(t, err)
			assert.Equal(t, want, got)

			after, err := takeState(ctx, r)
			require.NoError(t, err)
			assert.JSONEq(t, string(before), string(after))
		})
	}
}
