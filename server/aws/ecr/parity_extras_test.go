package ecr_test

import (
	"bytes"
	"context"
	"errors"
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
	"github.com/stackshy/cloudemu/v2/config"
	awsserver "github.com/stackshy/cloudemu/v2/server/aws"
)

// newAsyncRegistry is newRegistry with async settling on and a clock the test
// can advance.
func newAsyncRegistry(t *testing.T) (*registry, *config.FakeClock) {
	t.Helper()

	clock := config.NewFakeClock(registryNow)
	cloud := cloudemu.NewAWS(config.WithClock(clock), config.WithAsyncSettle())
	ts := httptest.NewServer(awsserver.New(awsserver.Drivers{ECR: cloud.ECR}))
	t.Cleanup(ts.Close)

	cfg, err := awsconfig.LoadDefaultConfig(context.Background(),
		awsconfig.WithRegion("us-east-1"),
		awsconfig.WithCredentialsProvider(credentials.NewStaticCredentialsProvider("test", "test", "")),
	)
	if err != nil {
		t.Fatalf("aws config: %v", err)
	}

	client := awsecr.NewFromConfig(cfg, func(o *awsecr.Options) { o.BaseEndpoint = aws.String(ts.URL) })

	return &registry{url: ts.URL, client: client}, clock
}

// pushImage pushes a one-layer image through the v2 API and returns its manifest digest.
func (r *registry) pushImage(t *testing.T, repo, tag, seed string) string {
	t.Helper()

	layer := bytes.Repeat([]byte(seed), 100)
	cfg := []byte(`{"os":"linux","seed":"` + seed + `"}`)
	layerDigest := r.pushMonolithic(t, repo, layer)
	cfgDigest := r.pushMonolithic(t, repo, cfg)
	manifest := imageManifest(cfgDigest, len(cfg), map[string]int{layerDigest: len(layer)})
	wantStatus(t, "PUT manifest", putManifest(t, r, repo, tag, manifest, ociManifestType), http.StatusCreated)

	return digestOf(manifest)
}

func TestSDKRepositoryCreationTemplateLifecycle(t *testing.T) {
	r := newRegistry(t)
	ctx := context.Background()

	created, err := r.client.CreateRepositoryCreationTemplate(ctx, &awsecr.CreateRepositoryCreationTemplateInput{
		Prefix:             aws.String("team"),
		AppliedFor:         []ecrtypes.RCTAppliedFor{ecrtypes.RCTAppliedForCreateOnPush, ecrtypes.RCTAppliedForPullThroughCache},
		Description:        aws.String("team repos"),
		ImageTagMutability: ecrtypes.ImageTagMutabilityImmutable,
		ResourceTags:       []ecrtypes.Tag{{Key: aws.String("env"), Value: aws.String("dev")}},
		EncryptionConfiguration: &ecrtypes.EncryptionConfigurationForRepositoryCreationTemplate{
			EncryptionType: ecrtypes.EncryptionTypeAes256,
		},
	})
	if err != nil {
		t.Fatalf("CreateRepositoryCreationTemplate: %v", err)
	}

	tpl := created.RepositoryCreationTemplate
	if aws.ToString(created.RegistryId) == "" || aws.ToString(tpl.Prefix) != "team" ||
		tpl.ImageTagMutability != ecrtypes.ImageTagMutabilityImmutable || tpl.CreatedAt == nil || len(tpl.AppliedFor) != 2 {
		t.Fatalf("unexpected template %+v registry %q", tpl, aws.ToString(created.RegistryId))
	}

	_, err = r.client.CreateRepositoryCreationTemplate(ctx, &awsecr.CreateRepositoryCreationTemplateInput{
		Prefix: aws.String("team/"), AppliedFor: []ecrtypes.RCTAppliedFor{ecrtypes.RCTAppliedForReplication},
	})

	var exists *ecrtypes.TemplateAlreadyExistsException
	if !errors.As(err, &exists) {
		t.Fatalf("duplicate prefix err = %v, want TemplateAlreadyExistsException", err)
	}

	_, err = r.client.CreateRepositoryCreationTemplate(ctx, &awsecr.CreateRepositoryCreationTemplateInput{
		Prefix: aws.String("Bad Prefix"), AppliedFor: []ecrtypes.RCTAppliedFor{ecrtypes.RCTAppliedForReplication},
	})

	var invalid *ecrtypes.InvalidParameterException
	if !errors.As(err, &invalid) {
		t.Fatalf("bad prefix err = %v, want InvalidParameterException", err)
	}

	upd, err := r.client.UpdateRepositoryCreationTemplate(ctx, &awsecr.UpdateRepositoryCreationTemplateInput{
		Prefix: aws.String("team"), Description: aws.String("renamed"),
	})
	if err != nil {
		t.Fatalf("Update: %v", err)
	}

	got := upd.RepositoryCreationTemplate
	if aws.ToString(got.Description) != "renamed" || got.ImageTagMutability != ecrtypes.ImageTagMutabilityImmutable ||
		len(got.ResourceTags) != 1 || len(got.AppliedFor) != 2 {
		t.Fatalf("update must change only the supplied fields, got %+v", got)
	}

	desc, err := r.client.DescribeRepositoryCreationTemplates(ctx, &awsecr.DescribeRepositoryCreationTemplatesInput{})
	if err != nil || len(desc.RepositoryCreationTemplates) != 1 {
		t.Fatalf("Describe all = %v, %v", desc, err)
	}

	desc, err = r.client.DescribeRepositoryCreationTemplates(ctx, &awsecr.DescribeRepositoryCreationTemplatesInput{
		Prefixes: []string{"nothing"},
	})
	if err != nil || len(desc.RepositoryCreationTemplates) != 0 {
		t.Fatalf("Describe unknown prefix = %v, %v", desc, err)
	}

	if _, err = r.client.DeleteRepositoryCreationTemplate(ctx, &awsecr.DeleteRepositoryCreationTemplateInput{
		Prefix: aws.String("team"),
	}); err != nil {
		t.Fatalf("Delete: %v", err)
	}

	var notFound *ecrtypes.TemplateNotFoundException

	_, err = r.client.DeleteRepositoryCreationTemplate(ctx, &awsecr.DeleteRepositoryCreationTemplateInput{Prefix: aws.String("team")})
	if !errors.As(err, &notFound) {
		t.Fatalf("second delete err = %v, want TemplateNotFoundException", err)
	}

	_, err = r.client.UpdateRepositoryCreationTemplate(ctx, &awsecr.UpdateRepositoryCreationTemplateInput{Prefix: aws.String("team")})
	if !errors.As(err, &notFound) {
		t.Fatalf("update missing err = %v, want TemplateNotFoundException", err)
	}
}

