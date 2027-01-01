package timestreamwrite_test

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/providers/aws/s3"
	"github.com/stackshy/cloudemu/v2/providers/aws/timestreamwrite"
	"github.com/stackshy/cloudemu/v2/services/timestreamwrite/driver"
)

type loadEnv struct {
	m  *timestreamwrite.Mock
	s3 *s3.Mock
	fc *config.FakeClock
}

func newLoadEnv(t *testing.T, opts ...config.Option) *loadEnv {
	t.Helper()

	fc := config.NewFakeClock(testBase)
	o := config.NewOptions(append([]config.Option{config.WithClock(fc)}, opts...)...)
	e := &loadEnv{m: timestreamwrite.New(o), s3: s3.New(o), fc: fc}
	e.m.SetObjectStore(e.s3)

	ctx := context.Background()
	for _, b := range []string{"src", "rep"} {
		requireNoError(t, e.s3.CreateBucket(ctx, b))
	}

	setupTable(t, e.m, nil, false)

	return e
}

func (e *loadEnv) put(t *testing.T, bucket, key, body string) {
	t.Helper()
	requireNoError(t, e.s3.PutObject(context.Background(), bucket, key, []byte(body), "text/csv", nil))
}

func multiModel() *driver.DataModelConfiguration {
	return &driver.DataModelConfiguration{DataModel: &driver.DataModel{
		TimeColumn: "time", TimeUnit: driver.TimeUnitSeconds,
		DimensionMappings: []driver.DimensionMapping{
			{SourceColumn: "city", DestinationColumn: "city"},
			{SourceColumn: "device"},
		},
		MultiMeasureMappings: &driver.MultiMeasureMappings{
			TargetMultiMeasureName: "env",
			MultiMeasureAttributeMappings: []driver.MultiMeasureAttributeMapping{
				{SourceColumn: "temp", MeasureValueType: driver.MeasureDouble},
				{SourceColumn: "humidity", TargetMultiMeasureAttributeName: "hum", MeasureValueType: driver.MeasureBigint},
			},
		},
	}}
}

func (e *loadEnv) input() *driver.CreateBatchLoadTaskInput {
	return &driver.CreateBatchLoadTaskInput{
		TargetDatabaseName: "tsdb", TargetTableName: "tbl",
		DataSource:             driver.DataSourceConfiguration{DataFormat: "CSV", BucketName: "src", ObjectKeyPrefix: "in/"},
		DataModelConfiguration: multiModel(),
		ReportConfiguration:    driver.ReportConfiguration{BucketName: "rep", ObjectKeyPrefix: "reports", EncryptionOption: "SSE_S3"},
	}
}

func sec(d time.Duration) string { return strconv.FormatInt(testBase.Add(d).Unix(), 10) }

func fixtureCSV() string {
	rows := []string{
		"time,city,device,temp,humidity",
		fmt.Sprintf("%s,paris,d1,21.5,40", sec(0)),
		fmt.Sprintf("%s,paris,d2,22.5,41", sec(time.Second)),
		fmt.Sprintf("%s,rome,d3,19.0,55", sec(0)),
		fmt.Sprintf("%s,rome,d4,not-a-number,60", sec(0)),
		fmt.Sprintf("%s,,d5,18,50", sec(0)),
	}

	return strings.Join(rows, "\n") + "\n"
}

func (e *loadEnv) create(t *testing.T, in *driver.CreateBatchLoadTaskInput) *driver.BatchLoadTaskDescription {
	t.Helper()

	id, err := e.m.CreateBatchLoadTask(context.Background(), in)
	requireNoError(t, err)

	d, err := e.m.DescribeBatchLoadTask(context.Background(), id)
	requireNoError(t, err)

	return d
}

