package rds_test

import (
	"context"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	awsrds "github.com/aws/aws-sdk-go-v2/service/rds"
	rdstypes "github.com/aws/aws-sdk-go-v2/service/rds/types"
)

func TestSDKRDSDefaultParameterGroupsListed(t *testing.T) {
	client := newSDKClient(t)
	ctx := context.Background()

	if _, err := client.CreateDBInstance(ctx, &awsrds.CreateDBInstanceInput{
		DBInstanceIdentifier: aws.String("pg"), Engine: aws.String("postgres"), EngineVersion: aws.String("15.4"),
		DBInstanceClass: aws.String("db.t3.micro"), MasterUsername: aws.String("admin"),
		MasterUserPassword: aws.String("password123"), AllocatedStorage: aws.Int32(20),
	}); err != nil {
		t.Fatalf("CreateDBInstance: %v", err)
	}

	all, err := client.DescribeDBParameterGroups(ctx, &awsrds.DescribeDBParameterGroupsInput{})
	if err != nil {
		t.Fatalf("DescribeDBParameterGroups: %v", err)
	}

	if len(all.DBParameterGroups) != 1 ||
		aws.ToString(all.DBParameterGroups[0].DBParameterGroupName) != "default.postgres15" ||
		aws.ToString(all.DBParameterGroups[0].DBParameterGroupFamily) != "postgres15" {
		t.Fatalf("DescribeDBParameterGroups = %+v, want default.postgres15", all.DBParameterGroups)
	}

	if _, err := client.DescribeDBParameterGroups(ctx, &awsrds.DescribeDBParameterGroupsInput{
		DBParameterGroupName: aws.String("default.postgres15"),
	}); err != nil {
		t.Fatalf("DescribeDBParameterGroups by name: %v", err)
	}

	_, err = client.ModifyDBParameterGroup(ctx, &awsrds.ModifyDBParameterGroupInput{
		DBParameterGroupName: aws.String("default.postgres15"),
		Parameters: []rdstypes.Parameter{{
			ParameterName: aws.String("work_mem"), ParameterValue: aws.String("8192"),
			ApplyMethod: rdstypes.ApplyMethodImmediate,
		}},
	})
	wantAPICode(t, err, "InvalidParameterValue")
}

func TestSDKRDSParameterGroupFamilyMismatch(t *testing.T) {
	client := newSDKClient(t)
	ctx := context.Background()

	if _, err := client.CreateDBParameterGroup(ctx, &awsrds.CreateDBParameterGroupInput{
		DBParameterGroupName: aws.String("my-mysql"), DBParameterGroupFamily: aws.String("mysql8.0"),
		Description: aws.String("mysql"),
	}); err != nil {
		t.Fatalf("CreateDBParameterGroup: %v", err)
	}

	_, err := client.CreateDBInstance(ctx, &awsrds.CreateDBInstanceInput{
		DBInstanceIdentifier: aws.String("pg"), Engine: aws.String("postgres"), EngineVersion: aws.String("15.4"),
		DBInstanceClass: aws.String("db.t3.micro"), MasterUsername: aws.String("admin"),
		MasterUserPassword: aws.String("password123"), AllocatedStorage: aws.Int32(20),
		DBParameterGroupName: aws.String("my-mysql"),
	})
	wantAPICode(t, err, "InvalidParameterCombination")

	out, err := client.CreateDBInstance(ctx, &awsrds.CreateDBInstanceInput{
		DBInstanceIdentifier: aws.String("ora"), Engine: aws.String("oracle-ee"),
		EngineVersion: aws.String("19.0.0.0.ru-2024-01.rur-2024-01.r1"), DBInstanceClass: aws.String("db.t3.micro"),
		MasterUsername: aws.String("admin"), MasterUserPassword: aws.String("password123"), AllocatedStorage: aws.Int32(20),
	})
	if err != nil {
		t.Fatalf("CreateDBInstance oracle-ee: %v", err)
	}

	if got := aws.ToString(out.DBInstance.DBParameterGroups[0].DBParameterGroupName); got != "default.oracle-ee-19" {
		t.Fatalf("oracle-ee default group = %q, want default.oracle-ee-19", got)
	}
}