func TestRegistryV2CreateOnPushUsesTemplate(t *testing.T) {
	r := newRegistry(t)
	ctx := context.Background()

	blob := []byte("some-layer")
	rep := r.do(t, http.MethodPost, "/v2/team/api/blobs/uploads/?digest="+digestOf(blob), blob, nil)
	wantOCIError(t, "push without a template", rep, http.StatusNotFound, "NAME_UNKNOWN")

	if _, err := r.client.CreateRepositoryCreationTemplate(ctx, &awsecr.CreateRepositoryCreationTemplateInput{
		Prefix: aws.String("team"), AppliedFor: []ecrtypes.RCTAppliedFor{ecrtypes.RCTAppliedForCreateOnPush},
		ImageTagMutability: ecrtypes.ImageTagMutabilityImmutable,
		ResourceTags:       []ecrtypes.Tag{{Key: aws.String("owner"), Value: aws.String("platform")}},
		CustomRoleArn:      aws.String("arn:aws:iam::123456789012:role/ecr-create"),
	}); err != nil {
		t.Fatalf("CreateRepositoryCreationTemplate: %v", err)
	}

	r.pushImage(t, "team/api", "v1", "a")

	out, err := r.client.DescribeRepositories(ctx, &awsecr.DescribeRepositoriesInput{RepositoryNames: []string{"team/api"}})
	if err != nil || len(out.Repositories) != 1 {
		t.Fatalf("created repository not found: %v %v", out, err)
	}

	if got := out.Repositories[0].ImageTagMutability; got != ecrtypes.ImageTagMutabilityImmutable {
		t.Fatalf("template mutability not applied: %v", got)
	}

	tags, err := r.client.ListTagsForResource(ctx, &awsecr.ListTagsForResourceInput{ResourceArn: out.Repositories[0].RepositoryArn})
	if err != nil || len(tags.Tags) != 1 || aws.ToString(tags.Tags[0].Key) != "owner" {
		t.Fatalf("template tags not applied: %v %v", tags, err)
	}

	// The IMMUTABLE template setting is enforced on the next tag move.
	other := bytes.Repeat([]byte("b"), 100)
	otherCfg := []byte(`{"os":"linux","seed":"b"}`)
	manifest := imageManifest(r.pushMonolithic(t, "team/api", otherCfg), len(otherCfg),
		map[string]int{r.pushMonolithic(t, "team/api", other): len(other)})
	wantOCIError(t, "re-push existing tag", putManifest(t, r, "team/api", "v1", manifest, ociManifestType),
		http.StatusBadRequest, "TAG_INVALID")

	// A template that is only for replication does not create on push.
	rep = r.do(t, http.MethodPost, "/v2/other/app/blobs/uploads/?digest="+digestOf(blob), blob, nil)
	wantOCIError(t, "push outside every template", rep, http.StatusNotFound, "NAME_UNKNOWN")
}

