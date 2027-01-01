package cloudfront_test

import (
	"context"
	"fmt"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	awscf "github.com/aws/aws-sdk-go-v2/service/cloudfront"
	cftypes "github.com/aws/aws-sdk-go-v2/service/cloudfront/types"
)

func oacConfig(name, desc string, behavior cftypes.OriginAccessControlSigningBehaviors) *cftypes.OriginAccessControlConfig {
	return &cftypes.OriginAccessControlConfig{
		Name:                          aws.String(name),
		Description:                   aws.String(desc),
		SigningProtocol:               cftypes.OriginAccessControlSigningProtocolsSigv4,
		SigningBehavior:               behavior,
		OriginAccessControlOriginType: cftypes.OriginAccessControlOriginTypesS3,
	}
}

func createOAC(t *testing.T, c *awscf.Client, name string) *awscf.CreateOriginAccessControlOutput {
	t.Helper()

	out, err := c.CreateOriginAccessControl(context.Background(), &awscf.CreateOriginAccessControlInput{
		OriginAccessControlConfig: oacConfig(name, "desc "+name, cftypes.OriginAccessControlSigningBehaviorsAlways),
	})
	if err != nil {
		t.Fatalf("CreateOriginAccessControl %s: %v", name, err)
	}

	return out
}

func TestOriginAccessControlLifecycle(t *testing.T) {
	ctx := context.Background()
	c := newCloudFrontClient(t)

	created := createOAC(t, c, "site-oac")
	id := aws.ToString(created.OriginAccessControl.Id)

	if len(id) != 14 || id[0] != 'E' {
		t.Errorf("id = %q, want 14-char E-prefixed", id)
	}

	if aws.ToString(created.ETag) == "" || aws.ToString(created.Location) == "" {
		t.Errorf("create missing ETag/Location: %q %q", aws.ToString(created.ETag), aws.ToString(created.Location))
	}

	got, err := c.GetOriginAccessControl(ctx, &awscf.GetOriginAccessControlInput{Id: aws.String(id)})
	if err != nil {
		t.Fatalf("GetOriginAccessControl: %v", err)
	}

	cfg := got.OriginAccessControl.OriginAccessControlConfig
	if aws.ToString(cfg.Name) != "site-oac" || aws.ToString(cfg.Description) != "desc site-oac" ||
		cfg.SigningBehavior != cftypes.OriginAccessControlSigningBehaviorsAlways ||
		cfg.SigningProtocol != cftypes.OriginAccessControlSigningProtocolsSigv4 ||
		cfg.OriginAccessControlOriginType != cftypes.OriginAccessControlOriginTypesS3 {
		t.Errorf("config not round-tripped: %+v", cfg)
	}

	gc, err := c.GetOriginAccessControlConfig(ctx, &awscf.GetOriginAccessControlConfigInput{Id: aws.String(id)})
	if err != nil {
		t.Fatalf("GetOriginAccessControlConfig: %v", err)
	}

	if aws.ToString(gc.ETag) != aws.ToString(got.ETag) || aws.ToString(gc.OriginAccessControlConfig.Name) != "site-oac" {
		t.Errorf("config read mismatch: etag %q vs %q", aws.ToString(gc.ETag), aws.ToString(got.ETag))
	}

	upd, err := c.UpdateOriginAccessControl(ctx, &awscf.UpdateOriginAccessControlInput{
		Id:                        aws.String(id),
		IfMatch:                   gc.ETag,
		OriginAccessControlConfig: oacConfig("site-oac", "changed", cftypes.OriginAccessControlSigningBehaviorsNever),
	})
	if err != nil {
		t.Fatalf("UpdateOriginAccessControl: %v", err)
	}

	if aws.ToString(upd.ETag) == aws.ToString(gc.ETag) {
		t.Error("ETag did not rotate on update")
	}

	if aws.ToString(upd.OriginAccessControl.OriginAccessControlConfig.Description) != "changed" {
		t.Errorf("update not applied: %+v", upd.OriginAccessControl.OriginAccessControlConfig)
	}

	if _, err = c.DeleteOriginAccessControl(ctx, &awscf.DeleteOriginAccessControlInput{
		Id: aws.String(id), IfMatch: upd.ETag,
	}); err != nil {
		t.Fatalf("DeleteOriginAccessControl: %v", err)
	}

	_, err = c.GetOriginAccessControl(ctx, &awscf.GetOriginAccessControlInput{Id: aws.String(id)})
	if code := apiErrorCode(t, err); code != "NoSuchOriginAccessControl" {
		t.Errorf("get after delete = %q, want NoSuchOriginAccessControl", code)
	}
}

