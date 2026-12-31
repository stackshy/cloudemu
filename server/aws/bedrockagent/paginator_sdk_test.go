package bedrockagent_test

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	awsba "github.com/aws/aws-sdk-go-v2/service/bedrockagent"
	batypes "github.com/aws/aws-sdk-go-v2/service/bedrockagent/types"
	"github.com/stretchr/testify/require"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/drivertest"
)

const pagedItems = 5

// TestListPaginators walks each Bedrock Agents list with the SDK paginator,
// two items a page, and changes the list after the first page.
func TestListPaginators(t *testing.T) {
	tests := []struct {
		name string
		run  func(t *testing.T, ctx context.Context, c *awsba.Client, clock *config.FakeClock)
	}{
		{"ListAgents", pageAgents},
		{"ListKnowledgeBases", pageKnowledgeBases},
		{"ListDataSources", pageDataSources},
		{"ListFlows", pageFlows},
		{"ListAgentActionGroups", pageActionGroups},
		{"ListFlowVersions", pageFlowVersions},
		{"ListAgentAliases", pageAgentAliases},
		{"ListIngestionJobs", pageIngestionJobs},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			clock := config.NewFakeClock(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
			tc.run(t, context.Background(), newClientWith(t, config.NewOptions(config.WithClock(clock))), clock)
		})
	}
}

func pageAgents(t *testing.T, ctx context.Context, c *awsba.Client, _ *config.FakeClock) {
	for i := range pagedItems {
		createAgent(t, c, fmt.Sprintf("agent-%d", i), "")
	}

	drivertest.CheckKeyedPages(t, func() drivertest.Pager {
		p := awsba.NewListAgentsPaginator(c, &awsba.ListAgentsInput{MaxResults: aws.Int32(2)})

		return drivertest.SDKPager(ctx, p.HasMorePages, p.NextPage, func(o *awsba.ListAgentsOutput) []string {
			ids := make([]string, 0, len(o.AgentSummaries))
			for _, a := range o.AgentSummaries {
				ids = append(ids, aws.ToString(a.AgentId))
			}

			return ids
		})
	}, func(first []string) {
		_, err := c.DeleteAgent(ctx, &awsba.DeleteAgentInput{AgentId: aws.String(first[0])})
		require.NoError(t, err)
	})
}

func pageKnowledgeBases(t *testing.T, ctx context.Context, c *awsba.Client, _ *config.FakeClock) {
	for i := range pagedItems {
		createKnowledgeBase(t, c, fmt.Sprintf("kb-%d", i))
	}

	drivertest.CheckKeyedPages(t, func() drivertest.Pager {
		p := awsba.NewListKnowledgeBasesPaginator(c, &awsba.ListKnowledgeBasesInput{MaxResults: aws.Int32(2)})

		return drivertest.SDKPager(ctx, p.HasMorePages, p.NextPage, func(o *awsba.ListKnowledgeBasesOutput) []string {
			ids := make([]string, 0, len(o.KnowledgeBaseSummaries))
			for _, kb := range o.KnowledgeBaseSummaries {
				ids = append(ids, aws.ToString(kb.KnowledgeBaseId))
			}

			return ids
		})
	}, func(first []string) {
		_, err := c.DeleteKnowledgeBase(ctx, &awsba.DeleteKnowledgeBaseInput{KnowledgeBaseId: aws.String(first[0])})
		require.NoError(t, err)
	})
}

