package rds_test

import (
	"context"
	"net/http/httptest"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	awsrds "github.com/aws/aws-sdk-go-v2/service/rds"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/enginetest"
	"github.com/stackshy/cloudemu/v2/internal/sdkconfig"
	awsserver "github.com/stackshy/cloudemu/v2/server/aws"
)

// TestSDKDescribeWhileEngineRuns describes the instances while the engine
// still drops the database of one that is being deleted.
func TestSDKDescribeWhileEngineRuns(t *testing.T) {
	ctx := context.Background()
	rec := &enginetest.Recorder{}
	cloud := cloudemu.NewAWS(config.WithDatabaseEngine(rec.Database()))

	ts := httptest.NewServer(awsserver.New(awsserver.Drivers{RDS: cloud.RDS}))
	t.Cleanup(ts.Close)

	client := awsrds.New(awsrds.Options{
		Region: "us-east-1", BaseEndpoint: aws.String(ts.URL),
		Credentials: sdkconfig.AWS("", "", "test", "test", "").Credentials,
	})

	if _, err := client.CreateDBInstance(ctx, &awsrds.CreateDBInstanceInput{
		DBInstanceIdentifier: aws.String("db"), DBInstanceClass: aws.String("db.t3.micro"), Engine: aws.String("postgres"),
		AllocatedStorage: aws.Int32(20), MasterUsername: aws.String("dbadmin"), MasterUserPassword: aws.String("secret-pass"),
	}); err != nil {
		t.Fatalf("CreateDBInstance: %v", err)
	}

	rec.During(t, "database.Deprovision", func() error {
		_, err := client.DeleteDBInstance(ctx, &awsrds.DeleteDBInstanceInput{
			DBInstanceIdentifier: aws.String("db"), SkipFinalSnapshot: aws.Bool(true),
		})

		return err
	}, func() error {
		_, err := client.DescribeDBInstances(ctx, &awsrds.DescribeDBInstancesInput{})

		return err
	})
}
