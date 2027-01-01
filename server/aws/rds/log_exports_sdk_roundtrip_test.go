package rds_test

import (
	"context"
	"slices"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	awsrds "github.com/aws/aws-sdk-go-v2/service/rds"
	rdstypes "github.com/aws/aws-sdk-go-v2/service/rds/types"
)

// TestSDKRDSLogExportsAndTagCopyRoundTrip checks CopyTagsToSnapshot and the
// CloudWatch log exports are read back after a create and a modify.
func TestSDKRDSLogExportsAndTagCopyRoundTrip(t *testing.T) {
	client := newSDKClient(t)
	ctx := context.Background()

	created, err := client.CreateDBInstance(ctx, &awsrds.CreateDBInstanceInput{
		DBInstanceIdentifier: aws.String("logs"), Engine: aws.String("mysql"),
		DBInstanceClass: aws.String("db.t3.micro"), AllocatedStorage: aws.Int32(20),
		CopyTagsToSnapshot: aws.Bool(true), EnableCloudwatchLogsExports: []string{"error", "general"},
		Tags: []rdstypes.Tag{{Key: aws.String("env"), Value: aws.String("prod")}},
	})
	if err != nil {
		t.Fatalf("CreateDBInstance: %v", err)
	}

	if db := created.DBInstance; !aws.ToBool(db.CopyTagsToSnapshot) ||
		!slices.Equal(db.EnabledCloudwatchLogsExports, []string{"error", "general"}) {
		t.Fatalf("create = %v %v", aws.ToBool(db.CopyTagsToSnapshot), db.EnabledCloudwatchLogsExports)
	}

	snap, err := client.CreateDBSnapshot(ctx, &awsrds.CreateDBSnapshotInput{
		DBInstanceIdentifier: aws.String("logs"), DBSnapshotIdentifier: aws.String("logs-snap"),
	})
	if err != nil || len(snap.DBSnapshot.TagList) != 1 || aws.ToString(snap.DBSnapshot.TagList[0].Value) != "prod" {
		t.Fatalf("CreateDBSnapshot = %+v, %v; want the instance's tag", snap, err)
	}

	if _, err = client.ModifyDBInstance(ctx, &awsrds.ModifyDBInstanceInput{
		DBInstanceIdentifier: aws.String("logs"), CopyTagsToSnapshot: aws.Bool(false),
		CloudwatchLogsExportConfiguration: &rdstypes.CloudwatchLogsExportConfiguration{
			EnableLogTypes: []string{"slowquery"}, DisableLogTypes: []string{"general"},
		},
	}); err != nil {
		t.Fatalf("ModifyDBInstance: %v", err)
	}

	desc, err := client.DescribeDBInstances(ctx, &awsrds.DescribeDBInstancesInput{DBInstanceIdentifier: aws.String("logs")})
	if err != nil {
		t.Fatalf("DescribeDBInstances: %v", err)
	}

	if db := desc.DBInstances[0]; db.CopyTagsToSnapshot == nil || *db.CopyTagsToSnapshot ||
		!slices.Equal(db.EnabledCloudwatchLogsExports, []string{"error", "slowquery"}) {
		t.Fatalf("after modify = %v %v", db.CopyTagsToSnapshot, db.EnabledCloudwatchLogsExports)
	}
}
