package athena_test

import (
	"context"
	"errors"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	awsathena "github.com/aws/aws-sdk-go-v2/service/athena"
	athenatypes "github.com/aws/aws-sdk-go-v2/service/athena/types"
)

func TestSDKPreparedStatementLifecycle(t *testing.T) {
	ctx := context.Background()
	c := newAthenaClient(t)

	_, err := c.CreateWorkGroup(ctx, &awsathena.CreateWorkGroupInput{Name: aws.String("ps-wg")})
	if err != nil {
		t.Fatalf("CreateWorkGroup: %v", err)
	}

	create := &awsathena.CreatePreparedStatementInput{
		StatementName:  aws.String("my_stmt"),
		WorkGroup:      aws.String("ps-wg"),
		QueryStatement: aws.String("SELECT ? FROM t"),
		Description:    aws.String("first"),
	}
	if _, err = c.CreatePreparedStatement(ctx, create); err != nil {
		t.Fatalf("CreatePreparedStatement: %v", err)
	}

	var invalid *athenatypes.InvalidRequestException
	if _, err = c.CreatePreparedStatement(ctx, create); !errors.As(err, &invalid) {
		t.Fatalf("duplicate create: want InvalidRequestException, got %v", err)
	}

	got, err := c.GetPreparedStatement(ctx, &awsathena.GetPreparedStatementInput{
		StatementName: aws.String("my_stmt"), WorkGroup: aws.String("ps-wg"),
	})
	if err != nil {
		t.Fatalf("GetPreparedStatement: %v", err)
	}

	ps := got.PreparedStatement
	if aws.ToString(ps.QueryStatement) != "SELECT ? FROM t" || aws.ToString(ps.WorkGroupName) != "ps-wg" ||
		aws.ToString(ps.Description) != "first" || ps.LastModifiedTime == nil {
		t.Fatalf("unexpected statement: %+v", ps)
	}

	_, err = c.UpdatePreparedStatement(ctx, &awsathena.UpdatePreparedStatementInput{
		StatementName: aws.String("my_stmt"), WorkGroup: aws.String("ps-wg"),
		QueryStatement: aws.String("SELECT ?, ? FROM t"), Description: aws.String("second"),
	})
	if err != nil {
		t.Fatalf("UpdatePreparedStatement: %v", err)
	}

	list, err := c.ListPreparedStatements(ctx, &awsathena.ListPreparedStatementsInput{WorkGroup: aws.String("ps-wg")})
	if err != nil || len(list.PreparedStatements) != 1 || aws.ToString(list.PreparedStatements[0].StatementName) != "my_stmt" {
		t.Fatalf("ListPreparedStatements: %+v err=%v", list, err)
	}

	batch, err := c.BatchGetPreparedStatement(ctx, &awsathena.BatchGetPreparedStatementInput{
		WorkGroup: aws.String("ps-wg"), PreparedStatementNames: []string{"my_stmt", "missing_one"},
	})
	if err != nil || len(batch.PreparedStatements) != 1 || len(batch.UnprocessedPreparedStatementNames) != 1 ||
		aws.ToString(batch.UnprocessedPreparedStatementNames[0].StatementName) != "missing_one" {
		t.Fatalf("BatchGetPreparedStatement: %+v err=%v", batch, err)
	}

	if _, err = c.DeletePreparedStatement(ctx, &awsathena.DeletePreparedStatementInput{
		StatementName: aws.String("my_stmt"), WorkGroup: aws.String("ps-wg"),
	}); err != nil {
		t.Fatalf("DeletePreparedStatement: %v", err)
	}

	var notFound *athenatypes.ResourceNotFoundException
	_, err = c.GetPreparedStatement(ctx, &awsathena.GetPreparedStatementInput{
		StatementName: aws.String("my_stmt"), WorkGroup: aws.String("ps-wg"),
	})
	if !errors.As(err, &notFound) {
		t.Fatalf("get after delete: want ResourceNotFoundException, got %v", err)
	}
}

