package ecr_test

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	awsconfig "github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/credentials"
	awsecr "github.com/aws/aws-sdk-go-v2/service/ecr"
	ecrtypes "github.com/aws/aws-sdk-go-v2/service/ecr/types"

	"github.com/stackshy/cloudemu/v2"
	awsserver "github.com/stackshy/cloudemu/v2/server/aws"
)

const sampleManifest = `{"schemaVersion":2,"mediaType":"application/vnd.docker.distribution.manifest.v2+json"}`

func newECRClient(t *testing.T) *awsecr.Client {
	t.Helper()

	cloud := cloudemu.NewAWS()
	srv := awsserver.New(awsserver.Drivers{ECR: cloud.ECR})

	ts := httptest.NewServer(srv)
	t.Cleanup(ts.Close)

	cfg, err := awsconfig.LoadDefaultConfig(context.Background(),
		awsconfig.WithRegion("us-east-1"),
		awsconfig.WithCredentialsProvider(credentials.NewStaticCredentialsProvider("test", "test", "")),
	)
	if err != nil {
		t.Fatalf("aws config: %v", err)
	}

	return awsecr.NewFromConfig(cfg, func(o *awsecr.Options) {
		o.BaseEndpoint = aws.String(ts.URL)
	})
}

// TestSDKECRRepositoryPolicy is a regression guard for the #320 review
// follow-up: Set/Get/DeleteRepositoryPolicy round-trip a resource policy.
func TestSDKECRRepositoryPolicy(t *testing.T) {
	client := newECRClient(t)
	ctx := context.Background()

	if _, err := client.CreateRepository(ctx, &awsecr.CreateRepositoryInput{
		RepositoryName: aws.String("policy-repo"),
	}); err != nil {
		t.Fatalf("CreateRepository: %v", err)
	}

	const policy = `{"Version":"2008-10-17","Statement":[{"Sid":"a","Effect":"Allow","Principal":"*","Action":"ecr:GetDownloadUrlForLayer"}]}`

	set, err := client.SetRepositoryPolicy(ctx, &awsecr.SetRepositoryPolicyInput{
		RepositoryName: aws.String("policy-repo"), PolicyText: aws.String(policy),
	})
	if err != nil {
		t.Fatalf("SetRepositoryPolicy: %v", err)
	}

	if aws.ToString(set.PolicyText) != policy {
		t.Fatalf("SetRepositoryPolicy echoed %q", aws.ToString(set.PolicyText))
	}

	// Real ECR echoes registryId on every repository-policy response.
	if aws.ToString(set.RegistryId) != "123456789012" {
		t.Fatalf("SetRepositoryPolicy registryId = %q, want 123456789012", aws.ToString(set.RegistryId))
	}

	got, err := client.GetRepositoryPolicy(ctx, &awsecr.GetRepositoryPolicyInput{
		RepositoryName: aws.String("policy-repo"),
	})
	if err != nil {
		t.Fatalf("GetRepositoryPolicy: %v", err)
	}

	if aws.ToString(got.PolicyText) != policy {
		t.Fatalf("GetRepositoryPolicy = %q", aws.ToString(got.PolicyText))
	}

	if aws.ToString(got.RegistryId) != "123456789012" {
		t.Fatalf("GetRepositoryPolicy registryId = %q, want 123456789012", aws.ToString(got.RegistryId))
	}

	del, err := client.DeleteRepositoryPolicy(ctx, &awsecr.DeleteRepositoryPolicyInput{
		RepositoryName: aws.String("policy-repo"),
	})
	if err != nil {
		t.Fatalf("DeleteRepositoryPolicy: %v", err)
	}

	if aws.ToString(del.RegistryId) != "123456789012" {
		t.Fatalf("DeleteRepositoryPolicy registryId = %q, want 123456789012", aws.ToString(del.RegistryId))
	}
}

