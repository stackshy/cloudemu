package cloudtrail_test

import (
	"context"
	"errors"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	awsct "github.com/aws/aws-sdk-go-v2/service/cloudtrail"
	"github.com/aws/smithy-go"
)

func apiCode(err error) string {
	var ae smithy.APIError
	if errors.As(err, &ae) {
		return ae.ErrorCode()
	}

	return ""
}

func TestSDKCreateTrailMissingBucket(t *testing.T) {
	c := newCTClient(t)

	_, err := c.CreateTrail(context.Background(), &awsct.CreateTrailInput{
		Name: aws.String("trail-one"), S3BucketName: aws.String("no-such-bucket"),
	})
	if got := apiCode(err); got != "S3BucketDoesNotExistException" {
		t.Fatalf("want S3BucketDoesNotExistException, got %q (%v)", got, err)
	}
}

func TestSDKStartQueryUnknownEventDataStore(t *testing.T) {
	ctx := context.Background()
	c := newCTClient(t)

	_, err := c.StartQuery(ctx, &awsct.StartQueryInput{
		QueryStatement: aws.String("SELECT eventID FROM 11111111-2222-3333-4444-555555555555"),
	})
	if got := apiCode(err); got != "EventDataStoreNotFoundException" {
		t.Fatalf("want EventDataStoreNotFoundException, got %q (%v)", got, err)
	}

	eds, err := c.CreateEventDataStore(ctx, &awsct.CreateEventDataStoreInput{Name: aws.String("lake")})
	if err != nil {
		t.Fatalf("CreateEventDataStore: %v", err)
	}

	if _, err := c.StartQuery(ctx, &awsct.StartQueryInput{
		QueryStatement: aws.String("SELECT eventID FROM " + aws.ToString(eds.EventDataStoreArn)),
	}); err != nil {
		t.Fatalf("StartQuery on existing store: %v", err)
	}
}

func TestSDKStartLoggingNoDeliveryTime(t *testing.T) {
	ctx := context.Background()
	c := newCTClient(t)

	if _, err := c.CreateTrail(ctx, &awsct.CreateTrailInput{Name: aws.String("trail-dt"), S3BucketName: aws.String("b")}); err != nil {
		t.Fatalf("CreateTrail: %v", err)
	}

	if _, err := c.StartLogging(ctx, &awsct.StartLoggingInput{Name: aws.String("trail-dt")}); err != nil {
		t.Fatalf("StartLogging: %v", err)
	}

	st, err := c.GetTrailStatus(ctx, &awsct.GetTrailStatusInput{Name: aws.String("trail-dt")})
	if err != nil {
		t.Fatalf("GetTrailStatus: %v", err)
	}

	if st.LatestDeliveryTime != nil {
		t.Fatalf("LatestDeliveryTime set before any delivery: %v", st.LatestDeliveryTime)
	}
}