func TestBatchLoadCSVIngestsAndReports(t *testing.T) {
	e := newLoadEnv(t)
	csv := fixtureCSV()
	e.put(t, "src", "in/a.csv", csv)

	d := e.create(t, e.input())
	assertEqual(t, d.TaskStatus, driver.BatchLoadSucceeded)
	assertEqual(t, d.ProgressReport.RecordsProcessed, int64(5))
	assertEqual(t, d.ProgressReport.RecordsIngested, int64(4))
	assertEqual(t, d.ProgressReport.ParseFailures, int64(1))
	assertEqual(t, d.ProgressReport.RecordIngestionFailures, int64(0))
	assertEqual(t, d.ProgressReport.FileFailures, int64(0))
	assertEqual(t, d.ProgressReport.BytesMetered, int64(len(csv)))
	assertEqual(t, d.TargetDatabaseName, "tsdb")
	assertEqual(t, d.RecordVersion, int64(1))
	assertEqual(t, len(d.TaskID), 32)

	recs := stored(t, e.m)
	assertEqual(t, len(recs), 4)

	for _, r := range recs {
		assertEqual(t, r.MeasureName, "env")
		assertEqual(t, r.MeasureValueType, driver.MeasureMulti)
	}

	rep, err := e.s3.GetObject(context.Background(), "rep", "reports/"+d.TaskID+"/batch-load-errors.csv")
	requireNoError(t, err)

	if !strings.Contains(string(rep.Data), "in/a.csv:5") {
		t.Fatalf("report %q does not name the failing row", rep.Data)
	}
}

func TestBatchLoadIngestionFailureCounted(t *testing.T) {
	e := newLoadEnv(t)
	old := strconv.FormatInt(testBase.Add(-48*time.Hour).Unix(), 10)
	e.put(t, "src", "in/a.csv", "time,city,device,temp,humidity\n"+
		sec(0)+",paris,d1,1.5,4\n"+old+",paris,d2,2.5,5\n")

	d := e.create(t, e.input())
	assertEqual(t, d.TaskStatus, driver.BatchLoadSucceeded)
	assertEqual(t, d.ProgressReport.RecordsProcessed, int64(2))
	assertEqual(t, d.ProgressReport.RecordsIngested, int64(1))
	assertEqual(t, d.ProgressReport.RecordIngestionFailures, int64(1))
	assertEqual(t, d.ProgressReport.ParseFailures, int64(0))
}

func TestBatchLoadMixedMappingsDataModelFromS3AndCsvOptions(t *testing.T) {
	e := newLoadEnv(t)
	e.put(t, "src", "in/m.csv", "time|host|kind|val|note\n"+
		sec(0)+"|'h|1'|cpu|0.5|-\n"+
		sec(0)+"|h2|up|true|-\n")
	e.put(t, "src", "model.json", `{
	  "TimeColumn":"time","TimeUnit":"SECONDS",
	  "DimensionMappings":[{"SourceColumn":"host","DestinationColumn":"host"}],
	  "MeasureNameColumn":"kind",
	  "MixedMeasureMappings":[
	    {"MeasureName":"cpu","SourceColumn":"val","MeasureValueType":"DOUBLE"},
	    {"MeasureName":"up","SourceColumn":"val","TargetMeasureName":"is_up","MeasureValueType":"BOOLEAN"}
	  ]}`)

	in := e.input()
	in.DataModelConfiguration = &driver.DataModelConfiguration{ModelBucket: "src", ModelObjectKey: "model.json"}
	in.DataSource.Csv = &driver.CsvConfiguration{ColumnSeparator: "|", QuoteChar: "'", NullValue: "-"}

	d := e.create(t, in)
	assertEqual(t, d.TaskStatus, driver.BatchLoadSucceeded)
	assertEqual(t, d.ProgressReport.RecordsIngested, int64(2))

	names := map[string]string{}

	for _, r := range stored(t, e.m) {
		names[r.MeasureName] = r.Dimensions[0].Value
	}

	assertEqual(t, names["cpu"], "h|1")
	assertEqual(t, names["is_up"], "h2")
}

