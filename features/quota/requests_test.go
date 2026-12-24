package quota_test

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
	"github.com/stackshy/cloudemu/v2/features/quota"
)

const (
	ec2Standard = "L-1216C47A"
	esInstances = "L-6408ABDE"
	domainARN   = "arn:aws:es:us-east-1:123456789012:domain/d1"
)

func newClocked(delay time.Duration) (*quota.Registry, *config.FakeClock) {
	clock := config.NewFakeClock(time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC))
	r := quota.NewAWSDefaults(clock)
	r.SetReviewDelay(delay)

	return r, clock
}

func TestCatalogIsWellFormed(t *testing.T) {
	r := quota.NewAWSDefaults(nil)
	code := regexp.MustCompile(`^L-[0-9A-F]{8}$`)
	seen := map[string]string{}

	all := r.List("")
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

	services := r.Services()
	require.Greater(t, len(services), 30)

	for i := 1; i < len(services); i++ {
		assert.Less(t, services[i-1].Code, services[i].Code)
	}

	assert.True(t, r.HasService("ec2"))
	assert.False(t, r.HasService("nope"))
}

func TestApprovalAppliesTheValue(t *testing.T) {
	r, _ := newClocked(0)

	cr, err := r.RequestIncrease("ec2", ec2Standard, 64)
	require.NoError(t, err)
	assert.Equal(t, quota.StatusPending, cr.Status, "the request is returned as recorded")

	got, err := r.ChangeRequestByID(cr.ID)
	require.NoError(t, err)
	assert.Equal(t, quota.StatusApproved, got.Status)

	q, err := r.Get("ec2", ec2Standard)
	require.NoError(t, err)
	assert.Equal(t, float64(64), q.Value)
	assert.Equal(t, float64(5), q.DefaultValue)
}

func TestReviewDelayAndTick(t *testing.T) {
	r, clock := newClocked(3 * time.Second)

	var changes []quota.ChangeRequest

	r.OnStatusChange(func(_ context.Context, cr quota.ChangeRequest) {
		// The hook runs without the lock, so it can read the registry.
		_, err := r.Get(cr.ServiceCode, cr.QuotaCode)
		assert.NoError(t, err)

		changes = append(changes, cr)
	})

	cr, err := r.RequestIncrease("ec2", ec2Standard, 64)
	require.NoError(t, err)

	q, err := r.Get("ec2", ec2Standard)
	require.NoError(t, err)
	assert.Equal(t, float64(5), q.Value, "a pending request changes nothing")

	_, err = r.RequestIncrease("ec2", ec2Standard, 128)
	assert.True(t, cerrors.IsAlreadyExists(err), "one open request per quota: %v", err)
	assert.False(t, r.Tick(clock.Now()))

	clock.Advance(3 * time.Second)
	assert.True(t, r.Tick(clock.Now()))
	assert.False(t, r.Tick(clock.Now()))

	require.Len(t, changes, 1)
	assert.Equal(t, cr.ID, changes[0].ID)
	assert.Equal(t, quota.StatusApproved, changes[0].Status)
	assert.Equal(t, clock.Now(), changes[0].LastUpdated)
}

func TestManualReview(t *testing.T) {
	ctx := context.Background()
	r, clock := newClocked(quota.ManualReview)

	cr, err := r.RequestIncrease("ec2", ec2Standard, 64)
	require.NoError(t, err)
	clock.Advance(1000 * time.Hour)
	assert.False(t, r.Tick(clock.Now()))

	_, err = r.ResolveRequest(ctx, cr.ID, quota.StatusPending)
	assert.True(t, cerrors.IsInvalidArgument(err))

	_, err = r.ResolveRequest(ctx, "missing", quota.StatusDenied)
	assert.True(t, cerrors.IsNotFound(err))

	withCase, err := r.OpenSupportCase(ctx, cr.ID)
	require.NoError(t, err)
	assert.Equal(t, quota.StatusCaseOpened, withCase.Status)
	assert.NotEmpty(t, withCase.CaseID)

	_, err = r.OpenSupportCase(ctx, cr.ID)
	assert.True(t, cerrors.IsAlreadyExists(err))

	denied, err := r.ResolveRequest(ctx, cr.ID, quota.StatusDenied)
	require.NoError(t, err)
	assert.Equal(t, quota.StatusDenied, denied.Status)
	assert.Equal(t, withCase.CaseID, denied.CaseID)

	q, err := r.Get("ec2", ec2Standard)
	require.NoError(t, err)
	assert.Equal(t, float64(5), q.Value)

	_, err = r.ResolveRequest(ctx, cr.ID, quota.StatusApproved)
	assert.True(t, cerrors.IsFailedPrecondition(err), "a decided request cannot change")
	_, err = r.OpenSupportCase(ctx, cr.ID)
	assert.True(t, cerrors.IsFailedPrecondition(err))

	next, err := r.RequestIncrease("ec2", ec2Standard, 65)
	require.NoError(t, err)
	_, err = r.ResolveRequest(ctx, next.ID, quota.StatusApproved)
	require.NoError(t, err)

	q, err = r.Get("ec2", ec2Standard)
	require.NoError(t, err)
	assert.Equal(t, float64(65), q.Value)
}

