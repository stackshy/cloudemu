package main

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"

	"github.com/stackshy/cloudemu/v2/config"
	realpostgres "github.com/stackshy/cloudemu/v2/contrib/realengine/postgres"
	"github.com/stackshy/cloudemu/v2/internal/servetest"
	"github.com/stackshy/cloudemu/v2/persist"
)

var errRestoreStatus = errors.New("wrong restore status")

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

	gap := &servetest.Gap{Issues: []string{"B2"}, Symptom: "status 200|NoSuchBucket|does not exist"}
	servetest.Expect(t, gap, "a refused restore keeps the engine data", func() error {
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