func TestSDKECRRepositoryLifecycle(t *testing.T) {
	client := newECRClient(t)
	ctx := context.Background()

	created, err := client.CreateRepository(ctx, &awsecr.CreateRepositoryInput{
		RepositoryName:             aws.String("app"),
		ImageTagMutability:         ecrtypes.ImageTagMutabilityImmutable,
		ImageScanningConfiguration: &ecrtypes.ImageScanningConfiguration{ScanOnPush: true},
		Tags:                       []ecrtypes.Tag{{Key: aws.String("env"), Value: aws.String("test")}},
	})
	if err != nil {
		t.Fatalf("CreateRepository: %v", err)
	}

	if aws.ToString(created.Repository.RepositoryName) != "app" {
		t.Fatalf("got repo name %q, want app", aws.ToString(created.Repository.RepositoryName))
	}

	all, err := client.DescribeRepositories(ctx, &awsecr.DescribeRepositoriesInput{})
	if err != nil {
		t.Fatalf("DescribeRepositories(all): %v", err)
	}

	if len(all.Repositories) != 1 {
		t.Fatalf("got %d repositories, want 1", len(all.Repositories))
	}

	byName, err := client.DescribeRepositories(ctx, &awsecr.DescribeRepositoriesInput{
		RepositoryNames: []string{"app"},
	})
	if err != nil {
		t.Fatalf("DescribeRepositories(app): %v", err)
	}

	if len(byName.Repositories) != 1 || aws.ToString(byName.Repositories[0].RepositoryName) != "app" {
		t.Fatalf("DescribeRepositories(app) returned %+v", byName.Repositories)
	}

	if _, err := client.DeleteRepository(ctx, &awsecr.DeleteRepositoryInput{
		RepositoryName: aws.String("app"), Force: true,
	}); err != nil {
		t.Fatalf("DeleteRepository: %v", err)
	}

	_, err = client.DescribeRepositories(ctx, &awsecr.DescribeRepositoriesInput{RepositoryNames: []string{"app"}})

	var notFound *ecrtypes.RepositoryNotFoundException
	if !errors.As(err, &notFound) {
		t.Fatalf("describe after delete: want RepositoryNotFoundException, got %v", err)
	}
}

// TestSDKECRGetAuthorizationToken is a regression guard for issue #319:
// GetAuthorizationToken (required for `docker login` / image push+pull) was
// unimplemented. The SDK must decode a base64 "AWS:<pw>" token, a proxy
// endpoint, and an expiry.
func TestSDKECRGetAuthorizationToken(t *testing.T) {
	client := newECRClient(t)

	out, err := client.GetAuthorizationToken(context.Background(), &awsecr.GetAuthorizationTokenInput{})
	if err != nil {
		t.Fatalf("GetAuthorizationToken: %v", err)
	}

	if len(out.AuthorizationData) != 1 {
		t.Fatalf("got %d authorization entries, want 1", len(out.AuthorizationData))
	}

	data := out.AuthorizationData[0]

	decoded, err := base64.StdEncoding.DecodeString(aws.ToString(data.AuthorizationToken))
	if err != nil {
		t.Fatalf("token not base64: %v", err)
	}

	if !strings.HasPrefix(string(decoded), "AWS:") {
		t.Fatalf("decoded token = %q, want AWS:<password>", string(decoded))
	}

	if !strings.Contains(aws.ToString(data.ProxyEndpoint), ".dkr.ecr.") {
		t.Fatalf("proxy endpoint = %q", aws.ToString(data.ProxyEndpoint))
	}

	if data.ExpiresAt == nil || !data.ExpiresAt.After(time.Now()) {
		t.Fatalf("expiresAt = %v, want a future time", data.ExpiresAt)
	}
}