func pageDataSources(t *testing.T, ctx context.Context, c *awsba.Client, _ *config.FakeClock) {
	kbID := createKnowledgeBase(t, c, "kb")

	for i := range pagedItems {
		_, err := c.CreateDataSource(ctx, s3DataSourceInput(kbID, fmt.Sprintf("ds-%d", i)))
		require.NoError(t, err)
	}

	drivertest.CheckKeyedPages(t, func() drivertest.Pager {
		p := awsba.NewListDataSourcesPaginator(c, &awsba.ListDataSourcesInput{KnowledgeBaseId: aws.String(kbID), MaxResults: aws.Int32(2)})

		return drivertest.SDKPager(ctx, p.HasMorePages, p.NextPage, func(o *awsba.ListDataSourcesOutput) []string {
			ids := make([]string, 0, len(o.DataSourceSummaries))
			for _, ds := range o.DataSourceSummaries {
				ids = append(ids, aws.ToString(ds.DataSourceId))
			}

			return ids
		})
	}, func(first []string) {
		_, err := c.DeleteDataSource(ctx, &awsba.DeleteDataSourceInput{KnowledgeBaseId: aws.String(kbID), DataSourceId: aws.String(first[0])})
		require.NoError(t, err)
	})
}

func pageFlows(t *testing.T, ctx context.Context, c *awsba.Client, _ *config.FakeClock) {
	for i := range pagedItems {
		createFlow(t, c, fmt.Sprintf("flow-%d", i))
	}

	drivertest.CheckKeyedPages(t, func() drivertest.Pager {
		p := awsba.NewListFlowsPaginator(c, &awsba.ListFlowsInput{MaxResults: aws.Int32(2)})

		return drivertest.SDKPager(ctx, p.HasMorePages, p.NextPage, func(o *awsba.ListFlowsOutput) []string {
			ids := make([]string, 0, len(o.FlowSummaries))
			for _, f := range o.FlowSummaries {
				ids = append(ids, aws.ToString(f.Id))
			}

			return ids
		})
	}, func(first []string) {
		_, err := c.DeleteFlow(ctx, &awsba.DeleteFlowInput{FlowIdentifier: aws.String(first[0])})
		require.NoError(t, err)
	})
}

// Action groups are children of one agent version, so this pages a store
// prefix.
func pageActionGroups(t *testing.T, ctx context.Context, c *awsba.Client, _ *config.FakeClock) {
	agentID := createAgent(t, c, "tools", "")

	for i := range pagedItems {
		_, err := c.CreateAgentActionGroup(ctx, &awsba.CreateAgentActionGroupInput{
			AgentId: aws.String(agentID), AgentVersion: aws.String("DRAFT"), ActionGroupName: aws.String(fmt.Sprintf("group-%d", i)),
			ActionGroupExecutor: &batypes.ActionGroupExecutorMemberLambda{Value: "arn:aws:lambda:us-east-1:123456789012:function:tool"},
		})
		require.NoError(t, err)
	}

	drivertest.CheckKeyedPages(t, func() drivertest.Pager {
		p := awsba.NewListAgentActionGroupsPaginator(c, &awsba.ListAgentActionGroupsInput{
			AgentId: aws.String(agentID), AgentVersion: aws.String("DRAFT"), MaxResults: aws.Int32(2),
		})

		return drivertest.SDKPager(ctx, p.HasMorePages, p.NextPage, func(o *awsba.ListAgentActionGroupsOutput) []string {
			ids := make([]string, 0, len(o.ActionGroupSummaries))
			for _, g := range o.ActionGroupSummaries {
				ids = append(ids, aws.ToString(g.ActionGroupId))
			}

			return ids
		})
	}, func(first []string) {
		_, err := c.DeleteAgentActionGroup(ctx, &awsba.DeleteAgentActionGroupInput{
			AgentId: aws.String(agentID), AgentVersion: aws.String("DRAFT"), ActionGroupId: aws.String(first[0]),
		})
		require.NoError(t, err)
	})
}