func TestSDKLegacyLayerUploadSharesV2Storage(t *testing.T) {
	r := newRegistry(t)
	ctx := context.Background()
	r.createRepo(t, "legacy", "")

	layer := bytes.Repeat([]byte("legacy-layer-"), 50)
	digest := digestOf(layer)

	init, err := r.client.InitiateLayerUpload(ctx, &awsecr.InitiateLayerUploadInput{RepositoryName: aws.String("legacy")})
	if err != nil || aws.ToString(init.UploadId) == "" || aws.ToInt64(init.PartSize) <= 0 {
		t.Fatalf("InitiateLayerUpload = %+v, %v", init, err)
	}

	half := len(layer) / 2

	part, err := r.client.UploadLayerPart(ctx, &awsecr.UploadLayerPartInput{
		RepositoryName: aws.String("legacy"), UploadId: init.UploadId, LayerPartBlob: layer[:half],
		PartFirstByte: aws.Int64(0), PartLastByte: aws.Int64(int64(half - 1)),
	})
	if err != nil || aws.ToInt64(part.LastByteReceived) != int64(half-1) {
		t.Fatalf("UploadLayerPart 1 = %+v, %v", part, err)
	}

	// A part that does not start where the upload ends is InvalidLayerPartException
	// with the resume offset.
	_, err = r.client.UploadLayerPart(ctx, &awsecr.UploadLayerPartInput{
		RepositoryName: aws.String("legacy"), UploadId: init.UploadId, LayerPartBlob: layer[half:],
		PartFirstByte: aws.Int64(int64(half + 5)), PartLastByte: aws.Int64(int64(len(layer) + 4)),
	})

	var badPart *ecrtypes.InvalidLayerPartException
	if !errors.As(err, &badPart) || aws.ToInt64(badPart.LastValidByteReceived) != int64(half-1) {
		t.Fatalf("out of order part err = %v, want InvalidLayerPartException resuming at %d", err, half-1)
	}

	if _, err = r.client.UploadLayerPart(ctx, &awsecr.UploadLayerPartInput{
		RepositoryName: aws.String("legacy"), UploadId: init.UploadId, LayerPartBlob: layer[half:],
		PartFirstByte: aws.Int64(int64(half)), PartLastByte: aws.Int64(int64(len(layer) - 1)),
	}); err != nil {
		t.Fatalf("UploadLayerPart 2: %v", err)
	}

	_, err = r.client.CompleteLayerUpload(ctx, &awsecr.CompleteLayerUploadInput{
		RepositoryName: aws.String("legacy"), UploadId: init.UploadId, LayerDigests: []string{"sha256:" + strings.Repeat("0", 64)},
	})

	var invalidLayer *ecrtypes.InvalidLayerException
	if !errors.As(err, &invalidLayer) {
		t.Fatalf("wrong digest err = %v, want InvalidLayerException", err)
	}

	// The failed completion ends the session, so start over.
	init, err = r.client.InitiateLayerUpload(ctx, &awsecr.InitiateLayerUploadInput{RepositoryName: aws.String("legacy")})
	if err != nil {
		t.Fatalf("InitiateLayerUpload: %v", err)
	}

	if _, err = r.client.UploadLayerPart(ctx, &awsecr.UploadLayerPartInput{
		RepositoryName: aws.String("legacy"), UploadId: init.UploadId, LayerPartBlob: layer,
		PartFirstByte: aws.Int64(0), PartLastByte: aws.Int64(int64(len(layer) - 1)),
	}); err != nil {
		t.Fatalf("UploadLayerPart: %v", err)
	}

	done, err := r.client.CompleteLayerUpload(ctx, &awsecr.CompleteLayerUploadInput{
		RepositoryName: aws.String("legacy"), UploadId: init.UploadId, LayerDigests: []string{digest},
	})
	if err != nil || aws.ToString(done.LayerDigest) != digest {
		t.Fatalf("CompleteLayerUpload = %+v, %v", done, err)
	}

	// The layer is visible to the v2 data plane and to BatchCheckLayerAvailability.
	wantStatus(t, "HEAD blob", r.do(t, http.MethodHead, "/v2/legacy/blobs/"+digest, nil, nil), http.StatusOK)

	chk, err := r.client.BatchCheckLayerAvailability(ctx, &awsecr.BatchCheckLayerAvailabilityInput{
		RepositoryName: aws.String("legacy"),
		LayerDigests:   []string{digest, "sha256:" + strings.Repeat("1", 64), "not a digest"},
	})
	if err != nil || len(chk.Layers) != 2 || len(chk.Failures) != 1 {
		t.Fatalf("BatchCheckLayerAvailability = %+v, %v", chk, err)
	}

	if chk.Layers[0].LayerAvailability != ecrtypes.LayerAvailabilityAvailable || aws.ToInt64(chk.Layers[0].LayerSize) != int64(len(layer)) ||
		chk.Layers[1].LayerAvailability != ecrtypes.LayerAvailabilityUnavailable ||
		chk.Failures[0].FailureCode != ecrtypes.LayerFailureCodeInvalidLayerDigest {
		t.Fatalf("unexpected availability: %+v", chk)
	}

	// Completing a layer the repository already holds is LayerAlreadyExistsException.
	again, err := r.client.InitiateLayerUpload(ctx, &awsecr.InitiateLayerUploadInput{RepositoryName: aws.String("legacy")})
	if err != nil {
		t.Fatalf("InitiateLayerUpload: %v", err)
	}

	if _, err = r.client.UploadLayerPart(ctx, &awsecr.UploadLayerPartInput{
		RepositoryName: aws.String("legacy"), UploadId: again.UploadId, LayerPartBlob: layer,
		PartFirstByte: aws.Int64(0), PartLastByte: aws.Int64(int64(len(layer) - 1)),
	}); err != nil {
		t.Fatalf("UploadLayerPart: %v", err)
	}

	_, err = r.client.CompleteLayerUpload(ctx, &awsecr.CompleteLayerUploadInput{
		RepositoryName: aws.String("legacy"), UploadId: again.UploadId, LayerDigests: []string{digest},
	})

	var already *ecrtypes.LayerAlreadyExistsException
	if !errors.As(err, &already) {
		t.Fatalf("complete duplicate err = %v, want LayerAlreadyExistsException", err)
	}

	// Error paths: unknown repository, unknown upload, empty upload.
	var noRepo *ecrtypes.RepositoryNotFoundException

	_, err = r.client.InitiateLayerUpload(ctx, &awsecr.InitiateLayerUploadInput{RepositoryName: aws.String("ghost")})
	if !errors.As(err, &noRepo) {
		t.Fatalf("initiate on missing repo err = %v", err)
	}

	var noUpload *ecrtypes.UploadNotFoundException

	_, err = r.client.CompleteLayerUpload(ctx, &awsecr.CompleteLayerUploadInput{
		RepositoryName: aws.String("legacy"), UploadId: aws.String("00000000-0000-0000-0000-000000000000"), LayerDigests: []string{digest},
	})
	if !errors.As(err, &noUpload) {
		t.Fatalf("complete unknown upload err = %v", err)
	}

	empty, _ := r.client.InitiateLayerUpload(ctx, &awsecr.InitiateLayerUploadInput{RepositoryName: aws.String("legacy")})
	_, err = r.client.CompleteLayerUpload(ctx, &awsecr.CompleteLayerUploadInput{
		RepositoryName: aws.String("legacy"), UploadId: empty.UploadId, LayerDigests: []string{digest},
	})

	var emptyErr *ecrtypes.EmptyUploadException
	if !errors.As(err, &emptyErr) {
		t.Fatalf("complete empty upload err = %v, want EmptyUploadException", err)
	}
}

