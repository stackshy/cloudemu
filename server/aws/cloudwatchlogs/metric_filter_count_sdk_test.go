package cloudwatchlogs_test

import (
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	cwl "github.com/aws/aws-sdk-go-v2/service/cloudwatchlogs"
	cwltypes "github.com/aws/aws-sdk-go-v2/service/cloudwatchlogs/types"
)

func TestSDKMetricFilterCount(t *testing.T) {
	c := newLogsClient(t)
	group := aws.String("/app/count")

	if _, err := c.CreateLogGroup(t.Context(), &cwl.CreateLogGroupInput{LogGroupName: group}); err != nil {
		t.Fatalf("CreateLogGroup: %v", err)
	}

	if _, err := c.PutMetricFilter(t.Context(), &cwl.PutMetricFilterInput{
		LogGroupName: group, FilterName: aws.String("f"), FilterPattern: aws.String("ERROR"),
		MetricTransformations: []cwltypes.MetricTransformation{{
			MetricName: aws.String("Errors"), MetricNamespace: aws.String("App"), MetricValue: aws.String("1"),
		}},
	}); err != nil {
		t.Fatalf("PutMetricFilter: %v", err)
	}

	out, err := c.DescribeLogGroups(t.Context(), &cwl.DescribeLogGroupsInput{LogGroupNamePrefix: group})
	if err != nil || len(out.LogGroups) != 1 {
		t.Fatalf("DescribeLogGroups: %+v, %v", out, err)
	}

	if got := aws.ToInt32(out.LogGroups[0].MetricFilterCount); got != 1 {
		t.Fatalf("metricFilterCount = %d, want 1", got)
	}
}
