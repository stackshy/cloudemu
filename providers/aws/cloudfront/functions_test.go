package cloudfront_test

import (
	"context"
	"strings"
	"testing"

	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
	"github.com/stackshy/cloudemu/v2/services/cloudfront/driver"
)

func fnInput(name, code string) *driver.FunctionInput {
	return &driver.FunctionInput{Name: name, Runtime: driver.RuntimeJS2, Comment: "c", Code: []byte(code)}
}

func TestFunctionStagesAndPublish(t *testing.T) {
	ctx := context.Background()
	m := newMock()

	f, err := m.CreateFunction(ctx, fnInput("fn", "function handler(e){return e.request;}"))
	requireNoError(t, err)

	if f.Stage != driver.StageDevelopment || f.Status != driver.FunctionUnpublished ||
		f.ARN != "arn:aws:cloudfront::123456789012:function/fn" {
		t.Errorf("created = %+v", f)
	}

	_, err = m.CreateFunction(ctx, fnInput("fn", "x"))
	wantErr(t, err, driver.ErrFunctionAlreadyExists)

	_, err = m.DescribeFunction(ctx, "fn", driver.StageLive)
	wantErr(t, err, driver.ErrNoSuchFunctionExists)

	_, err = m.DescribeFunction(ctx, "fn", "BOGUS")
	wantErr(t, err, driver.ErrInvalidArgument)

	_, err = m.PublishFunction(ctx, "fn", "stale")
	wantErr(t, err, driver.ErrPreconditionFailed)

	_, err = m.PublishFunction(ctx, "fn", "")
	wantErr(t, err, driver.ErrInvalidIfMatchVersion)

	live, err := m.PublishFunction(ctx, "fn", f.ETag)
	requireNoError(t, err)

	if live.Stage != driver.StageLive || live.Status != driver.FunctionUnassociated || string(live.Code) != string(f.Code) {
		t.Errorf("published = %+v", live)
	}

	upd, err := m.UpdateFunction(ctx, "fn", f.ETag, fnInput("fn", "function handler(e){return e.request;} //2"))
	requireNoError(t, err)

	if upd.ETag == f.ETag || !upd.CreatedTime.Equal(f.CreatedTime) {
		t.Errorf("update = %+v", upd)
	}

	stillLive, err := m.DescribeFunction(ctx, "fn", driver.StageLive)
	requireNoError(t, err)

	if string(stillLive.Code) != string(f.Code) {
		t.Errorf("live changed by update: %q", stillLive.Code)
	}

	_, err = m.UpdateFunction(ctx, "fn", f.ETag, fnInput("fn", "y"))
	wantErr(t, err, driver.ErrPreconditionFailed)
}

func TestFunctionValidation(t *testing.T) {
	ctx := context.Background()
	m := newMock()

	bad := []*driver.FunctionInput{
		{Name: "bad name!", Runtime: driver.RuntimeJS2, Code: []byte("x")},
		{Name: "n", Runtime: "nodejs", Code: []byte("x")},
		{Name: "n", Runtime: driver.RuntimeJS2},
	}

	for i, in := range bad {
		if _, err := m.CreateFunction(ctx, in); err == nil || !strings.Contains(err.Error(), "invalid argument") {
			t.Errorf("case %d: err = %v, want InvalidArgument", i, err)
		}
	}

	big := make([]byte, 10*1024+1)
	_, err := m.CreateFunction(ctx, &driver.FunctionInput{Name: "big", Runtime: driver.RuntimeJS1, Code: big})
	wantErr(t, err, driver.ErrFunctionSizeLimitExceeded)

	_, err = m.CreateFunction(ctx, &driver.FunctionInput{Name: "big2", Runtime: driver.RuntimeJS2, Code: big})
	requireNoError(t, err)
}

