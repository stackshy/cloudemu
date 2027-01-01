package rds_test

import (
	"context"
	"errors"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	awsrds "github.com/aws/aws-sdk-go-v2/service/rds"
	smithy "github.com/aws/smithy-go"
)

// TestSDKRDSCreateInstanceInvalidEngine: CreateDBInstance with an engine outside
// the accepted enum is rejected with InvalidParameterValue, matching real RDS,
// so a typo'd engine fails against cloudemu as it would in production.
func TestSDKRDSCreateInstanceInvalidEngine(t *testing.T) {
	client := newSDKClient(t)
	ctx := context.Background()

	_, err := client.CreateDBInstance(ctx, &awsrds.CreateDBInstanceInput{
		DBInstanceIdentifier: aws.String("bad-engine"),
		Engine:               aws.String("not-a-real-engine"),
		DBInstanceClass:      aws.String("db.t3.micro"),
		MasterUsername:       aws.String("admin"),
		MasterUserPassword:   aws.String("supersecret"),
		AllocatedStorage:     aws.Int32(20),
	})
	if err == nil {
		t.Fatal("CreateDBInstance with an invalid engine should fail")
	}

	var apiErr smithy.APIError
	if !errors.As(err, &apiErr) {
		t.Fatalf("error is not a smithy APIError: %v", err)
	}

	if apiErr.ErrorCode() != "InvalidParameterValue" {
		t.Fatalf("ErrorCode = %q, want InvalidParameterValue", apiErr.ErrorCode())
	}
}

// TestSDKRDSCreateInstanceInvalidClass: CreateDBInstance with an unknown
// DBInstanceClass is rejected with InvalidParameterValue.
func TestSDKRDSCreateInstanceInvalidClass(t *testing.T) {
	client := newSDKClient(t)
	ctx := context.Background()

	_, err := client.CreateDBInstance(ctx, &awsrds.CreateDBInstanceInput{
		DBInstanceIdentifier: aws.String("bad-class"),
		Engine:               aws.String("mysql"),
		DBInstanceClass:      aws.String("db.bogus.xlarge"),
		MasterUsername:       aws.String("admin"),
		MasterUserPassword:   aws.String("supersecret"),
		AllocatedStorage:     aws.Int32(20),
	})
	if err == nil {
		t.Fatal("CreateDBInstance with an invalid instance class should fail")
	}

	var apiErr smithy.APIError
	if !errors.As(err, &apiErr) {
		t.Fatalf("error is not a smithy APIError: %v", err)
	}

	if apiErr.ErrorCode() != "InvalidParameterValue" {
		t.Fatalf("ErrorCode = %q, want InvalidParameterValue", apiErr.ErrorCode())
	}
}

// TestSDKRDSModifyInstanceInvalidClass: ModifyDBInstance with an unknown
// DBInstanceClass is rejected with InvalidParameterValue, parity with the
// Create-side validation.
func TestSDKRDSModifyInstanceInvalidClass(t *testing.T) {
	client := newSDKClient(t)
	ctx := context.Background()

	if _, err := client.CreateDBInstance(ctx, &awsrds.CreateDBInstanceInput{
		DBInstanceIdentifier: aws.String("mod-bad-class"),
		Engine:               aws.String("mysql"),
		DBInstanceClass:      aws.String("db.t3.micro"),
		MasterUsername:       aws.String("admin"),
		MasterUserPassword:   aws.String("supersecret"),
		AllocatedStorage:     aws.Int32(20),
	}); err != nil {
		t.Fatalf("CreateDBInstance should succeed: %v", err)
	}

	_, err := client.ModifyDBInstance(ctx, &awsrds.ModifyDBInstanceInput{
		DBInstanceIdentifier: aws.String("mod-bad-class"),
		DBInstanceClass:      aws.String("db.bogus.xlarge"),
	})
	if err == nil {
		t.Fatal("ModifyDBInstance with an invalid instance class should fail")
	}

	var apiErr smithy.APIError
	if !errors.As(err, &apiErr) {
		t.Fatalf("error is not a smithy APIError: %v", err)
	}

	if apiErr.ErrorCode() != "InvalidParameterValue" {
		t.Fatalf("ErrorCode = %q, want InvalidParameterValue", apiErr.ErrorCode())
	}
}

