package cloudfront_test

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/pem"
	"fmt"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	awscf "github.com/aws/aws-sdk-go-v2/service/cloudfront"
	cftypes "github.com/aws/aws-sdk-go-v2/service/cloudfront/types"
)

func testPEM(t *testing.T) string {
	t.Helper()

	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}

	der, err := x509.MarshalPKIXPublicKey(&key.PublicKey)
	if err != nil {
		t.Fatal(err)
	}

	return string(pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: der}))
}

func wantCode(t *testing.T, err error, code string) {
	t.Helper()

	if err == nil {
		t.Fatalf("want error %s, got nil", code)
	}

	if got := apiErrorCode(t, err); got != code {
		t.Errorf("error code = %s, want %s (%v)", got, code, err)
	}
}

func TestOriginAccessIdentitySDK(t *testing.T) {
	ctx := context.Background()
	c := newCloudFrontClient(t)

	created, err := c.CreateCloudFrontOriginAccessIdentity(ctx, &awscf.CreateCloudFrontOriginAccessIdentityInput{
		CloudFrontOriginAccessIdentityConfig: &cftypes.CloudFrontOriginAccessIdentityConfig{
			CallerReference: aws.String("r1"), Comment: aws.String("first"),
		},
	})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}

	id := aws.ToString(created.CloudFrontOriginAccessIdentity.Id)
	if aws.ToString(created.ETag) == "" || aws.ToString(created.Location) == "" ||
		aws.ToString(created.CloudFrontOriginAccessIdentity.S3CanonicalUserId) == "" {
		t.Errorf("create response incomplete: %+v", created)
	}

	again, err := c.CreateCloudFrontOriginAccessIdentity(ctx, &awscf.CreateCloudFrontOriginAccessIdentityInput{
		CloudFrontOriginAccessIdentityConfig: &cftypes.CloudFrontOriginAccessIdentityConfig{
			CallerReference: aws.String("r1"), Comment: aws.String("first"),
		},
	})
	if err != nil || aws.ToString(again.CloudFrontOriginAccessIdentity.Id) != id || aws.ToString(again.ETag) != aws.ToString(created.ETag) {
		t.Fatalf("identical create should return the original: %v %+v", err, again)
	}

	_, err = c.CreateCloudFrontOriginAccessIdentity(ctx, &awscf.CreateCloudFrontOriginAccessIdentityInput{
		CloudFrontOriginAccessIdentityConfig: &cftypes.CloudFrontOriginAccessIdentityConfig{
			CallerReference: aws.String("r1"), Comment: aws.String("dup"),
		},
	})
	wantCode(t, err, "CloudFrontOriginAccessIdentityAlreadyExists")

	cfg, err := c.GetCloudFrontOriginAccessIdentityConfig(ctx, &awscf.GetCloudFrontOriginAccessIdentityConfigInput{Id: aws.String(id)})
	if err != nil || aws.ToString(cfg.CloudFrontOriginAccessIdentityConfig.Comment) != "first" {
		t.Fatalf("GetConfig: %v %+v", err, cfg)
	}

	_, err = c.UpdateCloudFrontOriginAccessIdentity(ctx, &awscf.UpdateCloudFrontOriginAccessIdentityInput{
		Id: aws.String(id), IfMatch: aws.String("stale"),
		CloudFrontOriginAccessIdentityConfig: &cftypes.CloudFrontOriginAccessIdentityConfig{
			CallerReference: aws.String("r1"), Comment: aws.String("x"),
		},
	})
	wantCode(t, err, "PreconditionFailed")

	upd, err := c.UpdateCloudFrontOriginAccessIdentity(ctx, &awscf.UpdateCloudFrontOriginAccessIdentityInput{
		Id: aws.String(id), IfMatch: cfg.ETag,
		CloudFrontOriginAccessIdentityConfig: &cftypes.CloudFrontOriginAccessIdentityConfig{
			CallerReference: aws.String("r1"), Comment: aws.String("second"),
		},
	})
	if err != nil || aws.ToString(upd.CloudFrontOriginAccessIdentity.CloudFrontOriginAccessIdentityConfig.Comment) != "second" {
		t.Fatalf("Update: %v %+v", err, upd)
	}

	list, err := c.ListCloudFrontOriginAccessIdentities(ctx, &awscf.ListCloudFrontOriginAccessIdentitiesInput{})
	if err != nil || aws.ToInt32(list.CloudFrontOriginAccessIdentityList.Quantity) != 1 ||
		aws.ToString(list.CloudFrontOriginAccessIdentityList.Items[0].Comment) != "second" {
		t.Fatalf("List: %v %+v", err, list)
	}

	_, err = c.DeleteCloudFrontOriginAccessIdentity(ctx, &awscf.DeleteCloudFrontOriginAccessIdentityInput{Id: aws.String(id)})
	wantCode(t, err, "InvalidIfMatchVersion")

	_, err = c.DeleteCloudFrontOriginAccessIdentity(ctx, &awscf.DeleteCloudFrontOriginAccessIdentityInput{Id: aws.String(id), IfMatch: upd.ETag})
	if err != nil {
		t.Fatalf("Delete: %v", err)
	}

	_, err = c.GetCloudFrontOriginAccessIdentity(ctx, &awscf.GetCloudFrontOriginAccessIdentityInput{Id: aws.String(id)})
	wantCode(t, err, "NoSuchCloudFrontOriginAccessIdentity")
}

