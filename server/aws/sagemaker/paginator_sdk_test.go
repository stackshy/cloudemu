package sagemaker_test

import (
	"context"
	"fmt"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	awssm "github.com/aws/aws-sdk-go-v2/service/sagemaker"
	smtypes "github.com/aws/aws-sdk-go-v2/service/sagemaker/types"
	"github.com/stretchr/testify/require"

	"github.com/stackshy/cloudemu/v2/internal/drivertest"
)

// TestSDKListModelsPaginator pages ListModels two at a time, by name and by
// the default newest first. The change deletes the first model of the first
// page, or adds one that sorts before it.
func TestSDKListModelsPaginator(t *testing.T) {
	ctx := context.Background()

	tests := []struct {
		name   string
		sortBy smtypes.ModelSortKey
		order  smtypes.OrderKey
		change func(t *testing.T, c *awssm.Client, first []string)
	}{
		{"NameAscending", smtypes.ModelSortKeyName, smtypes.OrderKeyAscending, func(t *testing.T, c *awssm.Client, first []string) {
			_, err := c.DeleteModel(ctx, &awssm.DeleteModelInput{ModelName: aws.String(first[0])})
			require.NoError(t, err)
		}},
		{"NewestFirst", "", "", func(t *testing.T, c *awssm.Client, _ []string) { createModel(t, c, "a-first") }},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			url := newServer(t)
			c := awssm.NewFromConfig(newCfg(t), func(o *awssm.Options) { o.BaseEndpoint = aws.String(url) })

			for i := range 5 {
				createModel(t, c, fmt.Sprintf("model-%d", i))
			}

			drivertest.CheckKeyedPages(t, func() drivertest.Pager {
				p := awssm.NewListModelsPaginator(c, &awssm.ListModelsInput{MaxResults: aws.Int32(2), SortBy: tc.sortBy, SortOrder: tc.order})

				return drivertest.SDKPager(ctx, p.HasMorePages, p.NextPage, func(o *awssm.ListModelsOutput) []string {
					ids := make([]string, 0, len(o.Models))
					for _, m := range o.Models {
						ids = append(ids, aws.ToString(m.ModelName))
					}

					return ids
				})
			}, func(first []string) { tc.change(t, c, first) })
		})
	}
}

func createModel(t *testing.T, c *awssm.Client, name string) {
	t.Helper()

	_, err := c.CreateModel(context.Background(), &awssm.CreateModelInput{
		ModelName:        aws.String(name),
		ExecutionRoleArn: aws.String("arn:aws:iam::123456789012:role/svc"),
		PrimaryContainer: &smtypes.ContainerDefinition{Image: aws.String("inference:latest")},
	})
	require.NoError(t, err)
}
