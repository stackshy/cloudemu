package redshift_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/credentials"
	awsredshift "github.com/aws/aws-sdk-go-v2/service/redshift"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/settle"
	awsserver "github.com/stackshy/cloudemu/v2/server/aws"
)

// TestSDKRedshiftPausedClusterRefusesChanges checks the InvalidClusterState
// fault of the operations that need an available cluster.
func TestSDKRedshiftPausedClusterRefusesChanges(t *testing.T) {
	client := newSDKClient(t)
	ctx := context.Background()
	id := aws.String("c1")

	mustCluster(t, client, "c1")

	_, err := client.PauseCluster(ctx, &awsredshift.PauseClusterInput{ClusterIdentifier: id})
	noErr(t, err)

	_, err = client.ModifyCluster(ctx, &awsredshift.ModifyClusterInput{
		ClusterIdentifier: id, NodeType: aws.String("ra3.4xlarge"), NumberOfNodes: aws.Int32(4),
	})
	wantFault(t, err, "InvalidClusterState", http.StatusBadRequest)

	_, err = client.RebootCluster(ctx, &awsredshift.RebootClusterInput{ClusterIdentifier: id})
	wantFault(t, err, "InvalidClusterState", http.StatusBadRequest)

	_, err = client.CreateClusterSnapshot(ctx, &awsredshift.CreateClusterSnapshotInput{
		ClusterIdentifier: id, SnapshotIdentifier: aws.String("s1"),
	})
	wantFault(t, err, "InvalidClusterState", http.StatusBadRequest)

	_, err = client.ResumeCluster(ctx, &awsredshift.ResumeClusterInput{ClusterIdentifier: id})
	noErr(t, err)

	_, err = client.ModifyCluster(ctx, &awsredshift.ModifyClusterInput{
		ClusterIdentifier: id, NodeType: aws.String("ra3.4xlarge"), NumberOfNodes: aws.Int32(4),
	})
	noErr(t, err)
}

func TestSDKRedshiftResizeFaults(t *testing.T) {
	client := newSDKClient(t)
	ctx := context.Background()

	mustCluster(t, client, "c1")

	for _, tc := range []struct {
		in   awsredshift.ResizeClusterInput
		code string
	}{
		{awsredshift.ResizeClusterInput{NodeType: aws.String("bogus.large"), NumberOfNodes: aws.Int32(500)}, "UnsupportedOptionFault"},
		{awsredshift.ResizeClusterInput{NumberOfNodes: aws.Int32(500)}, "NumberOfNodesPerClusterLimitExceeded"},
		{awsredshift.ResizeClusterInput{ClusterType: aws.String("multi-node"), NumberOfNodes: aws.Int32(1)}, "InvalidParameterCombination"},
	} {
		tc.in.ClusterIdentifier = aws.String("c1")
		_, err := client.ResizeCluster(ctx, &tc.in)
		wantFault(t, err, tc.code, http.StatusBadRequest)
	}
}

// TestSDKRedshiftAsyncCreateModifyResize follows terraform with --async-settle:
// it waits for ClusterAvailabilityStatus "Available" between changes, and needs
// "Modifying" while the cluster is not ready.
func TestSDKRedshiftAsyncCreateModifyResize(t *testing.T) {
	fc := config.NewFakeClock(time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC))
	ts := httptest.NewServer(awsserver.NewFromProvider(cloudemu.NewAWS(config.WithClock(fc), config.WithAsyncSettle())))
	t.Cleanup(ts.Close)

	client := awsredshift.NewFromConfig(aws.Config{
		Region: "us-east-1", BaseEndpoint: aws.String(ts.URL),
		Credentials: credentials.NewStaticCredentialsProvider("test", "test", ""),
	})
	ctx := context.Background()
	id := aws.String("c1")

	wantStatus := func(status, availability string) {
		t.Helper()

		out, err := client.DescribeClusters(ctx, &awsredshift.DescribeClustersInput{ClusterIdentifier: id})
		noErr(t, err)

		c := out.Clusters[0]
		if aws.ToString(c.ClusterStatus) != status || aws.ToString(c.ClusterAvailabilityStatus) != availability {
			t.Fatalf("status = %s/%s, want %s/%s", aws.ToString(c.ClusterStatus), aws.ToString(c.ClusterAvailabilityStatus),
				status, availability)
		}
	}

	mustCluster(t, client, "c1")
	wantStatus("creating", "Modifying")

	resize := &awsredshift.ModifyClusterInput{
		ClusterIdentifier: id, ClusterType: aws.String("multi-node"), NodeType: aws.String("ra3.4xlarge"), NumberOfNodes: aws.Int32(4),
	}
	_, err := client.ModifyCluster(ctx, resize)
	wantFault(t, err, "InvalidClusterState", http.StatusBadRequest)

	fc.Advance(settle.DefaultClusterSettle)
	wantStatus("available", "Available")

	_, err = client.ModifyCluster(ctx, resize)
	noErr(t, err)
	wantStatus("resizing", "Modifying")
	fc.Advance(settle.DefaultWarehouseResize)

	out, err := client.ResizeCluster(ctx, &awsredshift.ResizeClusterInput{ClusterIdentifier: id, NumberOfNodes: aws.Int32(6)})
	noErr(t, err)

	if got := aws.ToString(out.Cluster.ClusterStatus); got != "resizing" {
		t.Fatalf("ResizeCluster status = %s, want resizing", got)
	}

	wantStatus("resizing", "Modifying")
	fc.Advance(settle.DefaultWarehouseResize)
	wantStatus("available", "Available")
}