func TestOriginAccessControlETagGuards(t *testing.T) {
	ctx := context.Background()
	c := newCloudFrontClient(t)

	created := createOAC(t, c, "guarded")
	id := created.OriginAccessControl.Id
	cfg := oacConfig("guarded", "x", cftypes.OriginAccessControlSigningBehaviorsNever)

	_, err := c.UpdateOriginAccessControl(ctx, &awscf.UpdateOriginAccessControlInput{
		Id: id, IfMatch: aws.String("STALEETAG0000"), OriginAccessControlConfig: cfg,
	})
	if code := apiErrorCode(t, err); code != "PreconditionFailed" {
		t.Errorf("update with stale ETag = %q, want PreconditionFailed", code)
	}

	_, err = c.DeleteOriginAccessControl(ctx, &awscf.DeleteOriginAccessControlInput{Id: id, IfMatch: aws.String("STALEETAG0000")})
	if code := apiErrorCode(t, err); code != "PreconditionFailed" {
		t.Errorf("delete with stale ETag = %q, want PreconditionFailed", code)
	}

	_, err = c.DeleteOriginAccessControl(ctx, &awscf.DeleteOriginAccessControlInput{Id: id})
	if code := apiErrorCode(t, err); code != "InvalidIfMatchVersion" {
		t.Errorf("delete without If-Match = %q, want InvalidIfMatchVersion", code)
	}

	_, err = c.UpdateOriginAccessControl(ctx, &awscf.UpdateOriginAccessControlInput{Id: id, OriginAccessControlConfig: cfg})
	if code := apiErrorCode(t, err); code != "InvalidIfMatchVersion" {
		t.Errorf("update without If-Match = %q, want InvalidIfMatchVersion", code)
	}
}

func TestOriginAccessControlDuplicateName(t *testing.T) {
	ctx := context.Background()
	c := newCloudFrontClient(t)

	createOAC(t, c, "dup")

	_, err := c.CreateOriginAccessControl(ctx, &awscf.CreateOriginAccessControlInput{
		OriginAccessControlConfig: oacConfig("dup", "again", cftypes.OriginAccessControlSigningBehaviorsAlways),
	})
	if code := apiErrorCode(t, err); code != "OriginAccessControlAlreadyExists" {
		t.Errorf("duplicate create = %q, want OriginAccessControlAlreadyExists", code)
	}

	other := createOAC(t, c, "other")

	_, err = c.UpdateOriginAccessControl(ctx, &awscf.UpdateOriginAccessControlInput{
		Id:                        other.OriginAccessControl.Id,
		IfMatch:                   other.ETag,
		OriginAccessControlConfig: oacConfig("dup", "rename", cftypes.OriginAccessControlSigningBehaviorsAlways),
	})
	if code := apiErrorCode(t, err); code != "OriginAccessControlAlreadyExists" {
		t.Errorf("rename onto existing name = %q, want OriginAccessControlAlreadyExists", code)
	}
}

func TestOriginAccessControlMissing(t *testing.T) {
	ctx := context.Background()
	c := newCloudFrontClient(t)
	id := aws.String("EMISSING000000")

	_, err := c.GetOriginAccessControl(ctx, &awscf.GetOriginAccessControlInput{Id: id})
	if code := apiErrorCode(t, err); code != "NoSuchOriginAccessControl" {
		t.Errorf("get = %q", code)
	}

	_, err = c.GetOriginAccessControlConfig(ctx, &awscf.GetOriginAccessControlConfigInput{Id: id})
	if code := apiErrorCode(t, err); code != "NoSuchOriginAccessControl" {
		t.Errorf("get config = %q", code)
	}

	_, err = c.UpdateOriginAccessControl(ctx, &awscf.UpdateOriginAccessControlInput{
		Id: id, IfMatch: aws.String("X"), OriginAccessControlConfig: oacConfig("m", "", cftypes.OriginAccessControlSigningBehaviorsNever),
	})
	if code := apiErrorCode(t, err); code != "NoSuchOriginAccessControl" {
		t.Errorf("update = %q", code)
	}

	_, err = c.DeleteOriginAccessControl(ctx, &awscf.DeleteOriginAccessControlInput{Id: id, IfMatch: aws.String("X")})
	if code := apiErrorCode(t, err); code != "NoSuchOriginAccessControl" {
		t.Errorf("delete = %q", code)
	}
}

func TestOriginAccessControlInvalidConfig(t *testing.T) {
	c := newCloudFrontClient(t)

	bad := oacConfig("bad", "", cftypes.OriginAccessControlSigningBehaviors("sometimes"))

	_, err := c.CreateOriginAccessControl(context.Background(), &awscf.CreateOriginAccessControlInput{OriginAccessControlConfig: bad})
	if code := apiErrorCode(t, err); code != "InvalidArgument" {
		t.Errorf("bad SigningBehavior = %q, want InvalidArgument", code)
	}
}

