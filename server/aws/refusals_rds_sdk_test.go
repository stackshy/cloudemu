package aws_test

import (
	"context"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/rds"
	rdstypes "github.com/aws/aws-sdk-go-v2/service/rds/types"
	"github.com/aws/aws-sdk-go-v2/service/redshift"
)

func TestRDSRefusals(t *testing.T) {
	type call = func(ctx context.Context, c *rds.Client) (any, error)

	row := func(name string, do call) refusal {
		return refusal{name, func(ctx context.Context, cfg aws.Config) error {
			_, err := do(ctx, rds.NewFromConfig(cfg))

			return err
		}}
	}
	instance := func(id string, protected bool) *rds.CreateDBInstanceInput {
		return &rds.CreateDBInstanceInput{
			DBInstanceIdentifier: aws.String(id), DBInstanceClass: aws.String("db.t3.micro"), Engine: aws.String("mysql"),
			MasterUsername: aws.String("admin"), MasterUserPassword: aws.String("password1"), AllocatedStorage: aws.Int32(20),
			DeletionProtection: aws.Bool(protected),
		}
	}
	cluster := func(id string, protected bool) *rds.CreateDBClusterInput {
		return &rds.CreateDBClusterInput{
			DBClusterIdentifier: aws.String(id), Engine: aws.String("aurora-mysql"), MasterUsername: aws.String("admin"),
			MasterUserPassword: aws.String("password1"), DeletionProtection: aws.Bool(protected),
		}
	}
	none := aws.String("none")

	checkRefusals(t, "rds", []refusal{
		row("instance delete", func(ctx context.Context, c *rds.Client) (any, error) {
			return c.DeleteDBInstance(ctx, &rds.DeleteDBInstanceInput{DBInstanceIdentifier: none})
		}),
		row("instance delete protected", func(ctx context.Context, c *rds.Client) (any, error) {
			if _, err := c.CreateDBInstance(ctx, instance("kept", true)); err != nil {
				return nil, nil
			}

			return c.DeleteDBInstance(ctx, &rds.DeleteDBInstanceInput{DBInstanceIdentifier: aws.String("kept"), SkipFinalSnapshot: aws.Bool(true)})
		}),
		row("instance delete without snapshot", func(ctx context.Context, c *rds.Client) (any, error) {
			if _, err := c.CreateDBInstance(ctx, instance("db", false)); err != nil {
				return nil, nil
			}

			return c.DeleteDBInstance(ctx, &rds.DeleteDBInstanceInput{DBInstanceIdentifier: aws.String("db")})
		}),
		row("instance start", func(ctx context.Context, c *rds.Client) (any, error) {
			return c.StartDBInstance(ctx, &rds.StartDBInstanceInput{DBInstanceIdentifier: none})
		}),
		row("instance stop", func(ctx context.Context, c *rds.Client) (any, error) {
			return c.StopDBInstance(ctx, &rds.StopDBInstanceInput{DBInstanceIdentifier: none})
		}),
		row("instance reboot", func(ctx context.Context, c *rds.Client) (any, error) {
			return c.RebootDBInstance(ctx, &rds.RebootDBInstanceInput{DBInstanceIdentifier: none})
		}),
		row("instance filter", func(ctx context.Context, c *rds.Client) (any, error) {
			return c.DescribeDBInstances(ctx, &rds.DescribeDBInstancesInput{
				Filters: []rdstypes.Filter{{Name: aws.String("color"), Values: []string{"red"}}},
			})
		}),
		row("cluster delete", func(ctx context.Context, c *rds.Client) (any, error) {
			return c.DeleteDBCluster(ctx, &rds.DeleteDBClusterInput{DBClusterIdentifier: none})
		}),
		row("cluster delete protected", func(ctx context.Context, c *rds.Client) (any, error) {
			if _, err := c.CreateDBCluster(ctx, cluster("kept", true)); err != nil {
				return nil, nil
			}

			return c.DeleteDBCluster(ctx, &rds.DeleteDBClusterInput{DBClusterIdentifier: aws.String("kept"), SkipFinalSnapshot: aws.Bool(true)})
		}),
		row("cluster delete without snapshot", func(ctx context.Context, c *rds.Client) (any, error) {
			if _, err := c.CreateDBCluster(ctx, cluster("cl", false)); err != nil {
				return nil, nil
			}

			return c.DeleteDBCluster(ctx, &rds.DeleteDBClusterInput{DBClusterIdentifier: aws.String("cl")})
		}),
		row("cluster start", func(ctx context.Context, c *rds.Client) (any, error) {
			return c.StartDBCluster(ctx, &rds.StartDBClusterInput{DBClusterIdentifier: none})
		}),
		row("cluster stop", func(ctx context.Context, c *rds.Client) (any, error) {
			return c.StopDBCluster(ctx, &rds.StopDBClusterInput{DBClusterIdentifier: none})
		}),
		row("snapshot describe", func(ctx context.Context, c *rds.Client) (any, error) {
			return c.DescribeDBSnapshots(ctx, &rds.DescribeDBSnapshotsInput{DBSnapshotIdentifier: none})
		}),
		row("snapshot delete", func(ctx context.Context, c *rds.Client) (any, error) {
			return c.DeleteDBSnapshot(ctx, &rds.DeleteDBSnapshotInput{DBSnapshotIdentifier: none})
		}),
		row("cluster snapshot delete", func(ctx context.Context, c *rds.Client) (any, error) {
			return c.DeleteDBClusterSnapshot(ctx, &rds.DeleteDBClusterSnapshotInput{DBClusterSnapshotIdentifier: none})
		}),
	})
}

func TestRedshiftRefusals(t *testing.T) {
	row := func(name string, do func(ctx context.Context, c *redshift.Client) (any, error)) refusal {
		return refusal{name, func(ctx context.Context, cfg aws.Config) error {
			_, err := do(ctx, redshift.NewFromConfig(cfg))

			return err
		}}
	}
	none := aws.String("none")

	checkRefusals(t, "redshift", []refusal{
		row("cluster delete", func(ctx context.Context, c *redshift.Client) (any, error) {
			return c.DeleteCluster(ctx, &redshift.DeleteClusterInput{ClusterIdentifier: none})
		}),
		row("cluster delete without snapshot", func(ctx context.Context, c *redshift.Client) (any, error) {
			_, err := c.CreateCluster(ctx, &redshift.CreateClusterInput{
				ClusterIdentifier: aws.String("wh"), NodeType: aws.String("ra3.xlplus"), MasterUsername: aws.String("admin"),
				MasterUserPassword: aws.String("Password1"), NumberOfNodes: aws.Int32(2),
			})
			if err != nil {
				return nil, nil
			}

			return c.DeleteCluster(ctx, &redshift.DeleteClusterInput{ClusterIdentifier: aws.String("wh")})
		}),
		row("cluster reboot", func(ctx context.Context, c *redshift.Client) (any, error) {
			return c.RebootCluster(ctx, &redshift.RebootClusterInput{ClusterIdentifier: none})
		}),
		row("logging status", func(ctx context.Context, c *redshift.Client) (any, error) {
			return c.DescribeLoggingStatus(ctx, &redshift.DescribeLoggingStatusInput{ClusterIdentifier: none})
		}),
		row("snapshot delete", func(ctx context.Context, c *redshift.Client) (any, error) {
			return c.DeleteClusterSnapshot(ctx, &redshift.DeleteClusterSnapshotInput{SnapshotIdentifier: none})
		}),
	})
}
