package librarytest

import (
	"context"
	"testing"

	"github.com/stackshy/cloudemu/v2"
	crdriver "github.com/stackshy/cloudemu/v2/services/containerregistry/driver"
)

// Container Registry Tests
func TestContainerRegistryOperations(t *testing.T) {
	ctx := context.Background()
	awsP := cloudemu.NewAWS()
	azureP := cloudemu.NewAzure()
	gcpP := cloudemu.NewGCP()

	providers := []struct {
		name string
		d    crdriver.ContainerRegistry
	}{
		{"AWS", awsP.ECR},
		{"Azure", azureP.ACR},
		{"GCP", gcpP.ArtifactRegistry},
	}

	for _, p := range providers {
		t.Run(p.name, func(t *testing.T) {
			// CreateRepository
			repo, err := p.d.CreateRepository(ctx, crdriver.RepositoryConfig{
				Name:               "my-app",
				Tags:               map[string]string{"env": "test"},
				ImageTagMutability: "MUTABLE",
			})
			if err != nil {
				t.Fatalf("CreateRepository: %v", err)
			}
			if repo == nil {
				t.Fatalf("expected non-nil repo")
			}

			// GetRepository
			got, err := p.d.GetRepository(ctx, "my-app")
			if err != nil {
				t.Fatalf("GetRepository: %v", err)
			}
			if got == nil {
				t.Fatalf("expected non-nil repo from Get")
			}

			// ListRepositories
			repos, err := p.d.ListRepositories(ctx)
			if err != nil {
				t.Fatalf("ListRepositories: %v", err)
			}
			if len(repos) != 1 {
				t.Errorf("expected 1 repo, got %d", len(repos))
			}

			// PutImage
			img, err := p.d.PutImage(ctx, &crdriver.ImageManifest{
				Repository: "my-app",
				Tag:        "v1.0",
				Digest:     "sha256:abc123",
				MediaType:  "application/vnd.docker.distribution.manifest.v2+json",
				SizeBytes:  1024,
			})
			if err != nil {
				t.Fatalf("PutImage: %v", err)
			}
			if len(img.Tags) == 0 {
				t.Errorf("expected at least one tag on image")
			}

			// GetImage
			imgDetail, err := p.d.GetImage(ctx, "my-app", "v1.0")
			if err != nil {
				t.Fatalf("GetImage: %v", err)
			}
			if imgDetail.Digest != "sha256:abc123" {
				t.Errorf("expected digest sha256:abc123, got %s", imgDetail.Digest)
			}

			// ListImages
			images, err := p.d.ListImages(ctx, "my-app")
			if err != nil {
				t.Fatalf("ListImages: %v", err)
			}
			if len(images) != 1 {
				t.Errorf("expected 1 image, got %d", len(images))
			}

			// TagImage
			err = p.d.TagImage(ctx, "my-app", "v1.0", "latest")
			if err != nil {
				t.Fatalf("TagImage: %v", err)
			}
			imgDetail2, err := p.d.GetImage(ctx, "my-app", "latest")
			if err != nil {
				t.Fatalf("GetImage after TagImage: %v", err)
			}
			if imgDetail2.Digest != "sha256:abc123" {
				t.Errorf("expected same digest after tagging, got %s", imgDetail2.Digest)
			}

			// DeleteImage
			err = p.d.DeleteImage(ctx, "my-app", "v1.0")
			if err != nil {
				t.Fatalf("DeleteImage: %v", err)
			}

			// DeleteRepository
			err = p.d.DeleteRepository(ctx, "my-app", true)
			if err != nil {
				t.Fatalf("DeleteRepository: %v", err)
			}
			_, err = p.d.GetRepository(ctx, "my-app")
			if err == nil {
				t.Errorf("expected error after deleting repo, got nil")
			}
		})
	}
}

func TestContainerRegistryImmutableTags(t *testing.T) {
	ctx := context.Background()
	awsP := cloudemu.NewAWS()
	azureP := cloudemu.NewAzure()
	gcpP := cloudemu.NewGCP()

	providers := []struct {
		name string
		d    crdriver.ContainerRegistry
	}{
		{"AWS", awsP.ECR},
		{"Azure", azureP.ACR},
		{"GCP", gcpP.ArtifactRegistry},
	}

	for _, p := range providers {
		t.Run(p.name, func(t *testing.T) {
			_, err := p.d.CreateRepository(ctx, crdriver.RepositoryConfig{
				Name:               "immutable-repo",
				ImageTagMutability: "IMMUTABLE",
			})
			if err != nil {
				t.Fatalf("CreateRepository: %v", err)
			}

			_, err = p.d.PutImage(ctx, &crdriver.ImageManifest{
				Repository: "immutable-repo",
				Tag:        "v1.0",
				Digest:     "sha256:first",
				SizeBytes:  512,
			})
			if err != nil {
				t.Fatalf("PutImage first: %v", err)
			}

			// Push duplicate tag should fail on IMMUTABLE
			_, err = p.d.PutImage(ctx, &crdriver.ImageManifest{
				Repository: "immutable-repo",
				Tag:        "v1.0",
				Digest:     "sha256:second",
				SizeBytes:  512,
			})
			if err == nil {
				t.Errorf("expected error pushing duplicate tag to immutable repo, got nil")
			}
		})
	}
}