func TestSDKBatchGetAndUpdateNamedQuery(t *testing.T) {
	ctx := context.Background()
	c := newAthenaClient(t)

	nq, err := c.CreateNamedQuery(ctx, &awsathena.CreateNamedQueryInput{
		Name: aws.String("q1"), Database: aws.String("db"), QueryString: aws.String("SELECT 1"),
	})
	if err != nil {
		t.Fatalf("CreateNamedQuery: %v", err)
	}

	if _, err = c.UpdateNamedQuery(ctx, &awsathena.UpdateNamedQueryInput{
		NamedQueryId: nq.NamedQueryId, Name: aws.String("q1b"), Description: aws.String("d"), QueryString: aws.String("SELECT 2"),
	}); err != nil {
		t.Fatalf("UpdateNamedQuery: %v", err)
	}

	out, err := c.BatchGetNamedQuery(ctx, &awsathena.BatchGetNamedQueryInput{
		NamedQueryIds: []string{aws.ToString(nq.NamedQueryId), "nope"},
	})
	if err != nil || len(out.NamedQueries) != 1 || aws.ToString(out.NamedQueries[0].Name) != "q1b" ||
		aws.ToString(out.NamedQueries[0].QueryString) != "SELECT 2" ||
		len(out.UnprocessedNamedQueryIds) != 1 || aws.ToString(out.UnprocessedNamedQueryIds[0].NamedQueryId) != "nope" {
		t.Fatalf("BatchGetNamedQuery: %+v err=%v", out, err)
	}
}

func TestSDKBatchGetQueryExecutionAndResults(t *testing.T) {
	ctx := context.Background()
	c := newAthenaClient(t)

	start, err := c.StartQueryExecution(ctx, &awsathena.StartQueryExecutionInput{
		QueryString:         aws.String("SELECT 1 AS one, 'a' AS letter"),
		ResultConfiguration: &athenatypes.ResultConfiguration{OutputLocation: aws.String("s3://r/")},
	})
	if err != nil {
		t.Fatalf("StartQueryExecution: %v", err)
	}

	batch, err := c.BatchGetQueryExecution(ctx, &awsathena.BatchGetQueryExecutionInput{
		QueryExecutionIds: []string{aws.ToString(start.QueryExecutionId), "nope"},
	})
	if err != nil || len(batch.QueryExecutions) != 1 || len(batch.UnprocessedQueryExecutionIds) != 1 {
		t.Fatalf("BatchGetQueryExecution: %+v err=%v", batch, err)
	}

	res, err := c.GetQueryResults(ctx, &awsathena.GetQueryResultsInput{QueryExecutionId: start.QueryExecutionId})
	if err != nil {
		t.Fatalf("GetQueryResults: %v", err)
	}

	cols := res.ResultSet.ResultSetMetadata.ColumnInfo
	if len(cols) != 2 || aws.ToString(cols[0].Name) != "one" || aws.ToString(cols[0].Type) != "integer" ||
		aws.ToString(cols[1].Type) != "varchar" {
		t.Fatalf("unexpected columns: %+v", cols)
	}

	rows := res.ResultSet.Rows
	if len(rows) != 2 || aws.ToString(rows[1].Data[0].VarCharValue) != "1" || aws.ToString(rows[1].Data[1].VarCharValue) != "a" {
		t.Fatalf("unexpected rows: %+v", rows)
	}
}

func TestSDKListTagsForMissingWorkGroup(t *testing.T) {
	c := newAthenaClient(t)

	_, err := c.ListTagsForResource(context.Background(), &awsathena.ListTagsForResourceInput{
		ResourceARN: aws.String("arn:aws:athena:us-east-1:000000000000:workgroup/ghost"),
	})

	var invalid *athenatypes.InvalidRequestException
	if !errors.As(err, &invalid) {
		t.Fatalf("want InvalidRequestException, got %v", err)
	}
}
