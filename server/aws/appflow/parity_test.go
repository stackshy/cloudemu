package appflow_test

import (
	"context"
	"errors"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	awsappflow "github.com/aws/aws-sdk-go-v2/service/appflow"
	aftypes "github.com/aws/aws-sdk-go-v2/service/appflow/types"
)

func scheduledFlowInput(name string) *awsappflow.CreateFlowInput {
	in := s3FlowInput(name, "scheduled")
	in.TriggerConfig = &aftypes.TriggerConfig{
		TriggerType: aftypes.TriggerTypeScheduled,
		TriggerProperties: &aftypes.TriggerProperties{
			Scheduled: &aftypes.ScheduledTriggerProperties{ScheduleExpression: aws.String("rate(1days)")},
		},
	}

	return in
}

func TestSDKStartFlowExecutionRecords(t *testing.T) {
	ctx := context.Background()
	c := newClient(t)

	if _, err := c.CreateFlow(ctx, s3FlowInput("od", "x")); err != nil {
		t.Fatalf("CreateFlow: %v", err)
	}

	var ids []string

	for range 2 {
		out, err := c.StartFlow(ctx, &awsappflow.StartFlowInput{FlowName: aws.String("od")})
		if err != nil {
			t.Fatalf("StartFlow: %v", err)
		}

		ids = append(ids, aws.ToString(out.ExecutionId))
	}

	recs, err := c.DescribeFlowExecutionRecords(ctx, &awsappflow.DescribeFlowExecutionRecordsInput{
		FlowName: aws.String("od"),
	})
	if err != nil {
		t.Fatalf("DescribeFlowExecutionRecords: %v", err)
	}

	if len(recs.FlowExecutions) != 2 {
		t.Fatalf("executions = %d, want 2", len(recs.FlowExecutions))
	}

	if aws.ToString(recs.FlowExecutions[0].ExecutionId) != ids[1] ||
		recs.FlowExecutions[0].ExecutionStatus != aftypes.ExecutionStatusSuccessful ||
		recs.FlowExecutions[0].StartedAt == nil {
		t.Fatalf("newest execution wrong: %+v", recs.FlowExecutions[0])
	}

	_, err = c.DescribeFlowExecutionRecords(ctx, &awsappflow.DescribeFlowExecutionRecordsInput{
		FlowName: aws.String("missing"),
	})

	var nf *aftypes.ResourceNotFoundException
	if !errors.As(err, &nf) {
		t.Fatalf("missing flow: got %v, want ResourceNotFoundException", err)
	}
}

func TestSDKStopFlowOnDemandUnsupported(t *testing.T) {
	ctx := context.Background()
	c := newClient(t)

	if _, err := c.CreateFlow(ctx, s3FlowInput("od", "x")); err != nil {
		t.Fatalf("CreateFlow: %v", err)
	}

	_, err := c.StopFlow(ctx, &awsappflow.StopFlowInput{FlowName: aws.String("od")})

	var un *aftypes.UnsupportedOperationException
	if !errors.As(err, &un) {
		t.Fatalf("StopFlow on OnDemand: got %v, want UnsupportedOperationException", err)
	}
}

func TestSDKDeleteActiveScheduledFlow(t *testing.T) {
	ctx := context.Background()
	c := newClient(t)

	if _, err := c.CreateFlow(ctx, scheduledFlowInput("sch")); err != nil {
		t.Fatalf("CreateFlow: %v", err)
	}

	start, err := c.StartFlow(ctx, &awsappflow.StartFlowInput{FlowName: aws.String("sch")})
	if err != nil {
		t.Fatalf("StartFlow: %v", err)
	}

	if start.ExecutionId != nil {
		t.Fatalf("scheduled StartFlow returned executionId %q", aws.ToString(start.ExecutionId))
	}

	_, err = c.DeleteFlow(ctx, &awsappflow.DeleteFlowInput{FlowName: aws.String("sch")})

	var conflict *aftypes.ConflictException
	if !errors.As(err, &conflict) {
		t.Fatalf("DeleteFlow on Active: got %v, want ConflictException", err)
	}

	if _, err = c.StopFlow(ctx, &awsappflow.StopFlowInput{FlowName: aws.String("sch")}); err != nil {
		t.Fatalf("StopFlow: %v", err)
	}

	if _, err = c.DeleteFlow(ctx, &awsappflow.DeleteFlowInput{FlowName: aws.String("sch")}); err != nil {
		t.Fatalf("DeleteFlow after stop: %v", err)
	}

	if _, err = c.CreateFlow(ctx, scheduledFlowInput("sch2")); err != nil {
		t.Fatalf("CreateFlow: %v", err)
	}

	// A freshly created scheduled flow is Draft, so a plain delete succeeds
	// (this is the path terraform destroy takes).
	if _, err = c.CreateFlow(ctx, scheduledFlowInput("draft")); err != nil {
		t.Fatalf("CreateFlow: %v", err)
	}

	if _, err = c.DeleteFlow(ctx, &awsappflow.DeleteFlowInput{FlowName: aws.String("draft")}); err != nil {
		t.Fatalf("DeleteFlow on Draft scheduled flow: %v", err)
	}

	if _, err = c.StartFlow(ctx, &awsappflow.StartFlowInput{FlowName: aws.String("sch2")}); err != nil {
		t.Fatalf("StartFlow: %v", err)
	}

	if _, err = c.DeleteFlow(ctx, &awsappflow.DeleteFlowInput{
		FlowName: aws.String("sch2"), ForceDelete: true,
	}); err != nil {
		t.Fatalf("forceDelete on Active: %v", err)
	}
}

func TestSDKDeleteConnectorProfileInUse(t *testing.T) {
	ctx := context.Background()
	c := newClient(t)

	if _, err := c.CreateConnectorProfile(ctx, &awsappflow.CreateConnectorProfileInput{
		ConnectorProfileName: aws.String("p1"),
		ConnectorType:        aftypes.ConnectorTypeSalesforce,
		ConnectionMode:       aftypes.ConnectionModePublic,
		ConnectorProfileConfig: &aftypes.ConnectorProfileConfig{
			ConnectorProfileProperties: &aftypes.ConnectorProfileProperties{
				Salesforce: &aftypes.SalesforceConnectorProfileProperties{
					InstanceUrl: aws.String("https://example.my.salesforce.com"),
				},
			},
		},
	}); err != nil {
		t.Fatalf("CreateConnectorProfile: %v", err)
	}

	in := s3FlowInput("uses-p1", "x")
	in.SourceFlowConfig.ConnectorProfileName = aws.String("p1")

	if _, err := c.CreateFlow(ctx, in); err != nil {
		t.Fatalf("CreateFlow: %v", err)
	}

	_, err := c.DeleteConnectorProfile(ctx, &awsappflow.DeleteConnectorProfileInput{
		ConnectorProfileName: aws.String("p1"),
	})

	var conflict *aftypes.ConflictException
	if !errors.As(err, &conflict) {
		t.Fatalf("delete in-use profile: got %v, want ConflictException", err)
	}

	if _, err = c.DeleteConnectorProfile(ctx, &awsappflow.DeleteConnectorProfileInput{
		ConnectorProfileName: aws.String("p1"), ForceDelete: true,
	}); err != nil {
		t.Fatalf("forceDelete: %v", err)
	}
}