func TestSupportCaseNotAllowed(t *testing.T) {
	r, _ := newClocked(0)

	cr, err := r.Request(context.Background(), &quota.IncreaseInput{
		ServiceCode: "ec2", QuotaCode: ec2Standard, DesiredValue: 10, NoSupportCase: true,
	})
	require.NoError(t, err)

	got, err := r.ChangeRequestByID(cr.ID)
	require.NoError(t, err)
	assert.Equal(t, quota.StatusNotApproved, got.Status)

	q, err := r.Get("ec2", ec2Standard)
	require.NoError(t, err)
	assert.Equal(t, float64(5), q.Value)
}

func TestResourceLevelQuota(t *testing.T) {
	ctx := context.Background()
	r, _ := newClocked(0)
	in := quota.IncreaseInput{ServiceCode: "es", QuotaCode: esInstances, DesiredValue: 250, ContextID: domainARN}

	_, err := r.Request(ctx, &in)
	require.NoError(t, err)

	own, err := r.GetApplied("es", esInstances, domainARN)
	require.NoError(t, err)
	assert.Equal(t, float64(250), own.Value)
	assert.Equal(t, quota.LevelResource, own.AppliedAtLevel)
	assert.Equal(t, domainARN, own.Context.ID)

	other, err := r.GetApplied("es", esInstances, domainARN+"2")
	require.NoError(t, err)
	assert.Equal(t, float64(200), other.Value)
	assert.Equal(t, quota.LevelAccount, other.AppliedAtLevel)
	assert.Equal(t, quota.ContextAll, other.Context.ID)

	assert.Len(t, r.ListApplied("es", esInstances, ""), 1)
	assert.Len(t, r.ListApplied("es", "", quota.LevelResource), 1)
	assert.Len(t, r.ListApplied("es", esInstances, quota.LevelAll), 2)

	in.DesiredValue = 250
	_, err = r.Request(ctx, &in)
	assert.True(t, cerrors.IsInvalidArgument(err), "must exceed the resource's own value")

	bad := in
	bad.ContextID, bad.DesiredValue = "not-an-arn", 300
	cr, err := r.Request(ctx, &bad)
	require.NoError(t, err)
	got, err := r.ChangeRequestByID(cr.ID)
	require.NoError(t, err)
	assert.Equal(t, quota.StatusInvalidRequest, got.Status)

	_, err = r.Request(ctx, &quota.IncreaseInput{ServiceCode: "ec2", QuotaCode: ec2Standard, DesiredValue: 9, ContextID: domainARN})
	assert.True(t, cerrors.IsInvalidArgument(err), "an account-level quota takes no resource")
	_, err = r.GetApplied("ec2", ec2Standard, domainARN)
	assert.True(t, cerrors.IsInvalidArgument(err))
}

func TestTags(t *testing.T) {
	r, _ := newClocked(0)

	assert.True(t, cerrors.IsNotFound(r.Tag("ec2", ec2Standard, map[string]string{"a": "1"})), "a default quota cannot be tagged")
	assert.True(t, cerrors.IsNotFound(r.Tag("ec2", "L-NOPE", nil)))
	assert.True(t, cerrors.IsNotFound(r.Untag("ec2", "L-NOPE", nil)))

	_, err := r.Tags("ec2", "L-NOPE")
	assert.True(t, cerrors.IsNotFound(err))

	_, err = r.RequestIncrease("ec2", ec2Standard, 64)
	require.NoError(t, err)

	in := map[string]string{"a": "1", "b": "2"}
	require.NoError(t, r.Tag("ec2", ec2Standard, in))

	in["a"] = "changed by the caller"
	got, err := r.Tags("ec2", ec2Standard)
	require.NoError(t, err)
	assert.Equal(t, map[string]string{"a": "1", "b": "2"}, got)

	got["a"] = "changed by the reader"

	many := map[string]string{}
	for i := range 49 {
		many[fmt.Sprintf("k%d", i)] = ""
	}

	err = r.Tag("ec2", ec2Standard, many)
	assert.Equal(t, cerrors.ResourceExhausted, cerrors.GetCode(err))
	require.NoError(t, r.Untag("ec2", ec2Standard, []string{"b", "missing"}))

	got, err = r.Tags("ec2", ec2Standard)
	require.NoError(t, err)
	assert.Equal(t, map[string]string{"a": "1"}, got)
}