func TestSDKDescribeImageScanFindingsListsFindings(t *testing.T) {
	r := newRegistry(t)
	ctx := context.Background()
	r.createRepo(t, "scan", "")
	r.pushImage(t, "scan", "v1", "scan")

	if _, err := r.client.StartImageScan(ctx, &awsecr.StartImageScanInput{
		RepositoryName: aws.String("scan"), ImageId: &ecrtypes.ImageIdentifier{ImageTag: aws.String("v1")},
	}); err != nil {
		t.Fatalf("StartImageScan: %v", err)
	}

	out, err := r.client.DescribeImageScanFindings(ctx, &awsecr.DescribeImageScanFindingsInput{
		RepositoryName: aws.String("scan"), ImageId: &ecrtypes.ImageIdentifier{ImageTag: aws.String("v1")},
	})
	if err != nil {
		t.Fatalf("DescribeImageScanFindings: %v", err)
	}

	if out.ImageScanStatus.Status != ecrtypes.ScanStatusComplete || out.ImageScanFindings == nil {
		t.Fatalf("scan not complete: %+v", out.ImageScanStatus)
	}

	// The listed findings match the severity counts exactly.
	counts := map[string]int32{}
	for _, f := range out.ImageScanFindings.Findings {
		counts[string(f.Severity)]++

		if aws.ToString(f.Name) == "" || aws.ToString(f.Uri) == "" || len(f.Attributes) == 0 {
			t.Fatalf("incomplete finding %+v", f)
		}
	}

	total := 0

	for sev, n := range out.ImageScanFindings.FindingSeverityCounts {
		total += int(n)

		if counts[sev] != n {
			t.Fatalf("severity %s: %d findings listed, counts say %d", sev, counts[sev], n)
		}
	}

	if len(out.ImageScanFindings.Findings) != total || total == 0 {
		t.Fatalf("listed %d findings, counts total %d", len(out.ImageScanFindings.Findings), total)
	}

	// Findings are deterministic.
	again, _ := r.client.DescribeImageScanFindings(ctx, &awsecr.DescribeImageScanFindingsInput{
		RepositoryName: aws.String("scan"), ImageId: &ecrtypes.ImageIdentifier{ImageTag: aws.String("v1")},
	})
	if aws.ToString(again.ImageScanFindings.Findings[0].Name) != aws.ToString(out.ImageScanFindings.Findings[0].Name) {
		t.Fatal("findings are not deterministic")
	}

	// Paging: one result per page walks the same findings.
	seen := 0
	token := (*string)(nil)

	for {
		page, perr := r.client.DescribeImageScanFindings(ctx, &awsecr.DescribeImageScanFindingsInput{
			RepositoryName: aws.String("scan"), ImageId: &ecrtypes.ImageIdentifier{ImageTag: aws.String("v1")},
			MaxResults: aws.Int32(1), NextToken: token,
		})
		if perr != nil {
			t.Fatalf("paged describe: %v", perr)
		}

		seen += len(page.ImageScanFindings.Findings)

		if token = page.NextToken; token == nil {
			break
		}
	}

	if seen != total {
		t.Fatalf("paging saw %d findings, want %d", seen, total)
	}

	// DescribeImages reports the same summary and the manifest media types.
	di, err := r.client.DescribeImages(ctx, &awsecr.DescribeImagesInput{RepositoryName: aws.String("scan")})
	if err != nil || len(di.ImageDetails) != 1 {
		t.Fatalf("DescribeImages: %v %v", di, err)
	}

	d := di.ImageDetails[0]
	if d.ImageScanFindingsSummary == nil || aws.ToString(d.ImageManifestMediaType) != ociManifestType ||
		aws.ToString(d.ArtifactMediaType) != ociConfigType {
		t.Fatalf("DescribeImages missing summary or media types: %+v", d)
	}
}

