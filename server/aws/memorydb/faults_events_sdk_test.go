package memorydb_test

import (
	"context"
	"errors"
	"net/http"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	awshttp "github.com/aws/aws-sdk-go-v2/aws/transport/http"
	awsmemorydb "github.com/aws/aws-sdk-go-v2/service/memorydb"
	mdbtypes "github.com/aws/aws-sdk-go-v2/service/memorydb/types"
	"github.com/aws/smithy-go"
)

func TestSDKTypedFaults(t *testing.T) {
	c := newSDKClient(t)
	ctx := context.Background()

	must := func(_ any, err error) {
		t.Helper()

		if err != nil {
			t.Fatal(err)
		}
	}

	must(c.CreateACL(ctx, &awsmemorydb.CreateACLInput{ACLName: aws.String("a1")}))
	must(c.CreateSubnetGroup(ctx, &awsmemorydb.CreateSubnetGroupInput{
		SubnetGroupName: aws.String("s1"), SubnetIds: []string{"subnet-1"},
	}))
	must(c.CreateParameterGroup(ctx, &awsmemorydb.CreateParameterGroupInput{
		ParameterGroupName: aws.String("p1"), Family: aws.String("memorydb_redis7"),
	}))

	mrc, err := c.CreateMultiRegionCluster(ctx, &awsmemorydb.CreateMultiRegionClusterInput{
		MultiRegionClusterNameSuffix: aws.String("m1"), NodeType: aws.String("db.r7g.xlarge"),
	})
	if err != nil {
		t.Fatal(err)
	}

	mrcName := mrc.MultiRegionCluster.MultiRegionClusterName

	must(c.CreateCluster(ctx, &awsmemorydb.CreateClusterInput{
		ClusterName: aws.String("c1"), NodeType: aws.String("db.r7g.xlarge"), ACLName: aws.String("a1"),
		SubnetGroupName: aws.String("s1"), ParameterGroupName: aws.String("p1"), MultiRegionClusterName: mrcName,
	}))

	ghost := aws.String("ghost")

	tests := []struct {
		name, want string
		call       func() error
	}{
		{"CreateACL unknown user", "UserNotFoundFault", func() error {
			_, err := c.CreateACL(ctx, &awsmemorydb.CreateACLInput{ACLName: aws.String("a2"), UserNames: []string{"ghost"}})
			return err
		}},
		{"UpdateACL unknown user", "UserNotFoundFault", func() error {
			_, err := c.UpdateACL(ctx, &awsmemorydb.UpdateACLInput{ACLName: aws.String("a1"), UserNamesToAdd: []string{"ghost"}})
			return err
		}},
		{"UpdateACL unknown ACL", "ACLNotFoundFault", func() error {
			_, err := c.UpdateACL(ctx, &awsmemorydb.UpdateACLInput{ACLName: ghost, UserNamesToAdd: []string{"ghost"}})
			return err
		}},
		{"UpdateCluster unknown ACL", "ACLNotFoundFault", func() error {
			_, err := c.UpdateCluster(ctx, &awsmemorydb.UpdateClusterInput{ClusterName: aws.String("c1"), ACLName: ghost})
			return err
		}},
		{"UpdateCluster unknown parameter group", "ParameterGroupNotFoundFault", func() error {
			_, err := c.UpdateCluster(ctx, &awsmemorydb.UpdateClusterInput{ClusterName: aws.String("c1"), ParameterGroupName: ghost})
			return err
		}},
		{"CreateSnapshot unknown cluster", "ClusterNotFoundFault", func() error {
			_, err := c.CreateSnapshot(ctx, &awsmemorydb.CreateSnapshotInput{ClusterName: ghost, SnapshotName: aws.String("x")})
			return err
		}},
		{"FailoverShard unknown shard", "ShardNotFoundFault", func() error {
			_, err := c.FailoverShard(ctx, &awsmemorydb.FailoverShardInput{ClusterName: aws.String("c1"), ShardName: ghost})
			return err
		}},
		{"DeleteACL in use", "InvalidACLStateFault", func() error {
			_, err := c.DeleteACL(ctx, &awsmemorydb.DeleteACLInput{ACLName: aws.String("a1")})
			return err
		}},
		{"DeleteSubnetGroup in use", "SubnetGroupInUseFault", func() error {
			_, err := c.DeleteSubnetGroup(ctx, &awsmemorydb.DeleteSubnetGroupInput{SubnetGroupName: aws.String("s1")})
			return err
		}},
		{"DeleteParameterGroup in use", "InvalidParameterGroupStateFault", func() error {
			_, err := c.DeleteParameterGroup(ctx, &awsmemorydb.DeleteParameterGroupInput{ParameterGroupName: aws.String("p1")})
			return err
		}},
		{"DeleteMultiRegionCluster with members", "InvalidMultiRegionClusterStateFault", func() error {
			_, err := c.DeleteMultiRegionCluster(ctx, &awsmemorydb.DeleteMultiRegionClusterInput{MultiRegionClusterName: mrcName})
			return err
		}},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var api smithy.APIError
			if err := tc.call(); !errors.As(err, &api) || api.ErrorCode() != tc.want {
				t.Fatalf("got %v, want %s", err, tc.want)
			}
		})
	}
}

