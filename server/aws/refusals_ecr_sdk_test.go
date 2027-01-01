package aws_test

import (
	"context"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/ecr"
	ecrtypes "github.com/aws/aws-sdk-go-v2/service/ecr/types"
)

const helloDigest = "sha256:2cf24dba5fb0a30e26e83b2ac5b9e29e1b161e5c1fa7425e73043362938b9824"

func TestECRRefusals(t *testing.T) {
	repo := aws.String("app")
	many := make([]string, 101)

	for i := range many {
		many[i] = helloDigest
	}

	row := func(name string, do func(ctx context.Context, c *ecr.Client, upload *string) error) refusal {
		return refusal{name, func(ctx context.Context, cfg aws.Config) error {
			c := ecr.NewFromConfig(cfg)
			_, _ = c.CreateRepository(ctx, &ecr.CreateRepositoryInput{RepositoryName: repo})

			up, err := c.InitiateLayerUpload(ctx, &ecr.InitiateLayerUploadInput{RepositoryName: repo})
			if err != nil {
				return nil
			}

			return do(ctx, c, up.UploadId)
		}}
	}
	complete := func(in ecr.CompleteLayerUploadInput, data string) func(context.Context, *ecr.Client, *string) error {
		return func(ctx context.Context, c *ecr.Client, upload *string) error {
			if in.UploadId == nil {
				in.UploadId = upload
			} else {
				in.UploadId = aws.String("11111111-2222-3333-4444-555555555555")
			}

			if data != "" {
				if _, err := c.UploadLayerPart(ctx, &ecr.UploadLayerPartInput{
					RepositoryName: repo, UploadId: upload, PartFirstByte: aws.Int64(0), PartLastByte: aws.Int64(int64(len(data)) - 1),
					LayerPartBlob: []byte(data),
				}); err != nil {
					return nil
				}
			}

			_, err := c.CompleteLayerUpload(ctx, &in)

			return err
		}
	}
	check := func(repository string, digests []string) func(context.Context, *ecr.Client, *string) error {
		return func(ctx context.Context, c *ecr.Client, _ *string) error {
			_, err := c.BatchCheckLayerAvailability(ctx, &ecr.BatchCheckLayerAvailabilityInput{
				RepositoryName: aws.String(repository), LayerDigests: digests,
			})

			return err
		}
	}
	describe := func(repository string, id ecrtypes.ImageIdentifier) func(context.Context, *ecr.Client, *string) error {
		return func(ctx context.Context, c *ecr.Client, _ *string) error {
			_, err := c.DescribeImages(ctx, &ecr.DescribeImagesInput{
				RepositoryName: aws.String(repository), ImageIds: []ecrtypes.ImageIdentifier{id},
			})

			return err
		}
	}
	hello := []string{helloDigest}

	checkRefusals(t, "ecr", []refusal{
		row("complete no digest", complete(ecr.CompleteLayerUploadInput{RepositoryName: repo, LayerDigests: []string{}}, "")),
		row("complete many digests", complete(ecr.CompleteLayerUploadInput{RepositoryName: repo, LayerDigests: many}, "hello")),
		row("complete unknown upload",
			complete(ecr.CompleteLayerUploadInput{RepositoryName: repo, UploadId: repo, LayerDigests: hello}, "")),
		row("complete empty upload", complete(ecr.CompleteLayerUploadInput{RepositoryName: repo, LayerDigests: hello}, "")),
		row("complete known layer", func(ctx context.Context, c *ecr.Client, upload *string) error {
			in := ecr.CompleteLayerUploadInput{RepositoryName: repo, LayerDigests: hello}
			if err := complete(in, "hello")(ctx, c, upload); err != nil {
				return nil
			}

			again, err := c.InitiateLayerUpload(ctx, &ecr.InitiateLayerUploadInput{RepositoryName: repo})
			if err != nil {
				return nil
			}

			return complete(in, "hello")(ctx, c, again.UploadId)
		}),
		row("check no digest", check("app", []string{})),
		row("check many digests", check("app", many)),
		row("check no repository", check("none", hello)),
		row("describe digest", describe("app", ecrtypes.ImageIdentifier{ImageDigest: aws.String(helloDigest)})),
		row("describe tag", describe("app", ecrtypes.ImageIdentifier{ImageTag: aws.String("v9")})),
		row("describe no repository", describe("none", ecrtypes.ImageIdentifier{ImageTag: aws.String("v9")})),
	})
}