func TestBatchLoadRecordVersionApplied(t *testing.T) {
	e := newLoadEnv(t)
	e.put(t, "src", "in/a.csv", "time,city,device,temp,humidity\n"+sec(0)+",paris,d1,1.5,4\n")

	in := e.input()
	in.RecordVersion = 7
	d := e.create(t, in)
	assertEqual(t, d.RecordVersion, int64(7))
	assertEqual(t, stored(t, e.m)[0].Version, int64(7))
}

func TestBatchLoadMissingColumnFailsTask(t *testing.T) {
	e := newLoadEnv(t)
	e.put(t, "src", "in/a.csv", "time,city,device,temp\n"+sec(0)+",paris,d1,1.5\n")

	d := e.create(t, e.input())
	assertEqual(t, d.TaskStatus, driver.BatchLoadFailed)

	if !strings.Contains(d.ErrorMessage, "humidity") {
		t.Fatalf("ErrorMessage %q should name the missing column", d.ErrorMessage)
	}

	assertEqual(t, len(stored(t, e.m)), 0)
}

func TestBatchLoadNoObjectsFailsTask(t *testing.T) {
	e := newLoadEnv(t)

	d := e.create(t, e.input())
	assertEqual(t, d.TaskStatus, driver.BatchLoadFailed)
	assertEqual(t, d.ProgressReport.RecordsProcessed, int64(0))
}

func TestBatchLoadWithoutS3FailsTaskButWriteRecordsWorks(t *testing.T) {
	m, _ := newClockMock()
	setupTable(t, m, nil, false)

	id, err := m.CreateBatchLoadTask(context.Background(), &driver.CreateBatchLoadTaskInput{
		TargetDatabaseName: "tsdb", TargetTableName: "tbl",
		DataSource:             driver.DataSourceConfiguration{BucketName: "src"},
		DataModelConfiguration: multiModel(),
		ReportConfiguration:    driver.ReportConfiguration{BucketName: "rep"},
	})
	requireNoError(t, err)

	d, err := m.DescribeBatchLoadTask(context.Background(), id)
	requireNoError(t, err)
	assertEqual(t, d.TaskStatus, driver.BatchLoadFailed)

	if d.ErrorMessage == "" {
		t.Fatal("expected an ErrorMessage explaining S3 is unavailable")
	}

	_, err = write(m, nil, scalar("cpu", "1", testBase))
	requireNoError(t, err)
}

