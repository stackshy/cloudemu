package emr_test

import (
	"context"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	awsconfig "github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/cloudwatch"
	cwtypes "github.com/aws/aws-sdk-go-v2/service/cloudwatch/types"
	"github.com/aws/aws-sdk-go-v2/service/emr"
	emrtypes "github.com/aws/aws-sdk-go-v2/service/emr/types"

	cloudemu "github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/config"
	awsserver "github.com/stackshy/cloudemu/v2/server/aws"
)

func TestEMRMetricsViaProviderTickables(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2025, 2, 1, 12, 0, 0, 0, time.UTC)
	fc := config.NewFakeClock(now)
	p := cloudemu.NewAWS(config.WithClock(fc), config.WithRegion("us-east-1"), config.WithAccountID(testAccountID))

	ts := httptest.NewServer(awsserver.NewFromProvider(p))
	t.Cleanup(ts.Close)

	cfg, err := awsconfig.LoadDefaultConfig(ctx,
		awsconfig.WithRegion("us-east-1"),
		awsconfig.WithCredentialsProvider(credentials.NewStaticCredentialsProvider("test", "test", "")),
	)
	if err != nil {
		t.Fatalf("aws config: %v", err)
	}

	emrClient := emr.NewFromConfig(cfg, func(o *emr.Options) { o.BaseEndpoint = aws.String(ts.URL) })
	cwClient := cloudwatch.NewFromConfig(cfg, func(o *cloudwatch.Options) { o.BaseEndpoint = aws.String(ts.URL) })

	runOut, err := emrClient.RunJobFlow(ctx, &emr.RunJobFlowInput{
		Name: aws.String("tickable-cluster"),
		Instances: &emrtypes.JobFlowInstancesConfig{
			InstanceCount:               aws.Int32(3),
			MasterInstanceType:          aws.String("m5.xlarge"),
			KeepJobFlowAliveWhenNoSteps: aws.Bool(true),
		},
	})
	if err != nil {
		t.Fatalf("RunJobFlow: %v", err)
	}

	clusterID := aws.ToString(runOut.JobFlowId)

	for _, tk := range p.Tickables() {
		tk.Tick(context.Background(), fc.Now())
	}

	stats, err := cwClient.GetMetricStatistics(ctx, &cloudwatch.GetMetricStatisticsInput{
		Namespace:  aws.String("AWS/ElasticMapReduce"),
		MetricName: aws.String("IsIdle"),
		Dimensions: []cwtypes.Dimension{{Name: aws.String("JobFlowId"), Value: aws.String(clusterID)}},
		StartTime:  aws.Time(now.Add(-5 * time.Minute)),
		EndTime:    aws.Time(now.Add(5 * time.Minute)),
		Period:     aws.Int32(300),
		Statistics: []cwtypes.Statistic{cwtypes.StatisticAverage},
	})
	if err != nil {
		t.Fatalf("GetMetricStatistics: %v", err)
	}
	if len(stats.Datapoints) != 1 || aws.ToFloat64(stats.Datapoints[0].Average) != 1 {
		t.Fatalf("IsIdle datapoints = %+v, want 1 datapoint with Average=1", stats.Datapoints)
	}
}