func TestTemplate(t *testing.T) {
	r, _ := newClocked(0)

	assert.False(t, r.TemplateAssociated())
	assert.True(t, cerrors.IsFailedPrecondition(r.DisassociateTemplate()))
	r.AssociateTemplate()
	assert.True(t, r.TemplateAssociated())
	require.NoError(t, r.DisassociateTemplate())

	_, err := r.PutTemplateRequest("us-east-1", "ec2", ec2Standard, 5)
	assert.True(t, cerrors.IsInvalidArgument(err), "must exceed the default")
	_, err = r.PutTemplateRequest("us-east-1", "ec2", "L-NOPE", 5)
	assert.True(t, cerrors.IsNotFound(err))

	vpc := r.List("vpc")
	for i := range 10 {
		_, err = r.PutTemplateRequest("us-west-2", "vpc", vpc[i].QuotaCode, vpc[i].DefaultValue+1)
		require.NoError(t, err)
	}

	_, err = r.PutTemplateRequest("us-east-1", "ec2", ec2Standard, 50)
	assert.Equal(t, cerrors.ResourceExhausted, cerrors.GetCode(err))
	_, err = r.PutTemplateRequest("us-west-2", "vpc", vpc[0].QuotaCode, vpc[0].DefaultValue+9)
	require.NoError(t, err, "replacing an entry needs no room")

	got, err := r.TemplateRequestFor("us-west-2", "vpc", vpc[0].QuotaCode)
	require.NoError(t, err)
	assert.Equal(t, vpc[0].DefaultValue+9, got.DesiredValue)

	assert.Len(t, r.TemplateRequests("", ""), 10)
	assert.Empty(t, r.TemplateRequests("us-east-1", ""))
	assert.Empty(t, r.TemplateRequests("", "ec2"))

	require.NoError(t, r.DeleteTemplateRequest("us-west-2", "vpc", vpc[0].QuotaCode))
	assert.True(t, cerrors.IsNotFound(r.DeleteTemplateRequest("us-west-2", "vpc", vpc[0].QuotaCode)))
	_, err = r.TemplateRequestFor("us-west-2", "vpc", vpc[0].QuotaCode)
	assert.True(t, cerrors.IsNotFound(err))
}

func TestSnapshotRoundTrip(t *testing.T) {
	ctx := context.Background()
	src, clock := newClocked(time.Minute)

	src.Set(&quota.Quota{ServiceCode: "mine", ServiceName: "Mine", QuotaCode: "L-1", DefaultValue: 3, Adjustable: true})
	_, err := src.SetOverride("s3", "L-DC2B2D3D", 12000)
	require.NoError(t, err)
	require.NoError(t, src.Tag("s3", "L-DC2B2D3D", map[string]string{"team": "a"}))
	src.AssociateTemplate()
	_, err = src.PutTemplateRequest("us-east-1", "ec2", ec2Standard, 50)
	require.NoError(t, err)

	pending, err := src.Request(ctx, &quota.IncreaseInput{ServiceCode: "es", QuotaCode: esInstances, DesiredValue: 300, ContextID: domainARN})
	require.NoError(t, err)

	raw, err := src.Snapshot(ctx, false)
	require.NoError(t, err)

	dst := quota.NewAWSDefaults(clock)
	require.NoError(t, dst.Restore(ctx, raw))

	again, err := dst.Snapshot(ctx, false)
	require.NoError(t, err)
	assert.JSONEq(t, string(raw), string(again))

	assert.True(t, dst.HasService("mine"))
	assert.True(t, dst.TemplateAssociated())

	tags, err := dst.Tags("s3", "L-DC2B2D3D")
	require.NoError(t, err)
	assert.Equal(t, map[string]string{"team": "a"}, tags)

	got, err := dst.ChangeRequestByID(pending.ID)
	require.NoError(t, err)
	assert.Equal(t, pending, got)

	clock.Advance(time.Minute)

	q, err := dst.GetApplied("es", esInstances, domainARN)
	require.NoError(t, err)
	assert.Equal(t, float64(300), q.Value, "a review in progress finishes after a restore")

	// An empty snapshot still leaves a usable registry.
	require.NoError(t, dst.Restore(ctx, json.RawMessage(`{"applied":{"gone/L-0":4}}`)))
	assert.False(t, dst.HasService("mine"))
	assert.Empty(t, dst.History("", ""))
	_, err = dst.PutTemplateRequest("us-east-1", "ec2", ec2Standard, 50)
	require.NoError(t, err)
	assert.Error(t, dst.Restore(ctx, json.RawMessage(`[`)))
}