func TestBatchLoadValidation(t *testing.T) {
	e := newLoadEnv(t)

	cases := map[string]func(in *driver.CreateBatchLoadTaskInput){
		"no source bucket": func(in *driver.CreateBatchLoadTaskInput) { in.DataSource.BucketName = "" },
		"bad format":       func(in *driver.CreateBatchLoadTaskInput) { in.DataSource.DataFormat = "PARQUET" },
		"no report bucket": func(in *driver.CreateBatchLoadTaskInput) { in.ReportConfiguration.BucketName = "" },
		"kms without key":  func(in *driver.CreateBatchLoadTaskInput) { in.ReportConfiguration.EncryptionOption = "SSE_KMS" },
		"no data model":    func(in *driver.CreateBatchLoadTaskInput) { in.DataModelConfiguration = nil },
		"no time column":   func(in *driver.CreateBatchLoadTaskInput) { in.DataModelConfiguration.DataModel.TimeColumn = "" },
		"bad csv separator": func(in *driver.CreateBatchLoadTaskInput) {
			in.DataSource.Csv = &driver.CsvConfiguration{ColumnSeparator: "#"}
		},
		"long client token":  func(in *driver.CreateBatchLoadTaskInput) { in.ClientToken = strings.Repeat("x", 65) },
		"negative version":   func(in *driver.CreateBatchLoadTaskInput) { in.RecordVersion = -1 },
		"bad target name":    func(in *driver.CreateBatchLoadTaskInput) { in.TargetTableName = "a b" },
		"missing report bkt": func(in *driver.CreateBatchLoadTaskInput) { in.ReportConfiguration.BucketName = "nope" },
		"missing source bkt": func(in *driver.CreateBatchLoadTaskInput) { in.DataSource.BucketName = "nope" },
		"both model forms": func(in *driver.CreateBatchLoadTaskInput) {
			in.DataModelConfiguration.ModelBucket, in.DataModelConfiguration.ModelObjectKey = "src", "m.json"
		},
		"mixed without measure name column": func(in *driver.CreateBatchLoadTaskInput) {
			dm := in.DataModelConfiguration.DataModel
			dm.MultiMeasureMappings = nil
			dm.MixedMeasureMappings = []driver.MixedMeasureMapping{{MeasureName: "a", SourceColumn: "temp", MeasureValueType: "DOUBLE"}}
		},
	}

	for name, mut := range cases {
		t.Run(name, func(t *testing.T) {
			in := e.input()
			mut(in)

			_, err := e.m.CreateBatchLoadTask(context.Background(), in)
			requireError(t, err)
			assertException(t, err, driver.ExValidation)
		})
	}

	t.Run("missing table", func(t *testing.T) {
		in := e.input()
		in.TargetTableName = "ghost"

		_, err := e.m.CreateBatchLoadTask(context.Background(), in)
		assertException(t, err, driver.ExResourceNotFound)
	})
}

func TestBatchLoadClientTokenIdempotency(t *testing.T) {
	e := newLoadEnv(t)
	e.put(t, "src", "in/a.csv", fixtureCSV())

	in := e.input()
	in.ClientToken = "tok-1"

	first, err := e.m.CreateBatchLoadTask(context.Background(), in)
	requireNoError(t, err)

	again, err := e.m.CreateBatchLoadTask(context.Background(), e.inputWithToken("tok-1"))
	requireNoError(t, err)
	assertEqual(t, again, first)

	diff := e.inputWithToken("tok-1")
	diff.RecordVersion = 9

	_, err = e.m.CreateBatchLoadTask(context.Background(), diff)
	assertException(t, err, driver.ExConflict)

	tasks, _, err := e.m.ListBatchLoadTasks(context.Background(), "", driver.Page{})
	requireNoError(t, err)
	assertEqual(t, len(tasks), 1)
}

func (e *loadEnv) inputWithToken(tok string) *driver.CreateBatchLoadTaskInput {
	in := e.input()
	in.ClientToken = tok

	return in
}

func TestListDescribeResumeBatchLoadTasks(t *testing.T) {
	e := newLoadEnv(t)
	ctx := context.Background()

	e.put(t, "src", "in/a.csv", fixtureCSV())

	ok := e.create(t, e.input())

	e.fc.Advance(time.Minute)

	failing := e.input()
	failing.DataSource.ObjectKeyPrefix = "none/"
	failed := e.create(t, failing)

	all, next, err := e.m.ListBatchLoadTasks(ctx, "", driver.Page{})
	requireNoError(t, err)
	assertEqual(t, len(all), 2)
	assertEqual(t, next, "")
	assertEqual(t, all[0].TaskID, ok.TaskID)

	got, _, err := e.m.ListBatchLoadTasks(ctx, driver.BatchLoadFailed, driver.Page{})
	requireNoError(t, err)
	assertEqual(t, len(got), 1)
	assertEqual(t, got[0].TaskID, failed.TaskID)
	assertEqual(t, got[0].DatabaseName, "tsdb")

	pg, next, err := e.m.ListBatchLoadTasks(ctx, "", driver.Page{MaxResults: 1})
	requireNoError(t, err)
	assertEqual(t, len(pg), 1)

	if next == "" {
		t.Fatal("expected NextToken for a truncated list")
	}

	pg2, next2, err := e.m.ListBatchLoadTasks(ctx, "", driver.Page{MaxResults: 1, NextToken: next})
	requireNoError(t, err)
	assertEqual(t, pg2[0].TaskID, failed.TaskID)
	assertEqual(t, next2, "")

	_, _, err = e.m.ListBatchLoadTasks(ctx, "BOGUS", driver.Page{})
	assertException(t, err, driver.ExValidation)

	_, _, err = e.m.ListBatchLoadTasks(ctx, "", driver.Page{MaxResults: 101})
	assertException(t, err, driver.ExValidation)

	_, err = e.m.DescribeBatchLoadTask(ctx, "NOSUCHTASK")
	assertException(t, err, driver.ExResourceNotFound)

	assertException(t, e.m.ResumeBatchLoadTask(ctx, "NOSUCHTASK"), driver.ExResourceNotFound)
	assertException(t, e.m.ResumeBatchLoadTask(ctx, ok.TaskID), driver.ExValidation)
	assertException(t, e.m.ResumeBatchLoadTask(ctx, failed.TaskID), driver.ExValidation)
}