func TestContainerRegistryLifecyclePolicy(t *testing.T) {
	ctx := context.Background()
	awsP := cloudemu.NewAWS()
	azureP := cloudemu.NewAzure()
	gcpP := cloudemu.NewGCP()

	providers := []struct {
		name string
		d    crdriver.ContainerRegistry
	}{
		{"AWS", awsP.ECR},
		{"Azure", azureP.ACR},
		{"GCP", gcpP.ArtifactRegistry},
	}

	for _, p := range providers {
		t.Run(p.name, func(t *testing.T) {
			_, err := p.d.CreateRepository(ctx, crdriver.RepositoryConfig{
				Name:               "lifecycle-repo",
				ImageTagMutability: "MUTABLE",
			})
			if err != nil {
				t.Fatalf("CreateRepository: %v", err)
			}

			policy := crdriver.LifecyclePolicy{
				Rules: []crdriver.LifecycleRule{
					{
						Priority:    1,
						Description: "expire untagged",
						TagStatus:   "untagged",
						CountType:   "imageCountMoreThan",
						CountValue:  5,
						Action:      "expire",
					},
				},
			}
			err = p.d.PutLifecyclePolicy(ctx, "lifecycle-repo", policy)
			if err != nil {
				t.Fatalf("PutLifecyclePolicy: %v", err)
			}

			got, err := p.d.GetLifecyclePolicy(ctx, "lifecycle-repo")
			if err != nil {
				t.Fatalf("GetLifecyclePolicy: %v", err)
			}
			if len(got.Rules) != 1 {
				t.Errorf("expected 1 lifecycle rule, got %d", len(got.Rules))
			}

			_, err = p.d.EvaluateLifecyclePolicy(ctx, "lifecycle-repo")
			if err != nil {
				t.Fatalf("EvaluateLifecyclePolicy: %v", err)
			}
		})
	}
}

func TestContainerRegistryImageScan(t *testing.T) {
	ctx := context.Background()
	awsP := cloudemu.NewAWS()
	azureP := cloudemu.NewAzure()
	gcpP := cloudemu.NewGCP()

	providers := []struct {
		name string
		d    crdriver.ContainerRegistry
	}{
		{"AWS", awsP.ECR},
		{"Azure", azureP.ACR},
		{"GCP", gcpP.ArtifactRegistry},
	}

	for _, p := range providers {
		t.Run(p.name, func(t *testing.T) {
			_, err := p.d.CreateRepository(ctx, crdriver.RepositoryConfig{
				Name:               "scan-repo",
				ImageTagMutability: "MUTABLE",
				ImageScanOnPush:    true,
			})
			if err != nil {
				t.Fatalf("CreateRepository: %v", err)
			}

			_, err = p.d.PutImage(ctx, &crdriver.ImageManifest{
				Repository: "scan-repo",
				Tag:        "latest",
				Digest:     "sha256:scanme",
				SizeBytes:  2048,
			})
			if err != nil {
				t.Fatalf("PutImage: %v", err)
			}

			scanResult, err := p.d.StartImageScan(ctx, "scan-repo", "latest")
			if err != nil {
				t.Fatalf("StartImageScan: %v", err)
			}
			if scanResult.Status == "" {
				t.Errorf("expected scan status, got empty")
			}

			results, err := p.d.GetImageScanResults(ctx, "scan-repo", "latest")
			if err != nil {
				t.Fatalf("GetImageScanResults: %v", err)
			}
			if results.Repository != "scan-repo" {
				t.Errorf("expected repository scan-repo, got %s", results.Repository)
			}
		})
	}
}

// TestAWSECRPullThroughCacheRuleCustomRoleAndPrefix covers the AWS-specific
// pull-through cache rule surface: customRoleArn and upstreamRepositoryPrefix
// survive Create, Describe, Update, and Validate.
func TestAWSECRPullThroughCacheRuleCustomRoleAndPrefix(t *testing.T) {
	ctx := context.Background()
	awsP := cloudemu.NewAWS()

	const role = "arn:aws:iam::123456789012:role/ptc"

	created, err := awsP.ECR.CreatePullThroughCacheRule(ctx, &crdriver.PullThroughCacheRule{
		ECRRepositoryPrefix:      "ecr-public",
		UpstreamRegistryURL:      "public.ecr.aws",
		CustomRoleARN:            role,
		UpstreamRepositoryPrefix: "library",
	})
	if err != nil {
		t.Fatalf("CreatePullThroughCacheRule: %v", err)
	}
	if created.CustomRoleARN != role || created.UpstreamRepositoryPrefix != "library" {
		t.Fatalf("CreatePullThroughCacheRule = %+v", created)
	}

	rules, _, err := awsP.ECR.DescribePullThroughCacheRules(ctx, nil)
	if err != nil {
		t.Fatalf("DescribePullThroughCacheRules: %v", err)
	}
	if len(rules) != 1 || rules[0].CustomRoleARN != role || rules[0].UpstreamRepositoryPrefix != "library" {
		t.Fatalf("DescribePullThroughCacheRules = %+v", rules)
	}

	newRole := "arn:aws:iam::123456789012:role/ptc-2"
	updated, err := awsP.ECR.UpdatePullThroughCacheRule(ctx, "ecr-public", nil, &newRole)
	if err != nil {
		t.Fatalf("UpdatePullThroughCacheRule: %v", err)
	}
	if updated.CustomRoleARN != newRole || updated.UpstreamRepositoryPrefix != "library" {
		t.Fatalf("UpdatePullThroughCacheRule = %+v", updated)
	}

	validated, err := awsP.ECR.ValidatePullThroughCacheRule(ctx, "ecr-public")
	if err != nil {
		t.Fatalf("ValidatePullThroughCacheRule: %v", err)
	}
	if !validated.IsValid || validated.Rule.CustomRoleARN != newRole || validated.Rule.UpstreamRepositoryPrefix != "library" {
		t.Fatalf("ValidatePullThroughCacheRule = %+v", validated)
	}
}