func TestFunctionInUseByDistribution(t *testing.T) {
	ctx := context.Background()
	m := newMock()

	f, err := m.CreateFunction(ctx, fnInput("fn", "function handler(e){return e.request;}"))
	requireNoError(t, err)

	cfg := sampleConfig + `<DefaultCacheBehavior><TargetOriginId>o1</TargetOriginId><FunctionAssociations><Quantity>1</Quantity>` +
		`<Items><FunctionAssociation><EventType>viewer-request</EventType><FunctionARN>` + f.ARN +
		`</FunctionARN></FunctionAssociation></Items></FunctionAssociations></DefaultCacheBehavior>`

	_, err = m.CreateDistribution(ctx, &driver.CreateDistributionInput{CallerReference: "ref-1", ConfigXML: []byte(cfg)})
	wantErr(t, err, driver.ErrInvalidFunctionAssociation)

	_, err = m.PublishFunction(ctx, "fn", f.ETag)
	requireNoError(t, err)

	dist, err := m.CreateDistribution(ctx, &driver.CreateDistributionInput{CallerReference: "ref-1", ConfigXML: []byte(cfg)})
	requireNoError(t, err)

	got, err := m.DescribeFunction(ctx, "fn", "")
	requireNoError(t, err)

	if got.Status != driver.FunctionAssociated {
		t.Errorf("status = %q, want ASSOCIATED", got.Status)
	}

	wantErr(t, m.DeleteFunction(ctx, "fn", got.ETag), driver.ErrFunctionInUse)

	_, err = m.CreateDistribution(ctx, &driver.CreateDistributionInput{
		CallerReference: "ref-2", ConfigXML: []byte(strings.Replace(cfg, "function/fn", "function/missing", 1)),
	})
	wantErr(t, err, driver.ErrInvalidFunctionAssociation)

	_, err = m.UpdateDistribution(ctx, &driver.UpdateDistributionInput{
		ID: dist.ID, IfMatch: dist.ETag, CallerReference: "ref-1", ConfigXML: []byte(sampleConfig),
	})
	requireNoError(t, err)

	wantErr(t, m.DeleteFunction(ctx, "fn", "stale"), driver.ErrPreconditionFailed)

	live, err := m.DescribeFunction(ctx, "fn", driver.StageLive)
	requireNoError(t, err)

	wantErr(t, m.DeleteFunction(ctx, "fn", live.ETag), driver.ErrPreconditionFailed)
	requireNoError(t, m.DeleteFunction(ctx, "fn", got.ETag))
	wantErr(t, m.DeleteFunction(ctx, "fn", got.ETag), driver.ErrNoSuchFunctionExists)
}

func TestFunctionListAndTags(t *testing.T) {
	ctx := context.Background()
	m := newMock()

	for _, n := range []string{"a", "b", "c"} {
		_, err := m.CreateFunction(ctx, fnInput(n, "x"))
		requireNoError(t, err)
	}

	page, next, err := m.ListFunctions(ctx, "", "", 2)
	requireNoError(t, err)

	if len(page) != 2 || next != "b" {
		t.Fatalf("page = %d next = %q", len(page), next)
	}

	live, _, err := m.ListFunctions(ctx, driver.StageLive, "", 10)
	requireNoError(t, err)

	if len(live) != 0 {
		t.Errorf("live list = %d, want 0 (nothing published)", len(live))
	}

	arn := page[0].ARN
	requireNoError(t, m.TagResource(ctx, arn, map[string]string{"k": "v", "x": "y"}))
	requireNoError(t, m.UntagResource(ctx, arn, []string{"x"}))

	tags, err := m.ListTagsForResource(ctx, arn)
	requireNoError(t, err)

	if len(tags) != 1 || tags["k"] != "v" {
		t.Errorf("tags = %v", tags)
	}

	wantErr(t, m.TagResource(ctx, "arn:aws:cloudfront::123456789012:function/zzz", nil), driver.ErrNoSuchResource)
}

func TestTestFunctionNeedsEngine(t *testing.T) {
	ctx := context.Background()
	m := newMock()

	f, err := m.CreateFunction(ctx, fnInput("fn", "x"))
	requireNoError(t, err)

	wantErr(t, m.TestFunction(ctx, "fn", "stale", "", []byte("{}")), driver.ErrPreconditionFailed)
	wantErr(t, m.TestFunction(ctx, "nope", f.ETag, "", []byte("{}")), driver.ErrNoSuchFunctionExists)
	wantErr(t, m.TestFunction(ctx, "fn", f.ETag, driver.StageLive, []byte("{}")), driver.ErrNoSuchFunctionExists)
	wantErr(t, m.TestFunction(ctx, "fn", f.ETag, "", nil), driver.ErrInvalidArgument)
	wantErr(t, m.TestFunction(ctx, "fn", f.ETag, "", []byte("{}")), driver.ErrTestFunctionFailed)
}

func TestFunctionsSnapshotRestore(t *testing.T) {
	ctx := context.Background()
	m := newMock()

	f, err := m.CreateFunction(ctx, fnInput("fn", "code"))
	requireNoError(t, err)

	_, err = m.PublishFunction(ctx, "fn", f.ETag)
	requireNoError(t, err)

	data, err := snapshottest.Take(ctx, m, snapshot.Options{})
	requireNoError(t, err)

	restored := newMock()
	requireNoError(t, restored.Restore(ctx, data))

	live, err := restored.DescribeFunction(ctx, "fn", driver.StageLive)
	requireNoError(t, err)

	if string(live.Code) != "code" {
		t.Errorf("restored live code = %q", live.Code)
	}
}