func TestBatchLoadAsyncSettleObservesStates(t *testing.T) {
	e := newLoadEnv(t, config.WithAsyncSettle())
	e.put(t, "src", "in/a.csv", fixtureCSV())

	ctx := context.Background()

	id, err := e.m.CreateBatchLoadTask(ctx, e.input())
	requireNoError(t, err)

	status := func() (string, int64) {
		d, err := e.m.DescribeBatchLoadTask(ctx, id)
		requireNoError(t, err)

		return d.TaskStatus, d.ProgressReport.RecordsIngested
	}

	s, n := status()
	assertEqual(t, s, driver.BatchLoadCreated)
	assertEqual(t, n, int64(0))

	e.fc.Advance(2500 * time.Millisecond)

	s, _ = status()
	assertEqual(t, s, driver.BatchLoadInProgress)

	active, _, err := e.m.ListBatchLoadTasks(ctx, driver.BatchLoadInProgress, driver.Page{})
	requireNoError(t, err)
	assertEqual(t, len(active), 1)

	e.fc.Advance(5 * time.Second)

	s, n = status()
	assertEqual(t, s, driver.BatchLoadSucceeded)
	assertEqual(t, n, int64(4))
}

func TestBatchLoadActiveTaskQuotaThrottles(t *testing.T) {
	e := newLoadEnv(t, config.WithAsyncSettle())
	e.put(t, "src", "in/a.csv", fixtureCSV())

	for range 5 {
		_, err := e.m.CreateBatchLoadTask(context.Background(), e.input())
		requireNoError(t, err)
	}

	_, err := e.m.CreateBatchLoadTask(context.Background(), e.input())
	assertException(t, err, driver.ExThrottling)

	e.fc.Advance(time.Minute)

	_, err = e.m.CreateBatchLoadTask(context.Background(), e.input())
	requireNoError(t, err)
}

func TestBatchLoadCsvEscapeTrimAndCRLF(t *testing.T) {
	e := newLoadEnv(t)
	e.put(t, "src", "in/a.csv", "time;host;temp;humidity\r\n"+
		sec(0)+"; h\\;1 ; 1.5 ; 4 \r\n")

	in := e.input()
	in.DataSource.Csv = &driver.CsvConfiguration{ColumnSeparator: ";", EscapeChar: "\\", TrimWhiteSpace: ptr(true)}
	in.DataModelConfiguration.DataModel.DimensionMappings = []driver.DimensionMapping{{SourceColumn: "host"}}

	d := e.create(t, in)
	assertEqual(t, d.TaskStatus, driver.BatchLoadSucceeded)
	assertEqual(t, d.ProgressReport.RecordsIngested, int64(1))
	assertEqual(t, stored(t, e.m)[0].Dimensions[0].Value, "h;1")
}
