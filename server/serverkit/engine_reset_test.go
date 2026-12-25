package serverkit

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	awsconfig "github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/rds"

	"github.com/stackshy/cloudemu/v2/internal/enginetest"
)

func rdsClientFor(t *testing.T, url string) *rds.Client {
	t.Helper()

	cfg, err := awsconfig.LoadDefaultConfig(context.Background(),
		awsconfig.WithRegion("us-east-1"),
		awsconfig.WithCredentialsProvider(credentials.NewStaticCredentialsProvider("test", "test", "")),
	)
	if err != nil {
		t.Fatalf("load aws config: %v", err)
	}

	return rds.NewFromConfig(cfg, func(o *rds.Options) { o.BaseEndpoint = aws.String(url) })
}

func createDBInstance(t *testing.T, client *rds.Client, id string) {
	t.Helper()

	if _, err := client.CreateDBInstance(t.Context(), &rds.CreateDBInstanceInput{
		DBInstanceIdentifier: aws.String(id),
		Engine:               aws.String("postgres"),
		DBInstanceClass:      aws.String("db.t3.micro"),
		AllocatedStorage:     aws.Int32(20),
		MasterUsername:       aws.String("appuser"),
		MasterUserPassword:   aws.String("app-secret-pw"),
	}); err != nil {
		t.Fatalf("CreateDBInstance %s: %v", id, err)
	}
}

// A reset keeps the engines and empties them: ResetEngine runs once on each
// engine a reset empties (not on storage), nothing is closed, and a create
// after the reset reaches the engine through the fresh set's view.
func TestResetCallsResetEngine(t *testing.T) {
	var rec enginetest.Recorder

	app := newTestApp(t, Config{
		Providers: []string{"aws"},
		Host:      "127.0.0.1",
		Ports:     map[string]string{"aws": "0"},
		Admin:     true,
		Engines: Engines{
			Database: rec.Database(), Cache: rec.Cache(), Function: rec.Function(),
			Compute: rec.Compute(), Container: rec.Container(), Storage: rec.Storage(),
		},
	})

	srv := httptest.NewServer(app.handlerFor(app.backends["aws"], nil))
	defer srv.Close()

	client := rdsClientFor(t, srv.URL)
	createDBInstance(t, client, "before-reset")

	if n := rec.Count("database.Provision"); n != 1 {
		t.Fatalf("Provision called %d times before the reset, want 1", n)
	}

	req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, srv.URL+"/_cloudemu/reset", nil)
	if err != nil {
		t.Fatal(err)
	}

	resp, err := srv.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}

	_, _ = io.Copy(io.Discard, resp.Body)
	resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		t.Fatalf("reset status = %d, want 200", resp.StatusCode)
	}

	for _, kind := range []string{"database", "cache", "function", "compute", "container"} {
		if n := rec.Count(kind + ".ResetEngine"); n != 1 {
			t.Errorf("%s.ResetEngine called %d times by the reset, want 1", kind, n)
		}

		if n := rec.Count(kind + ".Close"); n != 0 {
			t.Errorf("%s.Close called %d times by the reset, want 0", kind, n)
		}
	}

	if n := rec.Count("storage.ResetEngine"); n != 0 {
		t.Errorf("storage.ResetEngine called %d times, want 0: object records point at its bytes", n)
	}

	createDBInstance(t, client, "after-reset")

	if n := rec.Count("database.Provision"); n != 2 {
		t.Fatalf("Provision called %d times in all, want 2: the create after the reset did not reach the engine", n)
	}
}