func TestSDKEnhancedScanReturnsEnhancedFindings(t *testing.T) {
	r := newRegistry(t)
	ctx := context.Background()
	r.createRepo(t, "enh", "")
	r.pushImage(t, "enh", "v1", "enh")

	if _, err := r.client.PutRegistryScanningConfiguration(ctx, &awsecr.PutRegistryScanningConfigurationInput{
		ScanType: ecrtypes.ScanTypeEnhanced,
	}); err != nil {
		t.Fatalf("PutRegistryScanningConfiguration: %v", err)
	}

	id := &ecrtypes.ImageIdentifier{ImageTag: aws.String("v1")}
	if _, err := r.client.StartImageScan(ctx, &awsecr.StartImageScanInput{RepositoryName: aws.String("enh"), ImageId: id}); err != nil {
		t.Fatalf("StartImageScan: %v", err)
	}

	out, err := r.client.DescribeImageScanFindings(ctx, &awsecr.DescribeImageScanFindingsInput{RepositoryName: aws.String("enh"), ImageId: id})
	if err != nil {
		t.Fatalf("DescribeImageScanFindings: %v", err)
	}

	f := out.ImageScanFindings
	if len(f.Findings) != 0 || len(f.EnhancedFindings) == 0 {
		t.Fatalf("enhanced scan: %d basic, %d enhanced findings", len(f.Findings), len(f.EnhancedFindings))
	}

	e := f.EnhancedFindings[0]
	if aws.ToString(e.FindingArn) == "" || e.PackageVulnerabilityDetails == nil || len(e.Resources) != 1 || e.Score == 0 {
		t.Fatalf("enhanced finding shape: %+v", e)
	}
}

