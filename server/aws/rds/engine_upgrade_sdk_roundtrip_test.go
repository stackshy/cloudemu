package rds_test

import (
	"context"
	"errors"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	awsrds "github.com/aws/aws-sdk-go-v2/service/rds"
	rdstypes "github.com/aws/aws-sdk-go-v2/service/rds/types"
	"github.com/aws/smithy-go"
)

func wantAPICode(t *testing.T, err error, code string) {
	t.Helper()

	var ae smithy.APIError
	if !errors.As(err, &ae) || ae.ErrorCode() != code {
		t.Fatalf("want error code %s, got %v", code, err)
	}
}

func TestSDKRDSMajorVersionUpgradeRules(t *testing.T) {
	client := newSDKClient(t)
	ctx := context.Background()

	if _, err := client.CreateDBInstance(ctx, &awsrds.CreateDBInstanceInput{
		DBInstanceIdentifier: aws.String("pg"), Engine: aws.String("postgres"), EngineVersion: aws.String("15.4"),
		DBInstanceClass: aws.String("db.t3.micro"), MasterUsername: aws.String("admin"),
		MasterUserPassword: aws.String("password123"), AllocatedStorage: aws.Int32(20),
	}); err != nil {
		t.Fatalf("CreateDBInstance: %v", err)
	}

	_, err := client.ModifyDBInstance(ctx, &awsrds.ModifyDBInstanceInput{
		DBInstanceIdentifier: aws.String("pg"), EngineVersion: aws.String("16.2"), ApplyImmediately: aws.Bool(true),
	})
	wantAPICode(t, err, "InvalidParameterCombination")

	out, err := client.ModifyDBInstance(ctx, &awsrds.ModifyDBInstanceInput{
		DBInstanceIdentifier: aws.String("pg"), EngineVersion: aws.String("16.2"),
		ApplyImmediately: aws.Bool(true), AllowMajorVersionUpgrade: aws.Bool(true),
	})
	if err != nil || aws.ToString(out.DBInstance.EngineVersion) != "16.2" {
		t.Fatalf("major upgrade with flag: %v", err)
	}

	_, err = client.ModifyDBInstance(ctx, &awsrds.ModifyDBInstanceInput{
		DBInstanceIdentifier: aws.String("pg"), EngineVersion: aws.String("15.4"), ApplyImmediately: aws.Bool(true),
	})
	wantAPICode(t, err, "InvalidParameterCombination")
}

func TestSDKRDSClusterVersionPropagatesToMembers(t *testing.T) {
	client := newSDKClient(t)
	ctx := context.Background()

	if _, err := client.CreateDBCluster(ctx, &awsrds.CreateDBClusterInput{
		DBClusterIdentifier: aws.String("cl"), Engine: aws.String("aurora-postgresql"), EngineVersion: aws.String("15.4"),
		MasterUsername: aws.String("admin"), MasterUserPassword: aws.String("password123"),
	}); err != nil {
		t.Fatalf("CreateDBCluster: %v", err)
	}

	if _, err := client.CreateDBInstance(ctx, &awsrds.CreateDBInstanceInput{
		DBInstanceIdentifier: aws.String("cl-1"), DBClusterIdentifier: aws.String("cl"),
		Engine: aws.String("aurora-postgresql"), DBInstanceClass: aws.String("db.r5.large"),
	}); err != nil {
		t.Fatalf("CreateDBInstance: %v", err)
	}

	_, err := client.ModifyDBCluster(ctx, &awsrds.ModifyDBClusterInput{
		DBClusterIdentifier: aws.String("cl"), EngineVersion: aws.String("16.1"),
	})
	wantAPICode(t, err, "InvalidParameterCombination")

	_, err = client.ModifyDBInstance(ctx, &awsrds.ModifyDBInstanceInput{
		DBInstanceIdentifier: aws.String("cl-1"), EngineVersion: aws.String("16.1"), ApplyImmediately: aws.Bool(true),
	})
	wantAPICode(t, err, "InvalidParameterCombination")

	if _, err = client.ModifyDBCluster(ctx, &awsrds.ModifyDBClusterInput{
		DBClusterIdentifier: aws.String("cl"), EngineVersion: aws.String("16.1"),
		AllowMajorVersionUpgrade: aws.Bool(true), ApplyImmediately: aws.Bool(true),
	}); err != nil {
		t.Fatalf("ModifyDBCluster: %v", err)
	}

	d, err := client.DescribeDBInstances(ctx, &awsrds.DescribeDBInstancesInput{DBInstanceIdentifier: aws.String("cl-1")})
	if err != nil || aws.ToString(d.DBInstances[0].EngineVersion) != "16.1" {
		t.Fatalf("member version not propagated: %v", err)
	}
}

func TestSDKRDSEventSubscriptionErrorCodesAndTags(t *testing.T) {
	client := newSDKClient(t)
	ctx := context.Background()

	_, err := client.ListTagsForResource(ctx, &awsrds.ListTagsForResourceInput{
		ResourceName: aws.String("arn:aws:rds:us-east-1:123456789012:es:ghost"),
	})

	wantAPICode(t, err, "SubscriptionNotFound")

	sub, err := client.CreateEventSubscription(ctx, &awsrds.CreateEventSubscriptionInput{
		SubscriptionName: aws.String("es1"), SnsTopicArn: aws.String("arn:aws:sns:us-east-1:123456789012:t"),
	})
	if err != nil {
		t.Fatalf("CreateEventSubscription: %v", err)
	}

	if _, err = client.ListTagsForResource(ctx, &awsrds.ListTagsForResourceInput{
		ResourceName: sub.EventSubscription.EventSubscriptionArn,
	}); err != nil {
		t.Fatalf("ListTagsForResource existing es: %v", err)
	}

	_, err = client.CreateEventSubscription(ctx, &awsrds.CreateEventSubscriptionInput{
		SubscriptionName: aws.String("es1"), SnsTopicArn: aws.String("arn:aws:sns:us-east-1:123456789012:t"),
	})

	var dup *rdstypes.SubscriptionAlreadyExistFault
	if !errors.As(err, &dup) {
		t.Fatalf("want SubscriptionAlreadyExistFault, got %v", err)
	}
}