func TestPublicKeyAndKeyGroupSDK(t *testing.T) {
	ctx := context.Background()
	c := newCloudFrontClient(t)

	_, err := c.CreatePublicKey(ctx, &awscf.CreatePublicKeyInput{PublicKeyConfig: &cftypes.PublicKeyConfig{
		CallerReference: aws.String("r"), Name: aws.String("bad"), EncodedKey: aws.String("nope"),
	}})
	wantCode(t, err, "InvalidArgument")

	pk, err := c.CreatePublicKey(ctx, &awscf.CreatePublicKeyInput{PublicKeyConfig: &cftypes.PublicKeyConfig{
		CallerReference: aws.String("r"), Name: aws.String("pk"), EncodedKey: aws.String(testPEM(t)), Comment: aws.String("c"),
	}})
	if err != nil {
		t.Fatalf("CreatePublicKey: %v", err)
	}

	pkID := aws.ToString(pk.PublicKey.Id)

	got, err := c.GetPublicKey(ctx, &awscf.GetPublicKeyInput{Id: aws.String(pkID)})
	if err != nil || aws.ToString(got.PublicKey.PublicKeyConfig.Name) != "pk" || got.PublicKey.CreatedTime == nil {
		t.Fatalf("GetPublicKey: %v %+v", err, got)
	}

	if _, err = c.GetPublicKeyConfig(ctx, &awscf.GetPublicKeyConfigInput{Id: aws.String(pkID)}); err != nil {
		t.Fatalf("GetPublicKeyConfig: %v", err)
	}

	kg, err := c.CreateKeyGroup(ctx, &awscf.CreateKeyGroupInput{KeyGroupConfig: &cftypes.KeyGroupConfig{
		Name: aws.String("kg"), Items: []string{pkID}, Comment: aws.String("kgc"),
	}})
	if err != nil {
		t.Fatalf("CreateKeyGroup: %v", err)
	}

	kgID := aws.ToString(kg.KeyGroup.Id)

	_, err = c.CreateKeyGroup(ctx, &awscf.CreateKeyGroupInput{KeyGroupConfig: &cftypes.KeyGroupConfig{
		Name: aws.String("kg"), Items: []string{pkID},
	}})
	wantCode(t, err, "KeyGroupAlreadyExists")

	_, err = c.CreateKeyGroup(ctx, &awscf.CreateKeyGroupInput{KeyGroupConfig: &cftypes.KeyGroupConfig{
		Name: aws.String("kg2"), Items: []string{"KMISSING"},
	}})
	wantCode(t, err, "InvalidArgument")

	_, err = c.UpdatePublicKey(ctx, &awscf.UpdatePublicKeyInput{
		Id: aws.String(pkID), IfMatch: pk.ETag,
		PublicKeyConfig: &cftypes.PublicKeyConfig{
			CallerReference: aws.String("r"), Name: aws.String("pk"), EncodedKey: aws.String(testPEM(t)),
		},
	})
	wantCode(t, err, "CannotChangeImmutablePublicKeyFields")

	_, err = c.DeletePublicKey(ctx, &awscf.DeletePublicKeyInput{Id: aws.String(pkID), IfMatch: pk.ETag})
	wantCode(t, err, "PublicKeyInUse")

	kgs, err := c.ListKeyGroups(ctx, &awscf.ListKeyGroupsInput{})
	if err != nil || aws.ToInt32(kgs.KeyGroupList.Quantity) != 1 ||
		len(kgs.KeyGroupList.Items[0].KeyGroup.KeyGroupConfig.Items) != 1 {
		t.Fatalf("ListKeyGroups: %v %+v", err, kgs)
	}

	upd, err := c.UpdateKeyGroup(ctx, &awscf.UpdateKeyGroupInput{
		Id: aws.String(kgID), IfMatch: kg.ETag,
		KeyGroupConfig: &cftypes.KeyGroupConfig{Name: aws.String("kg-renamed"), Items: []string{pkID}},
	})
	if err != nil || aws.ToString(upd.KeyGroup.KeyGroupConfig.Name) != "kg-renamed" {
		t.Fatalf("UpdateKeyGroup: %v %+v", err, upd)
	}

	pks, err := c.ListPublicKeys(ctx, &awscf.ListPublicKeysInput{})
	if err != nil || aws.ToInt32(pks.PublicKeyList.Quantity) != 1 || aws.ToString(pks.PublicKeyList.Items[0].Name) != "pk" {
		t.Fatalf("ListPublicKeys: %v %+v", err, pks)
	}

	if _, err = c.DeleteKeyGroup(ctx, &awscf.DeleteKeyGroupInput{Id: aws.String(kgID), IfMatch: upd.ETag}); err != nil {
		t.Fatalf("DeleteKeyGroup: %v", err)
	}

	if _, err = c.DeletePublicKey(ctx, &awscf.DeletePublicKeyInput{Id: aws.String(pkID), IfMatch: pk.ETag}); err != nil {
		t.Fatalf("DeletePublicKey: %v", err)
	}

	_, err = c.GetKeyGroup(ctx, &awscf.GetKeyGroupInput{Id: aws.String(kgID)})
	wantCode(t, err, "NoSuchResource")

	_, err = c.GetPublicKey(ctx, &awscf.GetPublicKeyInput{Id: aws.String(pkID)})
	wantCode(t, err, "NoSuchPublicKey")
}