func TestSDKScanAndPreviewSettleAsynchronously(t *testing.T) {
	r, clock := newAsyncRegistry(t)
	ctx := context.Background()
	r.createRepo(t, "async", "")
	r.pushImage(t, "async", "v1", "async")

	id := &ecrtypes.ImageIdentifier{ImageTag: aws.String("v1")}

	start, err := r.client.StartImageScan(ctx, &awsecr.StartImageScanInput{RepositoryName: aws.String("async"), ImageId: id})
	if err != nil || start.ImageScanStatus.Status != ecrtypes.ScanStatusInProgress {
		t.Fatalf("StartImageScan = %+v, %v", start, err)
	}

	mid, err := r.client.DescribeImageScanFindings(ctx, &awsecr.DescribeImageScanFindingsInput{RepositoryName: aws.String("async"), ImageId: id})
	if err != nil || mid.ImageScanStatus.Status != ecrtypes.ScanStatusInProgress || mid.ImageScanFindings != nil {
		t.Fatalf("mid-scan Describe = %+v, %v", mid, err)
	}

	clock.Advance(10 * time.Second)

	done, err := r.client.DescribeImageScanFindings(ctx, &awsecr.DescribeImageScanFindingsInput{RepositoryName: aws.String("async"), ImageId: id})
	if err != nil || done.ImageScanStatus.Status != ecrtypes.ScanStatusComplete || len(done.ImageScanFindings.Findings) == 0 {
		t.Fatalf("settled Describe = %+v, %v", done, err)
	}

	if _, err = r.client.PutLifecyclePolicy(ctx, &awsecr.PutLifecyclePolicyInput{
		RepositoryName: aws.String("async"), LifecyclePolicyText: aws.String(countRulePolicyDoc),
	}); err != nil {
		t.Fatalf("PutLifecyclePolicy: %v", err)
	}

	pv, err := r.client.StartLifecyclePolicyPreview(ctx, &awsecr.StartLifecyclePolicyPreviewInput{RepositoryName: aws.String("async")})
	if err != nil || pv.Status != ecrtypes.LifecyclePolicyPreviewStatusInProgress {
		t.Fatalf("StartLifecyclePolicyPreview = %+v, %v", pv, err)
	}

	var busy *ecrtypes.LifecyclePolicyPreviewInProgressException

	_, err = r.client.StartLifecyclePolicyPreview(ctx, &awsecr.StartLifecyclePolicyPreviewInput{RepositoryName: aws.String("async")})
	if !errors.As(err, &busy) {
		t.Fatalf("second Start while running err = %v, want LifecyclePolicyPreviewInProgressException", err)
	}

	got, err := r.client.GetLifecyclePolicyPreview(ctx, &awsecr.GetLifecyclePolicyPreviewInput{RepositoryName: aws.String("async")})
	if err != nil || got.Status != ecrtypes.LifecyclePolicyPreviewStatusInProgress {
		t.Fatalf("Get while running = %+v, %v", got, err)
	}

	clock.Advance(10 * time.Second)

	got, err = r.client.GetLifecyclePolicyPreview(ctx, &awsecr.GetLifecyclePolicyPreviewInput{RepositoryName: aws.String("async")})
	if err != nil || got.Status != ecrtypes.LifecyclePolicyPreviewStatusComplete {
		t.Fatalf("Get after settle = %+v, %v", got, err)
	}
}

func TestSDKDescribeImageReplicationStatus(t *testing.T) {
	r := newRegistry(t)
	ctx := context.Background()
	r.createRepo(t, "prod/web", "")
	r.createRepo(t, "dev/web", "")
	r.pushImage(t, "prod/web", "v1", "web")
	r.pushImage(t, "dev/web", "v1", "web")

	if _, err := r.client.PutReplicationConfiguration(ctx, &awsecr.PutReplicationConfigurationInput{
		ReplicationConfiguration: &ecrtypes.ReplicationConfiguration{Rules: []ecrtypes.ReplicationRule{{
			Destinations:      []ecrtypes.ReplicationDestination{{Region: aws.String("eu-west-1"), RegistryId: aws.String("123456789012")}},
			RepositoryFilters: []ecrtypes.RepositoryFilter{{Filter: aws.String("prod"), FilterType: ecrtypes.RepositoryFilterTypePrefixMatch}},
		}}},
	}); err != nil {
		t.Fatalf("PutReplicationConfiguration: %v", err)
	}

	id := &ecrtypes.ImageIdentifier{ImageTag: aws.String("v1")}

	out, err := r.client.DescribeImageReplicationStatus(ctx, &awsecr.DescribeImageReplicationStatusInput{RepositoryName: aws.String("prod/web"), ImageId: id})
	if err != nil || len(out.ReplicationStatuses) != 1 ||
		out.ReplicationStatuses[0].Status != ecrtypes.ReplicationStatusComplete ||
		aws.ToString(out.ReplicationStatuses[0].Region) != "eu-west-1" {
		t.Fatalf("prod status = %+v, %v", out, err)
	}

	out, err = r.client.DescribeImageReplicationStatus(ctx, &awsecr.DescribeImageReplicationStatusInput{RepositoryName: aws.String("dev/web"), ImageId: id})
	if err != nil || len(out.ReplicationStatuses) != 0 {
		t.Fatalf("dev status (no matching rule) = %+v, %v", out, err)
	}

	var noImage *ecrtypes.ImageNotFoundException

	_, err = r.client.DescribeImageReplicationStatus(ctx, &awsecr.DescribeImageReplicationStatusInput{
		RepositoryName: aws.String("prod/web"), ImageId: &ecrtypes.ImageIdentifier{ImageTag: aws.String("nope")},
	})
	if !errors.As(err, &noImage) {
		t.Fatalf("missing image err = %v", err)
	}

	var noRepo *ecrtypes.RepositoryNotFoundException

	_, err = r.client.DescribeImageReplicationStatus(ctx, &awsecr.DescribeImageReplicationStatusInput{RepositoryName: aws.String("ghost"), ImageId: id})
	if !errors.As(err, &noRepo) {
		t.Fatalf("missing repo err = %v", err)
	}
}

