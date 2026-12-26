package main

import (
	"archive/zip"
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/lambda"
	lambdatypes "github.com/aws/aws-sdk-go-v2/service/lambda/types"
	"github.com/aws/aws-sdk-go-v2/service/rds"
	"github.com/aws/aws-sdk-go-v2/service/s3"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/contrib/realengine/functions"
	realpostgres "github.com/stackshy/cloudemu/v2/contrib/realengine/postgres"
	"github.com/stackshy/cloudemu/v2/internal/servetest"
	"github.com/stackshy/cloudemu/v2/persist"
)

var (
	errRestoreStatus = errors.New("wrong restore status")
	errEngineData    = errors.New("wrong engine data after the restore")
	errInvoke        = errors.New("wrong invoke result after the rewind")
)

// TestFailedRestoreKeepsEngineData: a bundle with a corrupt service is refused
// and the engines keep their data: the S3 object on localfs has its body and
// the row in the embedded Postgres can still be read.
func TestFailedRestoreKeepsEngineData(t *testing.T) {
	const bucket, key, body = "engine-data", "k", "on disk"

	engines := allEnginesOff()
	engines.storage, engines.storageDir = storageLocalFS, t.TempDir()

	cfg := testConfig(t, engines)
	cfg.Admin = true

	engine := realpostgres.New(freePort(t))
	t.Cleanup(func() { _ = engine.Close() })

	awsURL, stop := startAWS(t, cfg, append(mustOptions(t, &cfg), config.WithDatabaseEngine(engine)))
	defer stop()

	ctx := t.Context()
	s3c := s3Client(t, awsURL, aws.Credentials{AccessKeyID: "test", SecretAccessKey: "test"}, false)

	if _, err := s3c.CreateBucket(ctx, &s3.CreateBucketInput{Bucket: aws.String(bucket)}); err != nil {
		t.Fatalf("CreateBucket: %v", err)
	}

	if _, err := s3c.PutObject(ctx, &s3.PutObjectInput{
		Bucket: aws.String(bucket), Key: aws.String(key), Body: strings.NewReader(body),
	}); err != nil {
		t.Fatalf("PutObject: %v", err)
	}

	dsn := createAndDescribeDB(ctx, t, rdsClient(t, awsURL))
	sqlRoundTrip(ctx, t, dsn)

	bad := corruptBundle(t, getSnapshot(t, awsURL))

	servetest.Expect(t, nil, "a refused restore keeps the engine data", func() error {
		if code := post(t, awsURL+"/_cloudemu/snapshot", bytes.NewReader(bad)); code != http.StatusBadRequest {
			return fmt.Errorf("%w: status %d, want 400", errRestoreStatus, code)
		}

		out, err := s3c.GetObject(ctx, &s3.GetObjectInput{Bucket: aws.String(bucket), Key: aws.String(key)})
		if err != nil {
			return err
		}

		if err := wantBody(out.Body, body); err != nil {
			return err
		}

		db, err := sql.Open("postgres", dsn)
		if err != nil {
			return err
		}
		defer db.Close()

		var item string

		return db.QueryRowContext(ctx, "SELECT item FROM orders WHERE id = 1").Scan(&item)
	})
}

// corruptBundle returns bundle with the state of SQS replaced by a string.
func corruptBundle(t *testing.T, bundle string) []byte {
	t.Helper()

	var snap persist.Snapshot
	if err := json.Unmarshal([]byte(bundle), &snap); err != nil {
		t.Fatal(err)
	}

	snap.Providers["aws@us-east-1"].Services["sqs"] = json.RawMessage(`"corrupt"`)

	bad, err := json.Marshal(snap)
	if err != nil {
		t.Fatal(err)
	}

	return bad
}

// TestRestoredEngineResourcesAreReachable: after an admin restore the RDS
// instance of the snapshot is a real database again. Its rows are not part of
// a snapshot, so it is empty, and the engine holds no other database.
func TestRestoredEngineResourcesAreReachable(t *testing.T) {
	engine := realpostgres.New(freePort(t))
	t.Cleanup(func() { _ = engine.Close() })

	cfg := testConfig(t, engineSelection{db: dbPostgres})
	cfg.Admin = true

	awsURL, stop := startAWS(t, cfg, []config.Option{
		config.WithAccountID(cfg.AccountID), config.WithRegion(cfg.Region), config.WithProjectID(cfg.ProjectID),
		config.WithDatabaseEngine(engine),
	})
	defer stop()

	ctx := t.Context()
	client := rdsClient(t, awsURL)

	dsn := createAndDescribeDB(ctx, t, client)
	sqlRoundTrip(ctx, t, dsn)

	bundle := getSnapshot(t, awsURL)

	if err := execSQL(ctx, dsn, "INSERT INTO orders (item, qty) VALUES ('late', 1)"); err != nil {
		t.Fatal(err)
	}

	if code := post(t, awsURL+"/_cloudemu/snapshot", strings.NewReader(bundle)); code != http.StatusOK {
		t.Fatalf("restore status = %d, want 200", code)
	}

	servetest.Expect(t, &servetest.Gap{Issues: []string{"B2"}, Symptom: "connection refused|does not exist"},
		"a restored RDS instance is reachable", func() error { return checkEmptyDatabase(ctx, client, dsn) })
}

