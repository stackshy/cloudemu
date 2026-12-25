package bedrockagentruntime_test

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	awsba "github.com/aws/aws-sdk-go-v2/service/bedrockagent"
	batypes "github.com/aws/aws-sdk-go-v2/service/bedrockagent/types"
	agentruntime "github.com/aws/aws-sdk-go-v2/service/bedrockagentruntime"
	rttypes "github.com/aws/aws-sdk-go-v2/service/bedrockagentruntime/types"
	"github.com/stretchr/testify/require"

	"github.com/stackshy/cloudemu/v2/internal/drivertest"
)

const pagedItems = 5

// TestListPaginators walks each runtime list with the SDK paginator, two
// items a page. The lists run newest first, so the change adds a record a
// minute later than the rest: it sorts before the first page.
func TestListPaginators(t *testing.T) {
	tests := []struct {
		name string
		run  func(t *testing.T, ctx context.Context, s *stack)
	}{
		{"ListSessions", pageSessions},
		{"ListInvocations", pageInvocations},
		{"ListInvocationSteps", pageInvocationSteps},
		{"ListFlowExecutions", pageFlowExecutions},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) { tc.run(t, context.Background(), newStack(t)) })
	}
}

func pageSessions(t *testing.T, ctx context.Context, s *stack) {
	create := func() {
		s.clock.Advance(time.Minute)

		_, err := s.runtime.CreateSession(ctx, &agentruntime.CreateSessionInput{})
		require.NoError(t, err)
	}

	for range pagedItems {
		create()
	}

	drivertest.CheckKeyedPages(t, func() drivertest.Pager {
		p := agentruntime.NewListSessionsPaginator(s.runtime, &agentruntime.ListSessionsInput{MaxResults: aws.Int32(2)})

		return drivertest.SDKPager(ctx, p.HasMorePages, p.NextPage, func(o *agentruntime.ListSessionsOutput) []string {
			ids := make([]string, 0, len(o.SessionSummaries))
			for _, ss := range o.SessionSummaries {
				ids = append(ids, aws.ToString(ss.SessionId))
			}

			return ids
		})
	}, func([]string) { create() })
}

func pageInvocations(t *testing.T, ctx context.Context, s *stack) {
	sess, err := s.runtime.CreateSession(ctx, &agentruntime.CreateSessionInput{})
	require.NoError(t, err)

	create := func() {
		s.clock.Advance(time.Minute)

		_, err := s.runtime.CreateInvocation(ctx, &agentruntime.CreateInvocationInput{SessionIdentifier: sess.SessionId})
		require.NoError(t, err)
	}

	for range pagedItems {
		create()
	}

	drivertest.CheckKeyedPages(t, func() drivertest.Pager {
		p := agentruntime.NewListInvocationsPaginator(s.runtime, &agentruntime.ListInvocationsInput{
			SessionIdentifier: sess.SessionId, MaxResults: aws.Int32(2),
		})

		return drivertest.SDKPager(ctx, p.HasMorePages, p.NextPage, func(o *agentruntime.ListInvocationsOutput) []string {
			ids := make([]string, 0, len(o.InvocationSummaries))
			for _, inv := range o.InvocationSummaries {
				ids = append(ids, aws.ToString(inv.InvocationId))
			}

			return ids
		})
	}, func([]string) { create() })
}

func pageInvocationSteps(t *testing.T, ctx context.Context, s *stack) {
	sess, err := s.runtime.CreateSession(ctx, &agentruntime.CreateSessionInput{})
	require.NoError(t, err)

	inv, err := s.runtime.CreateInvocation(ctx, &agentruntime.CreateInvocationInput{SessionIdentifier: sess.SessionId})
	require.NoError(t, err)

	stepTime := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	put := func() {
		stepTime = stepTime.Add(time.Minute)

		_, err := s.runtime.PutInvocationStep(ctx, &agentruntime.PutInvocationStepInput{
			SessionIdentifier: sess.SessionId, InvocationIdentifier: inv.InvocationId, InvocationStepTime: aws.Time(stepTime),
			Payload: &rttypes.InvocationStepPayloadMemberContentBlocks{Value: []rttypes.BedrockSessionContentBlock{
				&rttypes.BedrockSessionContentBlockMemberText{Value: "step"},
			}},
		})
		require.NoError(t, err)
	}

	for range pagedItems {
		put()
	}

	drivertest.CheckKeyedPages(t, func() drivertest.Pager {
		p := agentruntime.NewListInvocationStepsPaginator(s.runtime, &agentruntime.ListInvocationStepsInput{
			SessionIdentifier: sess.SessionId, InvocationIdentifier: inv.InvocationId, MaxResults: aws.Int32(2),
		})

		return drivertest.SDKPager(ctx, p.HasMorePages, p.NextPage, func(o *agentruntime.ListInvocationStepsOutput) []string {
			ids := make([]string, 0, len(o.InvocationStepSummaries))
			for _, st := range o.InvocationStepSummaries {
				ids = append(ids, aws.ToString(st.InvocationStepId))
			}

			return ids
		})
	}, func([]string) { put() })
}

func pageFlowExecutions(t *testing.T, ctx context.Context, s *stack) {
	flowID := s.newFlow(t)

	_, err := s.agent.PrepareFlow(ctx, &awsba.PrepareFlowInput{FlowIdentifier: aws.String(flowID)})
	require.NoError(t, err)

	_, err = s.agent.CreateFlowVersion(ctx, &awsba.CreateFlowVersionInput{FlowIdentifier: aws.String(flowID)})
	require.NoError(t, err)

	alias, err := s.agent.CreateFlowAlias(ctx, &awsba.CreateFlowAliasInput{
		FlowIdentifier: aws.String(flowID), Name: aws.String("live"),
		RoutingConfiguration: []batypes.FlowAliasRoutingConfigurationListItem{{FlowVersion: aws.String("1")}},
	})
	require.NoError(t, err)

	runs := 0
	start := func() {
		s.clock.Advance(time.Minute)

		runs++

		_, err := s.runtime.StartFlowExecution(ctx, &agentruntime.StartFlowExecutionInput{
			FlowIdentifier: aws.String(flowID), FlowAliasIdentifier: alias.Id, Inputs: flowInput("run"),
			FlowExecutionName: aws.String(fmt.Sprintf("run-%d", runs)),
		})
		require.NoError(t, err)
	}

	for range pagedItems {
		start()
	}

	drivertest.CheckKeyedPages(t, func() drivertest.Pager {
		p := agentruntime.NewListFlowExecutionsPaginator(s.runtime, &agentruntime.ListFlowExecutionsInput{
			FlowIdentifier: aws.String(flowID), FlowAliasIdentifier: alias.Id, MaxResults: aws.Int32(2),
		})

		return drivertest.SDKPager(ctx, p.HasMorePages, p.NextPage, func(o *agentruntime.ListFlowExecutionsOutput) []string {
			ids := make([]string, 0, len(o.FlowExecutionSummaries))
			for _, e := range o.FlowExecutionSummaries {
				ids = append(ids, aws.ToString(e.ExecutionArn))
			}

			return ids
		})
	}, func([]string) { start() })
}