func TestSDKBatchGetRepositoryScanningConfiguration(t *testing.T) {
	r := newRegistry(t)
	ctx := context.Background()

	if _, err := r.client.CreateRepository(ctx, &awsecr.CreateRepositoryInput{
		RepositoryName: aws.String("pushscan"), ImageScanningConfiguration: &ecrtypes.ImageScanningConfiguration{ScanOnPush: true},
	}); err != nil {
		t.Fatalf("CreateRepository: %v", err)
	}

	r.createRepo(t, "plain", "")

	out, err := r.client.BatchGetRepositoryScanningConfiguration(ctx, &awsecr.BatchGetRepositoryScanningConfigurationInput{
		RepositoryNames: []string{"pushscan", "plain", "ghost"},
	})
	if err != nil || len(out.ScanningConfigurations) != 2 || len(out.Failures) != 1 {
		t.Fatalf("batch = %+v, %v", out, err)
	}

	if out.ScanningConfigurations[0].ScanFrequency != ecrtypes.ScanFrequencyScanOnPush || !out.ScanningConfigurations[0].ScanOnPush ||
		out.ScanningConfigurations[1].ScanFrequency != ecrtypes.ScanFrequencyManual ||
		out.Failures[0].FailureCode != ecrtypes.ScanningConfigurationFailureCodeRepositoryNotFound {
		t.Fatalf("unexpected configurations: %+v", out)
	}

	if _, err = r.client.PutRegistryScanningConfiguration(ctx, &awsecr.PutRegistryScanningConfigurationInput{
		ScanType: ecrtypes.ScanTypeEnhanced,
		Rules: []ecrtypes.RegistryScanningRule{{
			ScanFrequency:     ecrtypes.ScanFrequencyContinuousScan,
			RepositoryFilters: []ecrtypes.ScanningRepositoryFilter{{Filter: aws.String("pl*"), FilterType: ecrtypes.ScanningRepositoryFilterTypeWildcard}},
		}},
	}); err != nil {
		t.Fatalf("PutRegistryScanningConfiguration: %v", err)
	}

	out, err = r.client.BatchGetRepositoryScanningConfiguration(ctx, &awsecr.BatchGetRepositoryScanningConfigurationInput{
		RepositoryNames: []string{"plain"},
	})
	if err != nil || out.ScanningConfigurations[0].ScanFrequency != ecrtypes.ScanFrequencyContinuousScan ||
		len(out.ScanningConfigurations[0].AppliedScanFilters) != 1 {
		t.Fatalf("rule not applied: %+v, %v", out, err)
	}

	_, err = r.client.BatchGetRepositoryScanningConfiguration(ctx, &awsecr.BatchGetRepositoryScanningConfigurationInput{RepositoryNames: []string{}})

	var invalid *ecrtypes.InvalidParameterException
	if !errors.As(err, &invalid) {
		t.Fatalf("empty names err = %v, want InvalidParameterException", err)
	}
}

