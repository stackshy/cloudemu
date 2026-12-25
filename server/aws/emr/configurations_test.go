package emr_test

import (
	"context"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/emr"
	emrtypes "github.com/aws/aws-sdk-go-v2/service/emr/types"
)

// TestSDKClusterConfigurationsRoundTrip checks DescribeCluster returns the
// application configurations RunJobFlow was given.
func TestSDKClusterConfigurationsRoundTrip(t *testing.T) {
	c := newEMRClient(t)
	ctx := context.Background()

	out, err := c.RunJobFlow(ctx, &emr.RunJobFlowInput{
		Name: aws.String("spark"), Instances: &emrtypes.JobFlowInstancesConfig{},
		Configurations: []emrtypes.Configuration{{
			Classification: aws.String("spark-defaults"), Properties: map[string]string{"spark.executor.memory": "4g"},
			Configurations: []emrtypes.Configuration{{Classification: aws.String("export")}},
		}},
	})
	if err != nil {
		t.Fatalf("RunJobFlow: %v", err)
	}

	desc, err := c.DescribeCluster(ctx, &emr.DescribeClusterInput{ClusterId: out.JobFlowId})
	if err != nil || len(desc.Cluster.Configurations) != 1 {
		t.Fatalf("DescribeCluster = %+v, %v; want one configuration", desc, err)
	}

	got := desc.Cluster.Configurations[0]
	if aws.ToString(got.Classification) != "spark-defaults" || got.Properties["spark.executor.memory"] != "4g" ||
		len(got.Configurations) != 1 {
		t.Fatalf("configuration = %+v", got)
	}
}
