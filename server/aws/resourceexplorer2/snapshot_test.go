package resourceexplorer2_test

import (
	"context"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	rex "github.com/aws/aws-sdk-go-v2/service/resourceexplorer2"
	rextypes "github.com/aws/aws-sdk-go-v2/service/resourceexplorer2/types"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/persist"
	"github.com/stackshy/cloudemu/v2/persist/persisttest"
	awsprovider "github.com/stackshy/cloudemu/v2/providers/aws"
	awsserver "github.com/stackshy/cloudemu/v2/server/aws"
)

func rexClientFor(t *testing.T, cloud *awsprovider.Provider) *rex.Client {
	t.Helper()

	ts := httptest.NewServer(awsserver.New(awsserver.DriversFrom(cloud)))
	t.Cleanup(ts.Close)

	return newREXClient(t, ts.URL)
}

// failOperation fails one Resource Explorer operation.
type failOperation string

func (op failOperation) Intercept(ctx context.Context, c *config.Call, next func(context.Context) error) error {
	if c.Service == "resourceexplorer2" && c.Operation == string(op) {
		return cerrors.New(cerrors.NotFound, "injected fault")
	}

	return next(ctx)
}

// TestInterceptorReachesResourceExplorer proves a fault rule reaches the
// operations the handler serves, reads of the default view included.
func TestInterceptorReachesResourceExplorer(t *testing.T) {
	ctx := context.Background()
	c := rexClientFor(t, cloudemu.NewAWS(config.WithInterceptors(failOperation("GetDefaultView"))))

	if _, err := c.GetDefaultView(ctx, &rex.GetDefaultViewInput{}); err == nil || !strings.Contains(err.Error(), "injected fault") {
		t.Fatalf("GetDefaultView under a fault rule = %v, want the injected fault", err)
	}

	if _, err := c.ListViews(ctx, &rex.ListViewsInput{}); err != nil {
		t.Fatalf("ListViews has no rule: %v", err)
	}
}

// TestViewsSurviveProviderRestore drives the real client: a view, the
// region's index and the default view read back the same from a server over
// a provider restored the way a --persist restart does.
func TestViewsSurviveProviderRestore(t *testing.T) {
	ctx := context.Background()
	src := cloudemu.NewAWS()
	c := rexClientFor(t, src)

	idx, err := c.CreateIndex(ctx, &rex.CreateIndexInput{Tags: map[string]string{"env": "prod"}})
	if err != nil {
		t.Fatalf("CreateIndex: %v", err)
	}

	view, err := c.CreateView(ctx, &rex.CreateViewInput{
		ViewName: aws.String("kept"), Filters: &rextypes.SearchFilter{FilterString: aws.String("service:s3")},
	})
	if err != nil {
		t.Fatalf("CreateView: %v", err)
	}

	viewARN := aws.ToString(view.View.ViewArn)
	if _, err := c.AssociateDefaultView(ctx, &rex.AssociateDefaultViewInput{ViewArn: aws.String(viewARN)}); err != nil {
		t.Fatalf("AssociateDefaultView: %v", err)
	}

	srcServices, err := src.SnapshotServices()
	if err != nil {
		t.Fatal(err)
	}

	snap, err := persisttest.Save(ctx, srcServices, persist.Options{})
	if err != nil {
		t.Fatalf("export: %v", err)
	}

	dst := cloudemu.NewAWS()
	dstServices, err := dst.SnapshotServices()
	if err != nil {
		t.Fatal(err)
	}

	if err := persisttest.Load(ctx, dstServices, snap); err != nil {
		t.Fatalf("restore: %v", err)
	}

	r := rexClientFor(t, dst)

	got, err := r.GetView(ctx, &rex.GetViewInput{ViewArn: aws.String(viewARN)})
	if err != nil || aws.ToString(got.View.Filters.FilterString) != "service:s3" {
		t.Fatalf("GetView after restore = %+v, err %v", got, err)
	}

	gotIdx, err := r.GetIndex(ctx, &rex.GetIndexInput{})
	if err != nil || aws.ToString(gotIdx.Arn) != aws.ToString(idx.Arn) || gotIdx.Tags["env"] != "prod" {
		t.Fatalf("GetIndex after restore = %+v, err %v, want ARN %s", gotIdx, err, aws.ToString(idx.Arn))
	}

	def, err := r.GetDefaultView(ctx, &rex.GetDefaultViewInput{})
	if err != nil || aws.ToString(def.ViewArn) != viewARN {
		t.Fatalf("GetDefaultView after restore = %v, err %v, want %s", aws.ToString(def.ViewArn), err, viewARN)
	}
}