func TestConcurrentUse(t *testing.T) {
	ctx := context.Background()
	r, _ := newClocked(0)

	var wg sync.WaitGroup
	for i := range 8 {
		wg.Go(func() {
			for j := range 20 {
				_, _ = r.RequestIncrease("ec2", ec2Standard, float64(100*j+i+6))
				_ = r.Tag("ec2", ec2Standard, map[string]string{"k": "v"})
				_, _ = r.Tags("ec2", ec2Standard)
				_ = r.ListApplied("ec2", "", quota.LevelAll)
				_, _ = r.PutTemplateRequest("us-east-1", "ec2", ec2Standard, 50)
				_, _ = r.Snapshot(ctx, false)
				r.Tick(time.Now())
			}
		})
	}

	wg.Wait()
	assert.NotEmpty(t, r.History("ec2", ec2Standard))
}

// A service without catalog quotas is still a service of the registry. The codes
// here are all of those the emulator serves that Service Quotas integrates with.
func TestServicesWithoutCatalogQuotasAreKnown(t *testing.T) {
	r := quota.NewAWSDefaults(nil)
	names := map[string]string{}

	for _, s := range r.Services() {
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
		assert.True(t, r.HasService(code), code)
		assert.Empty(t, r.List(code), code)
	}

	assert.Equal(t, "AWS Secrets Manager", names["secretsmanager"])
	assert.False(t, quota.New(nil).HasService("sqs"), "an empty registry knows no service")

	// A quota a caller adds does not rename or repeat the service.
	r.Set(&quota.Quota{ServiceCode: "secretsmanager", ServiceName: "A", QuotaCode: "L-1", DefaultValue: 1})
	assert.Len(t, r.Services(), len(names))
	assert.Contains(t, r.Services(), quota.Service{Code: "secretsmanager", Name: "AWS Secrets Manager"})
}

func TestCatalogHasEC2SpotAndAcceleratedQuotas(t *testing.T) {
	r := quota.NewAWSDefaults(nil)

	for code, want := range map[string]float64{
		"L-34B43A08": 5, // Standard Spot requests
		"L-3819A6DF": 0, // G and VT Spot requests
		"L-7212CCBC": 0, // P Spot requests
		"L-DB2E81BA": 0, // On-Demand G and VT
		"L-417A185B": 0, // On-Demand P
	} {
		q, err := r.Get("ec2", code)
		require.NoError(t, err, code)
		assert.InDelta(t, want, q.DefaultValue, 0, code)
		assert.True(t, q.Adjustable, code)

		_, err = r.RequestIncrease("ec2", code, 64)
		require.NoError(t, err, code)

		q, err = r.Get("ec2", code)
		require.NoError(t, err, code)
		assert.InDelta(t, 64, q.Value, 0, code)
	}
}

func TestRestoreBringsBackAReplacedBuiltInQuota(t *testing.T) {
	ctx := context.Background()

	for name, override := range map[string]float64{"default value": 0, "applied value": 80} {
		t.Run(name, func(t *testing.T) {
			r := quota.NewAWSDefaults(nil)

			if override != 0 {
				_, err := r.SetOverride("ec2", ec2Standard, override)
				require.NoError(t, err)
			}

			want, err := r.Get("ec2", ec2Standard)
			require.NoError(t, err)

			before, err := r.Snapshot(ctx, false)
			require.NoError(t, err)

			r.Set(&quota.Quota{ServiceCode: "ec2", ServiceName: "Mine", QuotaCode: ec2Standard, DefaultValue: 9})
			require.NoError(t, r.Restore(ctx, before))

			got, err := r.Get("ec2", ec2Standard)
			require.NoError(t, err)
			assert.Equal(t, want, got)

			after, err := r.Snapshot(ctx, false)
			require.NoError(t, err)
			assert.JSONEq(t, string(before), string(after))
		})
	}
}
