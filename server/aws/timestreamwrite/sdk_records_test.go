package timestreamwrite_test

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	awsts "github.com/aws/aws-sdk-go-v2/service/timestreamwrite"
	tstypes "github.com/aws/aws-sdk-go-v2/service/timestreamwrite/types"
	"github.com/aws/smithy-go"
)

func setupTSTable(t *testing.T, c *awsts.Client) {
	t.Helper()

	ctx := context.Background()

	if _, err := c.CreateDatabase(ctx, &awsts.CreateDatabaseInput{DatabaseName: aws.String("tsdb")}); err != nil {
		t.Fatalf("CreateDatabase: %v", err)
	}

	if _, err := c.CreateTable(ctx, &awsts.CreateTableInput{DatabaseName: aws.String("tsdb"), TableName: aws.String("tbl")}); err != nil {
		t.Fatalf("CreateTable: %v", err)
	}
}

func nowMS(d time.Duration) *string {
	return aws.String(strconv.FormatInt(time.Now().Add(d).UnixMilli(), 10))
}

func TestSDKWriteRecords(t *testing.T) {
	ctx := context.Background()
	c := newClient(t)
	setupTSTable(t, c)

	out, err := c.WriteRecords(ctx, &awsts.WriteRecordsInput{
		DatabaseName: aws.String("tsdb"), TableName: aws.String("tbl"),
		CommonAttributes: &tstypes.Record{
			Dimensions: []tstypes.Dimension{{Name: aws.String("region"), Value: aws.String("eu")}},
			Time:       nowMS(0), TimeUnit: tstypes.TimeUnitMilliseconds,
		},
		Records: []tstypes.Record{
			{MeasureName: aws.String("cpu"), MeasureValue: aws.String("0.5"), MeasureValueType: tstypes.MeasureValueTypeDouble},
			{
				MeasureName: aws.String("env"), MeasureValueType: tstypes.MeasureValueTypeMulti,
				MeasureValues: []tstypes.MeasureValue{
					{Name: aws.String("temp"), Type: tstypes.MeasureValueTypeDouble, Value: aws.String("20.5")},
					{Name: aws.String("ok"), Type: tstypes.MeasureValueTypeBoolean, Value: aws.String("true")},
				},
			},
		},
	})
	if err != nil {
		t.Fatalf("WriteRecords: %v", err)
	}

	if out.RecordsIngested.Total != 2 || out.RecordsIngested.MemoryStore != 2 || out.RecordsIngested.MagneticStore != 0 {
		t.Fatalf("RecordsIngested = %+v, want total 2 memory 2", out.RecordsIngested)
	}
}

func TestSDKWriteRecordsRejectedRecordsException(t *testing.T) {
	ctx := context.Background()
	c := newClient(t)
	setupTSTable(t, c)

	ts := nowMS(0)
	rec := tstypes.Record{
		Dimensions:  []tstypes.Dimension{{Name: aws.String("host"), Value: aws.String("a")}},
		MeasureName: aws.String("cpu"), MeasureValue: aws.String("1"), MeasureValueType: tstypes.MeasureValueTypeDouble, Time: ts,
	}
	in := func(recs ...tstypes.Record) *awsts.WriteRecordsInput {
		return &awsts.WriteRecordsInput{DatabaseName: aws.String("tsdb"), TableName: aws.String("tbl"), Records: recs}
	}

	if _, err := c.WriteRecords(ctx, in(rec)); err != nil {
		t.Fatalf("first write: %v", err)
	}

	conflicting := rec
	conflicting.MeasureValue = aws.String("2")

	stale := rec
	stale.Time = nowMS(-72 * time.Hour)
	stale.MeasureName = aws.String("old")

	_, err := c.WriteRecords(ctx, in(conflicting, stale, rec))

	var rre *tstypes.RejectedRecordsException
	if !errors.As(err, &rre) {
		t.Fatalf("err = %T %v, want *RejectedRecordsException", err, err)
	}

	if len(rre.RejectedRecords) != 2 {
		t.Fatalf("RejectedRecords = %+v, want 2", rre.RejectedRecords)
	}

	if r := rre.RejectedRecords[0]; r.RecordIndex != 0 || r.ExistingVersion == nil || *r.ExistingVersion != 1 || aws.ToString(r.Reason) == "" {
		t.Fatalf("first rejection = %+v", r)
	}

	if rre.RejectedRecords[1].RecordIndex != 1 {
		t.Fatalf("second rejection index = %d, want 1", rre.RejectedRecords[1].RecordIndex)
	}
}

func TestSDKWriteRecordsErrors(t *testing.T) {
	ctx := context.Background()
	c := newClient(t)
	setupTSTable(t, c)

	_, err := c.WriteRecords(ctx, &awsts.WriteRecordsInput{
		DatabaseName: aws.String("tsdb"), TableName: aws.String("ghost"),
		Records: []tstypes.Record{{MeasureName: aws.String("m"), MeasureValue: aws.String("1"), Time: nowMS(0)}},
	})

	var nf *tstypes.ResourceNotFoundException
	if !errors.As(err, &nf) {
		t.Fatalf("missing table err = %T %v", err, err)
	}

	_, err = c.WriteRecords(ctx, &awsts.WriteRecordsInput{
		DatabaseName: aws.String("tsdb"), TableName: aws.String("tbl"),
		Records: []tstypes.Record{{MeasureName: aws.String("m"), MeasureValue: aws.String("x"), Time: nowMS(0)}},
	})

	var ve *tstypes.ValidationException
	if !errors.As(err, &ve) {
		t.Fatalf("bad measure err = %T %v", err, err)
	}
}

