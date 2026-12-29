package main

import (
	"bytes"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"

	"github.com/stackshy/cloudemu/v2/server/serverkit"
)

const (
	engineBucket = "engine-persist"
	engineKey    = "k"
)

// localFSConfig is a server that keeps object bytes in dir, with the admin API.
func localFSConfig(t *testing.T, dir string) appConfig {
	t.Helper()

	engines := allEnginesOff()
	engines.storage, engines.storageDir = storageLocalFS, dir

	cfg := testConfig(t, engines)
	cfg.Admin = true

	return cfg
}

func plainS3(t *testing.T, awsURL string) *s3.Client {
	t.Helper()

	return s3Client(t, awsURL, aws.Credentials{AccessKeyID: "test", SecretAccessKey: "test"}, false)
}

func putBody(t *testing.T, c *s3.Client, body string) (etag string) {
	t.Helper()

	out, err := c.PutObject(t.Context(), &s3.PutObjectInput{
		Bucket: aws.String(engineBucket), Key: aws.String(engineKey), Body: strings.NewReader(body),
	})
	if err != nil {
		t.Fatalf("PutObject: %v", err)
	}

	return aws.ToString(out.ETag)
}

func createEngineBucket(t *testing.T, c *s3.Client) {
	t.Helper()

	if _, err := c.CreateBucket(t.Context(), &s3.CreateBucketInput{Bucket: aws.String(engineBucket)}); err != nil {
		t.Fatalf("CreateBucket: %v", err)
	}
}

func wantObject(t *testing.T, c *s3.Client, body, etag string) {
	t.Helper()

	out, err := c.GetObject(t.Context(), &s3.GetObjectInput{Bucket: aws.String(engineBucket), Key: aws.String(engineKey)})
	if err != nil {
		t.Fatalf("GetObject: %v", err)
	}

	if err := wantBody(out.Body, body); err != nil {
		t.Fatal(err)
	}

	if got := aws.ToString(out.ETag); got != etag {
		t.Fatalf("ETag = %s, want %s", got, etag)
	}
}

func mustPost(t *testing.T, url, body string) {
	t.Helper()

	if code := post(t, url, bytes.NewReader([]byte(body))); code >= http.StatusMultipleChoices {
		t.Fatalf("POST %s = %d", url, code)
	}
}

// TestEngineBodiesSurviveCrashAfterOverwrite: a server that dies after an
// overwrite and before the next save starts again with the saved body.
func TestEngineBodiesSurviveCrashAfterOverwrite(t *testing.T) {
	live, crashed := t.TempDir(), t.TempDir()

	config := func(root string) appConfig {
		cfg := localFSConfig(t, filepath.Join(root, "objects"))
		cfg.Persist, cfg.StateFile = true, filepath.Join(root, "state.json")
		cfg.PersistStrategy = serverkit.StrategyOnShutdown

		return cfg
	}

	first := config(live)
	awsURL, stop := startAWS(t, first, mustOptions(t, &first))
	createEngineBucket(t, plainS3(t, awsURL))
	etag := putBody(t, plainS3(t, awsURL), "saved")
	stop()

	second := config(live)
	awsURL, stop = startAWS(t, second, mustOptions(t, &second))
	wantObject(t, plainS3(t, awsURL), "saved", etag)
	putBody(t, plainS3(t, awsURL), "never saved")

	// What a crash now leaves on disk.
	if err := os.CopyFS(filepath.Join(crashed, "copy"), os.DirFS(live)); err != nil {
		t.Fatal(err)
	}

	stop()

	third := config(filepath.Join(crashed, "copy"))
	awsURL, stop = startAWS(t, third, mustOptions(t, &third))
	defer stop()

	wantObject(t, plainS3(t, awsURL), "saved", etag)
}

// TestBundleFromEngineServerRestoresWithoutEngine: a bundle carries the bytes
// the engine holds, so a server without one can load it.
func TestBundleFromEngineServerRestoresWithoutEngine(t *testing.T) {
	from := localFSConfig(t, t.TempDir())
	awsURL, stop := startAWS(t, from, mustOptions(t, &from))
	createEngineBucket(t, plainS3(t, awsURL))
	etag := putBody(t, plainS3(t, awsURL), "portable")
	bundle := getSnapshot(t, awsURL)
	stop()

	to := testConfig(t, allEnginesOff())
	to.Admin = true

	awsURL, stop = startAWS(t, to, mustOptions(t, &to))
	defer stop()

	mustPost(t, awsURL+"/_cloudemu/snapshot", bundle)
	wantObject(t, plainS3(t, awsURL), "portable", etag)
}

// TestSnapshotResetRestoreWithEngine: a snapshot restored after a reset on the
// same engine has its bodies.
func TestSnapshotResetRestoreWithEngine(t *testing.T) {
	cfg := localFSConfig(t, t.TempDir())
	awsURL, stop := startAWS(t, cfg, mustOptions(t, &cfg))
	defer stop()

	createEngineBucket(t, plainS3(t, awsURL))
	etag := putBody(t, plainS3(t, awsURL), "kept")
	bundle := getSnapshot(t, awsURL)

	mustPost(t, awsURL+"/_cloudemu/reset", "")
	mustPost(t, awsURL+"/_cloudemu/snapshot", bundle)
	wantObject(t, plainS3(t, awsURL), "kept", etag)
}

// TestPinnedReferenceSurvivesResetAndRestore: a checkpoint keeps the bytes it
// names through an overwrite and a reset, and a rewind brings them back.
func TestPinnedReferenceSurvivesResetAndRestore(t *testing.T) {
	cfg := localFSConfig(t, t.TempDir())
	awsURL, stop := startAWS(t, cfg, mustOptions(t, &cfg))
	defer stop()

	createEngineBucket(t, plainS3(t, awsURL))
	etag := putBody(t, plainS3(t, awsURL), "checkpoint")

	checkpoint := awsURL + "/_cloudemu/snapshot/before"
	mustPost(t, checkpoint, "")

	putBody(t, plainS3(t, awsURL), "later")

	for i := range 2 {
		mustPost(t, awsURL+"/_cloudemu/reset", "")
		mustPost(t, checkpoint+"/rewind", "")
		wantObject(t, plainS3(t, awsURL), "checkpoint", etag)

		if i == 0 {
			putBody(t, plainS3(t, awsURL), "later still")
		}
	}
}