func TestSDKECRImageLifecycle(t *testing.T) {
	client := newECRClient(t)
	ctx := context.Background()

	if _, err := client.CreateRepository(ctx, &awsecr.CreateRepositoryInput{
		RepositoryName: aws.String("imgs"),
	}); err != nil {
		t.Fatalf("CreateRepository: %v", err)
	}

	put, err := client.PutImage(ctx, &awsecr.PutImageInput{
		RepositoryName: aws.String("imgs"),
		ImageManifest:  aws.String(sampleManifest),
		ImageTag:       aws.String("v1"),
	})
	if err != nil {
		t.Fatalf("PutImage: %v", err)
	}

	if aws.ToString(put.Image.ImageId.ImageTag) != "v1" || aws.ToString(put.Image.ImageId.ImageDigest) == "" {
		t.Fatalf("PutImage returned %+v", put.Image.ImageId)
	}

	listed, err := client.ListImages(ctx, &awsecr.ListImagesInput{RepositoryName: aws.String("imgs")})
	if err != nil {
		t.Fatalf("ListImages: %v", err)
	}

	if len(listed.ImageIds) != 1 || aws.ToString(listed.ImageIds[0].ImageTag) != "v1" {
		t.Fatalf("ListImages returned %+v", listed.ImageIds)
	}

	described, err := client.DescribeImages(ctx, &awsecr.DescribeImagesInput{RepositoryName: aws.String("imgs")})
	if err != nil {
		t.Fatalf("DescribeImages: %v", err)
	}

	if len(described.ImageDetails) != 1 || !contains(described.ImageDetails[0].ImageTags, "v1") {
		t.Fatalf("DescribeImages returned %+v", described.ImageDetails)
	}

	deleted, err := client.BatchDeleteImage(ctx, &awsecr.BatchDeleteImageInput{
		RepositoryName: aws.String("imgs"),
		ImageIds:       []ecrtypes.ImageIdentifier{{ImageTag: aws.String("v1")}},
	})
	if err != nil {
		t.Fatalf("BatchDeleteImage: %v", err)
	}

	if len(deleted.ImageIds) != 1 || len(deleted.Failures) != 0 {
		t.Fatalf("BatchDeleteImage returned ids=%+v failures=%+v", deleted.ImageIds, deleted.Failures)
	}
}

func TestSDKECRBatchDeleteMissingImage(t *testing.T) {
	client := newECRClient(t)
	ctx := context.Background()

	if _, err := client.CreateRepository(ctx, &awsecr.CreateRepositoryInput{
		RepositoryName: aws.String("partial"),
	}); err != nil {
		t.Fatalf("CreateRepository: %v", err)
	}

	// Deleting an image that was never pushed yields a per-image failure, not a
	// thrown error.
	out, err := client.BatchDeleteImage(ctx, &awsecr.BatchDeleteImageInput{
		RepositoryName: aws.String("partial"),
		ImageIds:       []ecrtypes.ImageIdentifier{{ImageTag: aws.String("ghost")}},
	})
	if err != nil {
		t.Fatalf("BatchDeleteImage: %v", err)
	}

	if len(out.Failures) != 1 || out.Failures[0].FailureCode != ecrtypes.ImageFailureCodeImageNotFound {
		t.Fatalf("want one ImageNotFound failure, got %+v", out.Failures)
	}
}

func TestSDKECRErrors(t *testing.T) {
	client := newECRClient(t)
	ctx := context.Background()

	if _, err := client.CreateRepository(ctx, &awsecr.CreateRepositoryInput{
		RepositoryName: aws.String("dup"),
	}); err != nil {
		t.Fatalf("CreateRepository: %v", err)
	}

	_, err := client.CreateRepository(ctx, &awsecr.CreateRepositoryInput{RepositoryName: aws.String("dup")})

	var exists *ecrtypes.RepositoryAlreadyExistsException
	if !errors.As(err, &exists) {
		t.Fatalf("duplicate create: want RepositoryAlreadyExistsException, got %v", err)
	}

	_, err = client.PutImage(ctx, &awsecr.PutImageInput{
		RepositoryName: aws.String("ghost"),
		ImageManifest:  aws.String(sampleManifest),
		ImageTag:       aws.String("v1"),
	})

	var notFound *ecrtypes.RepositoryNotFoundException
	if !errors.As(err, &notFound) {
		t.Fatalf("put image on missing repo: want RepositoryNotFoundException, got %v", err)
	}
}