func TestSDKValidatePullThroughCacheRule(t *testing.T) {
	r := newRegistry(t)
	ctx := context.Background()

	if _, err := r.client.CreatePullThroughCacheRule(ctx, &awsecr.CreatePullThroughCacheRuleInput{
		EcrRepositoryPrefix: aws.String("quay"), UpstreamRegistryUrl: aws.String("quay.io"), UpstreamRegistry: ecrtypes.UpstreamRegistryQuay,
	}); err != nil {
		t.Fatalf("create quay rule: %v", err)
	}

	if _, err := r.client.CreatePullThroughCacheRule(ctx, &awsecr.CreatePullThroughCacheRuleInput{
		EcrRepositoryPrefix: aws.String("hub"), UpstreamRegistryUrl: aws.String("registry-1.docker.io"),
		UpstreamRegistry: ecrtypes.UpstreamRegistryDockerHub,
	}); err != nil {
		t.Fatalf("create hub rule: %v", err)
	}

	ok, err := r.client.ValidatePullThroughCacheRule(ctx, &awsecr.ValidatePullThroughCacheRuleInput{EcrRepositoryPrefix: aws.String("quay")})
	if err != nil || !ok.IsValid || aws.ToString(ok.UpstreamRegistryUrl) != "quay.io" {
		t.Fatalf("quay validate = %+v, %v", ok, err)
	}

	bad, err := r.client.ValidatePullThroughCacheRule(ctx, &awsecr.ValidatePullThroughCacheRuleInput{EcrRepositoryPrefix: aws.String("hub")})
	if err != nil || bad.IsValid || aws.ToString(bad.Failure) == "" {
		t.Fatalf("hub validate without credentials = %+v, %v", bad, err)
	}

	var missing *ecrtypes.PullThroughCacheRuleNotFoundException

	_, err = r.client.ValidatePullThroughCacheRule(ctx, &awsecr.ValidatePullThroughCacheRuleInput{EcrRepositoryPrefix: aws.String("nope")})
	if !errors.As(err, &missing) {
		t.Fatalf("unknown rule err = %v, want PullThroughCacheRuleNotFoundException", err)
	}
}

func TestRegistryV2PullRecordsLastPullTime(t *testing.T) {
	r := newRegistry(t)
	ctx := context.Background()
	r.createRepo(t, "pull", "")
	digest := r.pushImage(t, "pull", "v1", "pull")

	before, err := r.client.DescribeImages(ctx, &awsecr.DescribeImagesInput{RepositoryName: aws.String("pull")})
	if err != nil || before.ImageDetails[0].LastRecordedPullTime != nil {
		t.Fatalf("a pushed, never-pulled image must have no lastRecordedPullTime: %+v %v", before, err)
	}

	wantStatus(t, "HEAD manifest", r.do(t, http.MethodHead, "/v2/pull/manifests/v1", nil, nil), http.StatusOK)

	headOnly, _ := r.client.DescribeImages(ctx, &awsecr.DescribeImagesInput{RepositoryName: aws.String("pull")})
	if headOnly.ImageDetails[0].LastRecordedPullTime != nil {
		t.Fatal("HEAD must not record a pull")
	}

	wantStatus(t, "GET manifest", r.do(t, http.MethodGet, "/v2/pull/manifests/"+digest, nil, nil), http.StatusOK)

	after, err := r.client.DescribeImages(ctx, &awsecr.DescribeImagesInput{RepositoryName: aws.String("pull")})
	if err != nil || after.ImageDetails[0].LastRecordedPullTime == nil {
		t.Fatalf("a pull must set lastRecordedPullTime: %+v %v", after, err)
	}

	if !after.ImageDetails[0].LastRecordedPullTime.Equal(registryNow) {
		t.Fatalf("lastRecordedPullTime = %v, want %v", after.ImageDetails[0].LastRecordedPullTime, registryNow)
	}
}

func TestRegistryV2CreateOnPushFailureIsNotNameUnknown(t *testing.T) {
	r := newRegistry(t)

	// Tags need a repository creation role; without one creating the repository
	// fails, and the push is told why instead of NAME_UNKNOWN.
	if _, err := r.client.CreateRepositoryCreationTemplate(context.Background(), &awsecr.CreateRepositoryCreationTemplateInput{
		Prefix: aws.String("norole"), AppliedFor: []ecrtypes.RCTAppliedFor{ecrtypes.RCTAppliedForCreateOnPush},
		ResourceTags: []ecrtypes.Tag{{Key: aws.String("k"), Value: aws.String("v")}},
	}); err != nil {
		t.Fatalf("CreateRepositoryCreationTemplate: %v", err)
	}

	blob := []byte("x-layer")
	rep := r.do(t, http.MethodPost, "/v2/norole/app/blobs/uploads/?digest="+digestOf(blob), blob, nil)
	wantOCIError(t, "create-on-push without a creation role", rep, http.StatusForbidden, "DENIED")

	if !strings.Contains(string(rep.body), "customRoleArn") {
		t.Fatalf("error should name the cause: %s", rep.body)
	}

	if _, err := r.client.DescribeRepositories(context.Background(), &awsecr.DescribeRepositoriesInput{
		RepositoryNames: []string{"norole/app"},
	}); err == nil {
		t.Fatal("a failed create-on-push must not leave a repository behind")
	}
}