// checkEmptyDatabase connects to the restored instance with the DSN it had,
// at the endpoint RDS reports now.
func checkEmptyDatabase(ctx context.Context, client *rds.Client, dsn string) error {
	desc, err := client.DescribeDBInstances(ctx, &rds.DescribeDBInstancesInput{DBInstanceIdentifier: aws.String("app-db")})
	if err != nil {
		return err
	}

	ep := desc.DBInstances[0].Endpoint
	// lib/pq takes the last value of a repeated setting.
	dsn += fmt.Sprintf(" host=%s port=%d", aws.ToString(ep.Address), aws.ToInt32(ep.Port))

	db, err := sql.Open("postgres", dsn)
	if err != nil {
		return err
	}
	defer db.Close()

	var tables, databases int
	if err := db.QueryRowContext(ctx, `SELECT count(*) FROM pg_tables WHERE tablename = 'orders'`).Scan(&tables); err != nil {
		return err
	}

	if err := db.QueryRowContext(ctx,
		`SELECT count(*) FROM pg_database WHERE NOT datistemplate AND datname <> 'postgres'`).Scan(&databases); err != nil {
		return err
	}

	if tables != 0 || databases != 1 {
		return fmt.Errorf("%w: %d orders tables and %d databases, want 0 and 1", errEngineData, tables, databases)
	}

	return nil
}

func execSQL(ctx context.Context, dsn, query string) error {
	db, err := sql.Open("postgres", dsn)
	if err != nil {
		return err
	}
	defer db.Close()

	_, err = db.ExecContext(ctx, query)

	return err
}

// TestEngineFunctionWorksAfterResetRewind: a Python function that ran before a
// checkpoint runs its stored code after a reset and a rewind to it.
func TestEngineFunctionWorksAfterResetRewind(t *testing.T) {
	cfg := testConfig(t, allEnginesOff())
	cfg.Admin = true

	awsURL, stop := startAWS(t, cfg, append(mustOptions(t, &cfg), config.WithFunctionEngine(functions.New())))
	defer stop()

	ctx := t.Context()
	client := lambdaClient(t, awsURL, aws.Credentials{AccessKeyID: "test", SecretAccessKey: "test"})

	if _, err := client.CreateFunction(ctx, &lambda.CreateFunctionInput{
		FunctionName: aws.String("greet"), Runtime: lambdatypes.RuntimePython312, Handler: aws.String("main.handler"),
		Role: aws.String("arn:aws:iam::000000000000:role/r"), Code: &lambdatypes.FunctionCode{ZipFile: pythonZip(t)},
	}); err != nil {
		t.Fatalf("CreateFunction: %v", err)
	}

	if err := invokeGreet(ctx, client); err != nil {
		t.Fatalf("invoke before the checkpoint: %v", err)
	}

	for _, path := range []string{"/_cloudemu/snapshot/before", "/_cloudemu/reset", "/_cloudemu/snapshot/before/rewind"} {
		if code := post(t, awsURL+path, nil); code != http.StatusOK {
			t.Fatalf("POST %s: status %d, want 200", path, code)
		}
	}

	servetest.Expect(t, &servetest.Gap{Issues: []string{"B2"}, Symptom: "not deployed|ServiceException"},
		"a rewound function runs its code", func() error { return invokeGreet(ctx, client) })
}

func invokeGreet(ctx context.Context, client *lambda.Client) error {
	out, err := client.Invoke(ctx, &lambda.InvokeInput{FunctionName: aws.String("greet"), Payload: []byte(`{"name":"ada"}`)})
	if err != nil {
		return err
	}

	if out.FunctionError != nil || string(out.Payload) != `"hello ada"` {
		return fmt.Errorf("%w: %s %s", errInvoke, aws.ToString(out.FunctionError), out.Payload)
	}

	return nil
}

func pythonZip(t *testing.T) []byte {
	t.Helper()

	var buf bytes.Buffer

	zw := zip.NewWriter(&buf)

	w, err := zw.Create("main.py")
	if err != nil {
		t.Fatal(err)
	}

	if _, err := w.Write([]byte("def handler(event, context):\n    return 'hello ' + event['name']\n")); err != nil {
		t.Fatal(err)
	}

	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}

	return buf.Bytes()
}
