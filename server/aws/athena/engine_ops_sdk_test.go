package athena_test

import (
	"context"
	"errors"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	awsathena "github.com/aws/aws-sdk-go-v2/service/athena"
	athenatypes "github.com/aws/aws-sdk-go-v2/service/athena/types"
)

func TestSDKQueryRuntimeStatistics(t *testing.T) {
	c := newAthenaClient(t)
	ctx := context.Background()

	start, err := c.StartQueryExecution(ctx, &awsathena.StartQueryExecutionInput{
		QueryString:         aws.String("SELECT 1"),
		ResultConfiguration: &athenatypes.ResultConfiguration{OutputLocation: aws.String("s3://out/")},
	})
	if err != nil {
		t.Fatalf("StartQueryExecution: %v", err)
	}

	got, err := c.GetQueryRuntimeStatistics(ctx, &awsathena.GetQueryRuntimeStatisticsInput{QueryExecutionId: start.QueryExecutionId})
	if err != nil {
		t.Fatalf("GetQueryRuntimeStatistics: %v", err)
	}

	st := got.QueryRuntimeStatistics
	if st == nil || st.Timeline == nil || st.Rows == nil || st.OutputStage == nil || aws.ToInt64(st.Rows.OutputRows) != 1 {
		t.Fatalf("runtime statistics = %+v", st)
	}

	_, err = c.GetQueryRuntimeStatistics(ctx, &awsathena.GetQueryRuntimeStatisticsInput{QueryExecutionId: aws.String("nope")})

	var invalid *athenatypes.InvalidRequestException
	if !errors.As(err, &invalid) {
		t.Fatalf("unknown id error = %v, want InvalidRequestException", err)
	}
}

func TestSDKListEngineVersionsAndExecutors(t *testing.T) {
	c := newAthenaClient(t)
	ctx := context.Background()

	got, err := c.ListEngineVersions(ctx, &awsathena.ListEngineVersionsInput{})
	if err != nil {
		t.Fatalf("ListEngineVersions: %v", err)
	}

	if len(got.EngineVersions) != 2 || aws.ToString(got.EngineVersions[0].SelectedEngineVersion) != "AUTO" {
		t.Fatalf("engine versions = %+v", got.EngineVersions)
	}

	_, err = c.ListExecutors(ctx, &awsathena.ListExecutorsInput{SessionId: aws.String("s-1")})

	var missing *athenatypes.ResourceNotFoundException
	if !errors.As(err, &missing) {
		t.Fatalf("ListExecutors error = %v, want ResourceNotFoundException", err)
	}
}