func TestKeyGroupInUseByDistributionSDK(t *testing.T) {
	ctx := context.Background()
	c := newCloudFrontClient(t)

	pk, err := c.CreatePublicKey(ctx, &awscf.CreatePublicKeyInput{PublicKeyConfig: &cftypes.PublicKeyConfig{
		CallerReference: aws.String("r"), Name: aws.String("pk"), EncodedKey: aws.String(testPEM(t)),
	}})
	if err != nil {
		t.Fatal(err)
	}

	kg, err := c.CreateKeyGroup(ctx, &awscf.CreateKeyGroupInput{KeyGroupConfig: &cftypes.KeyGroupConfig{
		Name: aws.String("kg"), Items: []string{aws.ToString(pk.PublicKey.Id)},
	}})
	if err != nil {
		t.Fatal(err)
	}

	cfg := sampleDistConfig("d1", "d", false)
	cfg.DefaultCacheBehavior.TrustedKeyGroups = &cftypes.TrustedKeyGroups{
		Enabled: aws.Bool(true), Quantity: aws.Int32(1), Items: []string{aws.ToString(kg.KeyGroup.Id)},
	}

	dist, err := c.CreateDistribution(ctx, &awscf.CreateDistributionInput{DistributionConfig: cfg})
	if err != nil {
		t.Fatalf("CreateDistribution: %v", err)
	}

	_, err = c.DeleteKeyGroup(ctx, &awscf.DeleteKeyGroupInput{Id: kg.KeyGroup.Id, IfMatch: kg.ETag})
	wantCode(t, err, "ResourceInUse")

	by, err := c.ListDistributionsByKeyGroup(ctx, &awscf.ListDistributionsByKeyGroupInput{KeyGroupId: kg.KeyGroup.Id})
	if err != nil || aws.ToInt32(by.DistributionIdList.Quantity) != 1 || by.DistributionIdList.Items[0] != aws.ToString(dist.Distribution.Id) {
		t.Fatalf("ListDistributionsByKeyGroup: %v %+v", err, by)
	}

	cfg.DefaultCacheBehavior.TrustedKeyGroups.Items = []string{"missing"}
	_, err = c.CreateDistribution(ctx, &awscf.CreateDistributionInput{DistributionConfig: sampleWithKeyGroup("d2", "missing")})
	wantCode(t, err, "TrustedKeyGroupDoesNotExist")
}

func sampleWithKeyGroup(ref, kgID string) *cftypes.DistributionConfig {
	cfg := sampleDistConfig(ref, "d", false)
	cfg.DefaultCacheBehavior.TrustedKeyGroups = &cftypes.TrustedKeyGroups{
		Enabled: aws.Bool(true), Quantity: aws.Int32(1), Items: []string{kgID},
	}

	return cfg
}

func TestEntityListPagingSDK(t *testing.T) {
	ctx := context.Background()
	c := newCloudFrontClient(t)

	for i := range 3 {
		_, err := c.CreateCloudFrontOriginAccessIdentity(ctx, &awscf.CreateCloudFrontOriginAccessIdentityInput{
			CloudFrontOriginAccessIdentityConfig: &cftypes.CloudFrontOriginAccessIdentityConfig{
				CallerReference: aws.String(fmt.Sprint("r", i)), Comment: aws.String("c"),
			},
		})
		if err != nil {
			t.Fatal(err)
		}
	}

	p1, err := c.ListCloudFrontOriginAccessIdentities(ctx, &awscf.ListCloudFrontOriginAccessIdentitiesInput{MaxItems: aws.Int32(2)})
	if err != nil {
		t.Fatal(err)
	}

	l1 := p1.CloudFrontOriginAccessIdentityList
	if len(l1.Items) != 2 || !aws.ToBool(l1.IsTruncated) || aws.ToString(l1.NextMarker) == "" {
		t.Fatalf("page 1 = %+v", l1)
	}

	p2, err := c.ListCloudFrontOriginAccessIdentities(ctx, &awscf.ListCloudFrontOriginAccessIdentitiesInput{Marker: l1.NextMarker})
	if err != nil {
		t.Fatal(err)
	}

	if l2 := p2.CloudFrontOriginAccessIdentityList; len(l2.Items) != 1 || aws.ToBool(l2.IsTruncated) {
		t.Fatalf("page 2 = %+v", l2)
	}
}
