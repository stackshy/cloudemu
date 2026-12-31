package rds_test

import (
	"context"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/cloudwatch"
	cwtypes "github.com/aws/aws-sdk-go-v2/service/cloudwatch/types"
	awsrds "github.com/aws/aws-sdk-go-v2/service/rds"
	rdstypes "github.com/aws/aws-sdk-go-v2/service/rds/types"
	"github.com/stretchr/testify/require"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/internal/sdkconfig"
	awsserver "github.com/stackshy/cloudemu/v2/server/aws"
)

// TestUnlockEffectsSDK checks that the event and the metrics of a create are
// there when the reply is.
func TestUnlockEffectsSDK(t *testing.T) {
	cloud := cloudemu.NewAWS()
	ts := httptest.NewServer(awsserver.New(awsserver.Drivers{RDS: cloud.RDS, CloudWatch: cloud.CloudWatch}))
	t.Cleanup(ts.Close)

	ctx := context.Background()
	cfg := sdkconfig.AWS(ts.URL, "us-east-1", "test", "test", "")
	client := awsrds.NewFromConfig(cfg)

	_, err := client.CreateDBInstance(ctx, &awsrds.CreateDBInstanceInput{
		DBInstanceIdentifier: aws.String("db1"), Engine: aws.String("mysql"), DBInstanceClass: aws.String("db.t3.micro"),
		MasterUsername: aws.String("admin"), MasterUserPassword: aws.String("password1"), AllocatedStorage: aws.Int32(20),
	})
	require.NoError(t, err)

	events, err := client.DescribeEvents(ctx, &awsrds.DescribeEventsInput{
		SourceIdentifier: aws.String("db1"), SourceType: rdstypes.SourceTypeDbInstance,
	})
	require.NoError(t, err)
	require.NotEmpty(t, events.Events)

	now := time.Now()
	stats, err := cloudwatch.NewFromConfig(cfg).GetMetricStatistics(ctx, &cloudwatch.GetMetricStatisticsInput{
		Namespace: aws.String("AWS/RDS"), MetricName: aws.String("CPUUtilization"),
		Dimensions: []cwtypes.Dimension{{Name: aws.String("DBInstanceIdentifier"), Value: aws.String("db1")}},
		StartTime:  aws.Time(now.Add(-time.Hour)), EndTime: aws.Time(now.Add(time.Hour)), Period: aws.Int32(60),
		Statistics: []cwtypes.Statistic{cwtypes.StatisticSum},
	})
	require.NoError(t, err)
	require.NotEmpty(t, stats.Datapoints)
}