// TestSDKECRGetDownloadUrlForLayer is a regression guard for #1713:
// GetDownloadUrlForLayer must return a presigned starport S3 URL served by
// cloudemu and emit RepositoryNotFoundException / LayersNotFoundException /
// InvalidParameterException for invalid or missing inputs.
func TestSDKECRGetDownloadUrlForLayer(t *testing.T) {
	r := newRegistry(t)
	ctx := context.Background()
	r.createRepo(t, "dl-repo", "")

	payload := []byte("layer-download-url-payload")
	digest := r.pushMonolithic(t, "dl-repo", payload)
	in := &awsecr.GetDownloadUrlForLayerInput{RepositoryName: aws.String("dl-repo"), LayerDigest: aws.String(digest)}

	// An uploaded layer that no image references yet has no download URL, but a
	// registry client can still read it.
	_, err := r.client.GetDownloadUrlForLayer(ctx, in)

	var inaccessible *ecrtypes.LayerInaccessibleException
	if !errors.As(err, &inaccessible) {
		t.Fatalf("unreferenced layer err = %v, want LayerInaccessibleException", err)
	}

	wantStatus(t, "v2 GET of an unreferenced layer", r.do(t, http.MethodGet, "/v2/dl-repo/blobs/"+digest, nil, nil), http.StatusOK)

	putLayerImage(t, r.client, "dl-repo", digest)

	out, err := r.client.GetDownloadUrlForLayer(ctx, in)
	if err != nil {
		t.Fatalf("GetDownloadUrlForLayer: %v", err)
	}

	if aws.ToString(out.LayerDigest) != digest {
		t.Fatalf("LayerDigest = %q, want %q", aws.ToString(out.LayerDigest), digest)
	}

	dlURL := aws.ToString(out.DownloadUrl)
	if !strings.Contains(dlURL, "/prod-us-east-1-starport-layer-bucket/") || !strings.Contains(dlURL, "X-Amz-Signature=") {
		t.Fatalf("DownloadUrl = %q, want presigned starport S3 URL", dlURL)
	}

	// Missing repo -> RepositoryNotFoundException.
	_, err = r.client.GetDownloadUrlForLayer(ctx, &awsecr.GetDownloadUrlForLayerInput{
		RepositoryName: aws.String("no-such-repo"),
		LayerDigest:    aws.String(digest),
	})

	var repoNF *ecrtypes.RepositoryNotFoundException
	if !errors.As(err, &repoNF) {
		t.Fatalf("missing repo err = %v, want RepositoryNotFoundException", err)
	}

	// Missing layer -> LayersNotFoundException.
	_, err = r.client.GetDownloadUrlForLayer(ctx, &awsecr.GetDownloadUrlForLayerInput{
		RepositoryName: aws.String("dl-repo"),
		LayerDigest:    aws.String(digestOf([]byte("absent"))),
	})

	var layersNF *ecrtypes.LayersNotFoundException
	if !errors.As(err, &layersNF) {
		t.Fatalf("missing layer err = %v, want LayersNotFoundException", err)
	}

	// Invalid digest -> InvalidParameterException.
	_, err = r.client.GetDownloadUrlForLayer(ctx, &awsecr.GetDownloadUrlForLayerInput{
		RepositoryName: aws.String("dl-repo"),
		LayerDigest:    aws.String("not-a-digest"),
	})

	var invalid *ecrtypes.InvalidParameterException
	if !errors.As(err, &invalid) {
		t.Fatalf("invalid digest err = %v, want InvalidParameterException", err)
	}
}

// putLayerImage stores an image whose manifest references the layer digest.
func putLayerImage(t *testing.T, client *awsecr.Client, repo, digest string) {
	t.Helper()

	manifest := fmt.Sprintf(`{"schemaVersion":2,"mediaType":%q,"layers":[{"mediaType":%q,"digest":%q,"size":1}]}`,
		ociManifestType, ociLayerType, digest)

	if _, err := client.PutImage(context.Background(), &awsecr.PutImageInput{
		RepositoryName: aws.String(repo), ImageManifest: aws.String(manifest), ImageTag: aws.String("v1"),
	}); err != nil {
		t.Fatalf("PutImage: %v", err)
	}
}

func contains(s []string, want string) bool {
	for _, v := range s {
		if v == want {
			return true
		}
	}

	return false
}