func TestSDKDescribeEventsFilters(t *testing.T) {
	c := newSDKClient(t)
	ctx := context.Background()

	for _, n := range []string{"c1", "c2"} {
		if _, err := c.CreateCluster(ctx, &awsmemorydb.CreateClusterInput{
			ClusterName: aws.String(n), NodeType: aws.String("db.t4g.small"), ACLName: aws.String("open-access"),
		}); err != nil {
			t.Fatal(err)
		}
	}

	now := time.Now()

	for _, tc := range []struct {
		name string
		in   awsmemorydb.DescribeEventsInput
		want int
	}{
		{"no filter", awsmemorydb.DescribeEventsInput{}, 2},
		{"source", awsmemorydb.DescribeEventsInput{SourceName: aws.String("c1"), SourceType: mdbtypes.SourceTypeCluster}, 1},
		{"other type", awsmemorydb.DescribeEventsInput{SourceType: mdbtypes.SourceTypeAcl}, 0},
		{"duration", awsmemorydb.DescribeEventsInput{Duration: aws.Int32(5)}, 2},
		{"past interval", awsmemorydb.DescribeEventsInput{
			StartTime: aws.Time(now.Add(-2 * time.Hour)), EndTime: aws.Time(now.Add(-time.Hour)),
		}, 0},
		{"interval around now", awsmemorydb.DescribeEventsInput{
			StartTime: aws.Time(now.Add(-time.Hour)), EndTime: aws.Time(now.Add(time.Hour)),
		}, 2},
	} {
		out, err := c.DescribeEvents(ctx, &tc.in)
		if err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}

		if len(out.Events) != tc.want {
			t.Errorf("%s: %d events, want %d", tc.name, len(out.Events), tc.want)
		}
	}

	var api smithy.APIError

	_, err := c.DescribeEvents(ctx, &awsmemorydb.DescribeEventsInput{SourceType: "bogus"})
	if !errors.As(err, &api) || api.ErrorCode() != "InvalidParameterValueException" {
		t.Errorf("bogus source type: got %v", err)
	}
}

func TestSDKUnknownNodeTypeIsRefused(t *testing.T) {
	c := newSDKClient(t)
	ctx := context.Background()

	if _, err := c.CreateCluster(ctx, &awsmemorydb.CreateClusterInput{
		ClusterName: aws.String("c1"), NodeType: aws.String("db.t4g.small"), ACLName: aws.String("open-access"),
	}); err != nil {
		t.Fatal(err)
	}

	bogus := aws.String("db.bogus.huge")

	for name, call := range map[string]func() error{
		"CreateCluster": func() error {
			_, err := c.CreateCluster(ctx, &awsmemorydb.CreateClusterInput{
				ClusterName: aws.String("c2"), NodeType: bogus, ACLName: aws.String("open-access"),
			})

			return err
		},
		"UpdateCluster": func() error {
			_, err := c.UpdateCluster(ctx, &awsmemorydb.UpdateClusterInput{ClusterName: aws.String("c1"), NodeType: bogus})

			return err
		},
	} {
		t.Run(name, func(t *testing.T) {
			err := call()

			var (
				api  smithy.APIError
				resp *awshttp.ResponseError
			)

			if !errors.As(err, &api) || api.ErrorCode() != "InvalidParameterValueException" {
				t.Errorf("got %v, want InvalidParameterValueException", err)
			}

			if !errors.As(err, &resp) || resp.HTTPStatusCode() != http.StatusBadRequest {
				t.Errorf("got %v, want status 400", err)
			}
		})
	}
}