// Versions list DRAFT first, then by number; the change deletes version 1.
func pageFlowVersions(t *testing.T, ctx context.Context, c *awsba.Client, _ *config.FakeClock) {
	flowID, _ := createFlow(t, c, "pipeline")

	for range pagedItems {
		_, err := c.CreateFlowVersion(ctx, &awsba.CreateFlowVersionInput{FlowIdentifier: aws.String(flowID)})
		require.NoError(t, err)
	}

	drivertest.CheckKeyedPages(t, func() drivertest.Pager {
		p := awsba.NewListFlowVersionsPaginator(c, &awsba.ListFlowVersionsInput{FlowIdentifier: aws.String(flowID), MaxResults: aws.Int32(2)})

		return drivertest.SDKPager(ctx, p.HasMorePages, p.NextPage, func(o *awsba.ListFlowVersionsOutput) []string {
			ids := make([]string, 0, len(o.FlowVersionSummaries))
			for _, v := range o.FlowVersionSummaries {
				ids = append(ids, aws.ToString(v.Version))
			}

			return ids
		})
	}, func(first []string) {
		_, err := c.DeleteFlowVersion(ctx, &awsba.DeleteFlowVersionInput{FlowIdentifier: aws.String(flowID), FlowVersion: aws.String(first[1])})
		require.NoError(t, err)
	})
}

// The test alias lists first and cannot be deleted, so the change deletes the
// last alias of the first page.
func pageAgentAliases(t *testing.T, ctx context.Context, c *awsba.Client, _ *config.FakeClock) {
	agentID := createAgent(t, c, "deployer", "")

	for i := range pagedItems {
		_, err := c.CreateAgentAlias(ctx, &awsba.CreateAgentAliasInput{AgentId: aws.String(agentID), AgentAliasName: aws.String(fmt.Sprintf("alias-%d", i))})
		require.NoError(t, err)
	}

	drivertest.CheckKeyedPages(t, func() drivertest.Pager {
		p := awsba.NewListAgentAliasesPaginator(c, &awsba.ListAgentAliasesInput{AgentId: aws.String(agentID), MaxResults: aws.Int32(2)})

		return drivertest.SDKPager(ctx, p.HasMorePages, p.NextPage, func(o *awsba.ListAgentAliasesOutput) []string {
			ids := make([]string, 0, len(o.AgentAliasSummaries))
			for _, a := range o.AgentAliasSummaries {
				ids = append(ids, aws.ToString(a.AgentAliasId))
			}

			return ids
		})
	}, func(first []string) {
		_, err := c.DeleteAgentAlias(ctx, &awsba.DeleteAgentAliasInput{AgentId: aws.String(agentID), AgentAliasId: aws.String(first[len(first)-1])})
		require.NoError(t, err)
	})
}

// Jobs cannot be deleted; newest first, a job started after the first page
// sorts before it.
func pageIngestionJobs(t *testing.T, ctx context.Context, c *awsba.Client, clock *config.FakeClock) {
	kbID := createKnowledgeBase(t, c, "jobs")
	dsID := createDataSource(t, c, kbID, batypes.DataSourceTypeS3)

	start := func() {
		clock.Advance(time.Minute)

		_, err := c.StartIngestionJob(ctx, &awsba.StartIngestionJobInput{KnowledgeBaseId: aws.String(kbID), DataSourceId: aws.String(dsID)})
		require.NoError(t, err)
	}

	for range pagedItems {
		start()
	}

	drivertest.CheckKeyedPages(t, func() drivertest.Pager {
		p := awsba.NewListIngestionJobsPaginator(c, &awsba.ListIngestionJobsInput{
			KnowledgeBaseId: aws.String(kbID), DataSourceId: aws.String(dsID), MaxResults: aws.Int32(2),
			SortBy: &batypes.IngestionJobSortBy{Attribute: batypes.IngestionJobSortByAttributeStartedAt, Order: batypes.SortOrderDescending},
		})

		return drivertest.SDKPager(ctx, p.HasMorePages, p.NextPage, func(o *awsba.ListIngestionJobsOutput) []string {
			ids := make([]string, 0, len(o.IngestionJobSummaries))
			for _, j := range o.IngestionJobSummaries {
				ids = append(ids, aws.ToString(j.IngestionJobId))
			}

			return ids
		})
	}, func([]string) { start() })
}