func TestOriginAccessControlListPagination(t *testing.T) {
	ctx := context.Background()
	c := newCloudFrontClient(t)

	const total = 5

	want := make([]string, 0, total)
	for i := range total {
		want = append(want, aws.ToString(createOAC(t, c, fmt.Sprintf("oac-%d", i)).OriginAccessControl.Id))
	}

	var (
		got    []string
		marker *string
		pages  int
	)

	for {
		out, err := c.ListOriginAccessControls(ctx, &awscf.ListOriginAccessControlsInput{
			Marker: marker, MaxItems: aws.Int32(2),
		})
		if err != nil {
			t.Fatalf("ListOriginAccessControls: %v", err)
		}

		pages++

		for _, it := range out.OriginAccessControlList.Items {
			got = append(got, aws.ToString(it.Id))
		}

		if !aws.ToBool(out.OriginAccessControlList.IsTruncated) {
			if out.OriginAccessControlList.NextMarker != nil {
				t.Errorf("last page has NextMarker %q", aws.ToString(out.OriginAccessControlList.NextMarker))
			}

			break
		}

		marker = out.OriginAccessControlList.NextMarker
		if marker == nil {
			t.Fatal("truncated page without NextMarker")
		}
	}

	if pages != 3 {
		t.Errorf("pages = %d, want 3", pages)
	}

	if len(got) != total {
		t.Fatalf("listed %d, want %d", len(got), total)
	}

	for i := range want {
		if got[i] != want[i] {
			t.Errorf("item %d = %q, want %q (creation order)", i, got[i], want[i])
		}
	}

	all, err := c.ListOriginAccessControls(ctx, &awscf.ListOriginAccessControlsInput{})
	if err != nil {
		t.Fatalf("list all: %v", err)
	}

	if aws.ToInt32(all.OriginAccessControlList.Quantity) != total || aws.ToBool(all.OriginAccessControlList.IsTruncated) {
		t.Errorf("unpaged list: quantity %d truncated %v", aws.ToInt32(all.OriginAccessControlList.Quantity),
			aws.ToBool(all.OriginAccessControlList.IsTruncated))
	}
}

func TestOriginAccessControlInUse(t *testing.T) {
	ctx := context.Background()
	c := newCloudFrontClient(t)

	oac := createOAC(t, c, "in-use")

	cfg := sampleDistConfig("oac-dist", "uses oac", true)
	cfg.Origins.Items[0].S3OriginConfig = &cftypes.S3OriginConfig{OriginAccessIdentity: aws.String("")}
	cfg.Origins.Items[0].OriginAccessControlId = oac.OriginAccessControl.Id

	dist, err := c.CreateDistribution(ctx, &awscf.CreateDistributionInput{DistributionConfig: cfg})
	if err != nil {
		t.Fatalf("CreateDistribution: %v", err)
	}

	_, err = c.DeleteOriginAccessControl(ctx, &awscf.DeleteOriginAccessControlInput{
		Id: oac.OriginAccessControl.Id, IfMatch: oac.ETag,
	})
	if code := apiErrorCode(t, err); code != "OriginAccessControlInUse" {
		t.Fatalf("delete while referenced = %q, want OriginAccessControlInUse", code)
	}

	disabled := sampleDistConfig("oac-dist", "uses oac", false)
	disabled.Origins.Items[0].OriginAccessControlId = oac.OriginAccessControl.Id

	upd, err := c.UpdateDistribution(ctx, &awscf.UpdateDistributionInput{
		Id: dist.Distribution.Id, IfMatch: dist.ETag, DistributionConfig: disabled,
	})
	if err != nil {
		t.Fatalf("UpdateDistribution: %v", err)
	}

	if _, err = c.DeleteDistribution(ctx, &awscf.DeleteDistributionInput{Id: dist.Distribution.Id, IfMatch: upd.ETag}); err != nil {
		t.Fatalf("DeleteDistribution: %v", err)
	}

	if _, err = c.DeleteOriginAccessControl(ctx, &awscf.DeleteOriginAccessControlInput{
		Id: oac.OriginAccessControl.Id, IfMatch: oac.ETag,
	}); err != nil {
		t.Fatalf("delete after distribution removed: %v", err)
	}
}

func TestDistributionWithUnknownOriginAccessControl(t *testing.T) {
	c := newCloudFrontClient(t)

	cfg := sampleDistConfig("oac-missing", "bad oac", true)
	cfg.Origins.Items[0].OriginAccessControlId = aws.String("ENOPE000000000")

	_, err := c.CreateDistribution(context.Background(), &awscf.CreateDistributionInput{DistributionConfig: cfg})
	if code := apiErrorCode(t, err); code != "InvalidOriginAccessControl" {
		t.Errorf("create with unknown OAC = %q, want InvalidOriginAccessControl", code)
	}
}