// TestSDKRDSModifyInstanceValidClass: ModifyDBInstance to a valid
// DBInstanceClass succeeds and is reported back, guarding against an
// over-strict validator on the modify path.
func TestSDKRDSModifyInstanceValidClass(t *testing.T) {
	client := newSDKClient(t)
	ctx := context.Background()

	if _, err := client.CreateDBInstance(ctx, &awsrds.CreateDBInstanceInput{
		DBInstanceIdentifier: aws.String("mod-good-class"),
		Engine:               aws.String("mysql"),
		DBInstanceClass:      aws.String("db.t3.micro"),
		MasterUsername:       aws.String("admin"),
		MasterUserPassword:   aws.String("supersecret"),
		AllocatedStorage:     aws.Int32(20),
	}); err != nil {
		t.Fatalf("CreateDBInstance should succeed: %v", err)
	}

	out, err := client.ModifyDBInstance(ctx, &awsrds.ModifyDBInstanceInput{
		DBInstanceIdentifier: aws.String("mod-good-class"),
		DBInstanceClass:      aws.String("db.r5.large"),
		ApplyImmediately:     aws.Bool(true),
	})
	if err != nil {
		t.Fatalf("ModifyDBInstance with a valid instance class should succeed: %v", err)
	}

	if aws.ToString(out.DBInstance.DBInstanceClass) != "db.r5.large" {
		t.Fatalf("DBInstanceClass = %q, want db.r5.large", aws.ToString(out.DBInstance.DBInstanceClass))
	}
}

// TestSDKRDSCreateInstanceValidEngineAndClass: a valid engine + class still
// succeeds, guarding against an over-strict validator.
func TestSDKRDSCreateInstanceValidEngineAndClass(t *testing.T) {
	client := newSDKClient(t)
	ctx := context.Background()

	_, err := client.CreateDBInstance(ctx, &awsrds.CreateDBInstanceInput{
		DBInstanceIdentifier: aws.String("good-db"),
		Engine:               aws.String("postgres"),
		DBInstanceClass:      aws.String("db.r5.large"),
		MasterUsername:       aws.String("admin"),
		MasterUserPassword:   aws.String("supersecret"),
		AllocatedStorage:     aws.Int32(20),
	})
	if err != nil {
		t.Fatalf("CreateDBInstance with a valid engine/class should succeed: %v", err)
	}
}

// TestSDKRDSCreateInstanceRefusedValues: an identifier, a master password and a
// storage size outside the documented limits are each InvalidParameterValue.
func TestSDKRDSCreateInstanceRefusedValues(t *testing.T) {
	client := newSDKClient(t)

	tests := []struct {
		name, id, password string
		storage            int32
	}{
		{name: "identifier", id: "Bad_Name--", password: "password123", storage: 20},
		{name: "password", id: "short-pw", password: "p", storage: 20},
		{name: "storage", id: "small-disk", password: "password123", storage: 5},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, err := client.CreateDBInstance(context.Background(), &awsrds.CreateDBInstanceInput{
				DBInstanceIdentifier: aws.String(tc.id),
				Engine:               aws.String("mysql"),
				DBInstanceClass:      aws.String("db.t3.micro"),
				MasterUsername:       aws.String("admin"),
				MasterUserPassword:   aws.String(tc.password),
				AllocatedStorage:     aws.Int32(tc.storage),
			})

			var apiErr smithy.APIError
			if !errors.As(err, &apiErr) || apiErr.ErrorCode() != "InvalidParameterValue" {
				t.Fatalf("CreateDBInstance = %v, want InvalidParameterValue", err)
			}
		})
	}
}