func TestSDKListMalformedNextTokenIsValidationException(t *testing.T) {
	c := newClient(t)

	_, err := c.ListDatabases(context.Background(), &awsts.ListDatabasesInput{NextToken: aws.String("5")})

	var ve *tstypes.ValidationException
	if !errors.As(err, &ve) {
		t.Fatalf("err = %T %v, want ValidationException", err, err)
	}
}

func TestSDKBatchLoadLifecycle(t *testing.T) {
	ctx := context.Background()
	c, cloud := newClientWithCloud(t)
	setupTSTable(t, c)

	for _, b := range []string{"src", "rep"} {
		if err := cloud.S3.CreateBucket(ctx, b); err != nil {
			t.Fatalf("CreateBucket: %v", err)
		}
	}

	csv := fmt.Sprintf("time,host,cpu\n%d,a,0.5\n%d,b,0.7\n%d,c,oops\n",
		time.Now().Unix(), time.Now().Unix(), time.Now().Unix())
	if err := cloud.S3.PutObject(ctx, "src", "in/d.csv", []byte(csv), "text/csv", nil); err != nil {
		t.Fatalf("PutObject: %v", err)
	}

	created, err := c.CreateBatchLoadTask(ctx, &awsts.CreateBatchLoadTaskInput{
		ClientToken:        aws.String("token-1"),
		TargetDatabaseName: aws.String("tsdb"), TargetTableName: aws.String("tbl"),
		DataSourceConfiguration: &tstypes.DataSourceConfiguration{
			DataFormat:                tstypes.BatchLoadDataFormatCsv,
			DataSourceS3Configuration: &tstypes.DataSourceS3Configuration{BucketName: aws.String("src"), ObjectKeyPrefix: aws.String("in/")},
		},
		DataModelConfiguration: &tstypes.DataModelConfiguration{DataModel: &tstypes.DataModel{
			TimeColumn: aws.String("time"), TimeUnit: tstypes.TimeUnitSeconds,
			DimensionMappings: []tstypes.DimensionMapping{{SourceColumn: aws.String("host"), DestinationColumn: aws.String("host")}},
			MultiMeasureMappings: &tstypes.MultiMeasureMappings{
				TargetMultiMeasureName: aws.String("usage"),
				MultiMeasureAttributeMappings: []tstypes.MultiMeasureAttributeMapping{
					{SourceColumn: aws.String("cpu"), MeasureValueType: tstypes.ScalarMeasureValueTypeDouble},
				},
			},
		}},
		ReportConfiguration: &tstypes.ReportConfiguration{ReportS3Configuration: &tstypes.ReportS3Configuration{
			BucketName: aws.String("rep"), ObjectKeyPrefix: aws.String("r"), EncryptionOption: tstypes.S3EncryptionOptionSseS3,
		}},
	})
	if err != nil {
		t.Fatalf("CreateBatchLoadTask: %v", err)
	}

	id := aws.ToString(created.TaskId)

	desc, err := c.DescribeBatchLoadTask(ctx, &awsts.DescribeBatchLoadTaskInput{TaskId: aws.String(id)})
	if err != nil {
		t.Fatalf("DescribeBatchLoadTask: %v", err)
	}

	d := desc.BatchLoadTaskDescription
	if d.TaskStatus != tstypes.BatchLoadStatusSucceeded {
		t.Fatalf("status = %s (%s)", d.TaskStatus, aws.ToString(d.ErrorMessage))
	}

	pr := d.ProgressReport
	if pr.RecordsProcessed != 3 || pr.RecordsIngested != 2 || pr.ParseFailures != 1 {
		t.Fatalf("progress = %+v", pr)
	}

	if aws.ToString(d.TargetDatabaseName) != "tsdb" || d.DataModelConfiguration.DataModel == nil ||
		aws.ToString(d.ReportConfiguration.ReportS3Configuration.BucketName) != "rep" {
		t.Fatalf("description did not round-trip: %+v", d)
	}

	list, err := c.ListBatchLoadTasks(ctx, &awsts.ListBatchLoadTasksInput{TaskStatus: tstypes.BatchLoadStatusSucceeded})
	if err != nil || len(list.BatchLoadTasks) != 1 || aws.ToString(list.BatchLoadTasks[0].TaskId) != id {
		t.Fatalf("ListBatchLoadTasks = %+v, %v", list, err)
	}

	rep, err := cloud.S3.GetObject(ctx, "rep", "r/"+id+"/batch-load-errors.csv")
	if err != nil || !strings.Contains(string(rep.Data), "in/d.csv:4") {
		t.Fatalf("report = %v, %v", rep, err)
	}

	_, err = c.ResumeBatchLoadTask(ctx, &awsts.ResumeBatchLoadTaskInput{TaskId: aws.String(id)})

	var ve *tstypes.ValidationException
	if !errors.As(err, &ve) {
		t.Fatalf("resume err = %T %v, want ValidationException", err, err)
	}

	_, err = c.DescribeBatchLoadTask(ctx, &awsts.DescribeBatchLoadTaskInput{TaskId: aws.String("MISSING")})

	var nf *tstypes.ResourceNotFoundException
	if !errors.As(err, &nf) {
		t.Fatalf("describe missing err = %T %v", err, err)
	}

	var apiErr smithy.APIError
	if !errors.As(err, &apiErr) || apiErr.ErrorCode() != "ResourceNotFoundException" {
		t.Fatalf("unexpected api error: %v", err)
	}
}
