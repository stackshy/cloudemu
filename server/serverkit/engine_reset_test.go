package serverkit

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	awsconfig "github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/rds"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/enginetest"
	"github.com/stackshy/cloudemu/v2/internal/servetest"
)

// keptDatabases is a DatabaseEngine that holds the ids it provisioned until
// ResetEngine drops them. Provision of the id slow waits for release.
type keptDatabases struct {
	slow    string
	entered chan struct{}
	release chan struct{}

	mu     sync.Mutex
	ids    map[string]bool
	resets int
}

func newKeptDatabases(slow string) *keptDatabases {
	return &keptDatabases{slow: slow, entered: make(chan struct{}), release: make(chan struct{}), ids: map[string]bool{}}
}

func (e *keptDatabases) Provision(_ context.Context, req config.ProvisionRequest) (config.ProvisionResult, error) {
	if req.InstanceID == e.slow {
		close(e.entered)
		<-e.release
	}

	e.mu.Lock()
	defer e.mu.Unlock()

	e.ids[req.InstanceID] = true

	return config.ProvisionResult{Host: "127.0.0.1", Port: 5432}, nil
}

func (e *keptDatabases) Deprovision(_ context.Context, id string) error {
	e.mu.Lock()
	defer e.mu.Unlock()

	delete(e.ids, id)

	return nil
}

func (e *keptDatabases) ResetEngine(context.Context) error {
	e.mu.Lock()
	defer e.mu.Unlock()

	clear(e.ids)
	e.resets++

	return nil
}

func (e *keptDatabases) resetCount() int {
	e.mu.Lock()
	defer e.mu.Unlock()

	return e.resets
}

func (e *keptDatabases) holds(id string) bool {
	e.mu.Lock()
	defer e.mu.Unlock()

	return e.ids[id]
}

var errDatabaseDropped = errors.New("CreateDBInstance(fresh) succeeded on the new set, but the reset then dropped its database")

// TestResetKeepsDatabasesOfFreshSet: a reset waits for an engine call of the
// old set before it empties the engine. A database created in that time is
// not lost: the create waits until the reset is done.
func TestResetKeepsDatabasesOfFreshSet(t *testing.T) {
	engine := newKeptDatabases("old")
	app := newTestApp(t, Config{
		Providers: []string{"aws"}, Host: "127.0.0.1", Ports: map[string]string{"aws": "0"}, Admin: true,
		Engines: Engines{Database: engine},
	})

	srv := httptest.NewServer(app.handlerFor(app.backends["aws"], nil))
	defer srv.Close()

	client := rdsClientFor(t, srv.URL)

	var wg sync.WaitGroup

	wg.Go(func() { createDBInstance(t, client, "old") })
	<-engine.entered

	wg.Go(func() {
		if code, body := postAdmin(t, srv, "reset", nil); code != http.StatusOK {
			t.Errorf("reset = %d %s, want 200", code, body)
		}
	})
	time.Sleep(200 * time.Millisecond) // the reset now waits for the old call

	created := make(chan struct{})

	wg.Go(func() {
		defer close(created)

		createDBInstance(t, client, "fresh")
	})

	select {
	case <-created:
	case <-time.After(200 * time.Millisecond):
	}

	close(engine.release)
	wg.Wait()

	servetest.Expect(t, nil, "fresh database", func() error {
		if !engine.holds("fresh") {
			return errDatabaseDropped
		}

		return nil
	})

	out, err := client.DescribeDBInstances(t.Context(), &rds.DescribeDBInstancesInput{})
	if err != nil || len(out.DBInstances) != 1 || aws.ToString(out.DBInstances[0].DBInstanceIdentifier) != "fresh" {
		t.Fatalf("instances after the reset = %+v, %v; want only fresh", out, err)
	}
}

// postAdmin posts body to a /_cloudemu endpoint of srv.
func postAdmin(t *testing.T, srv *httptest.Server, endpoint string, body []byte) (status int, answer string) {
	t.Helper()

	req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, srv.URL+"/_cloudemu/"+endpoint, bytes.NewReader(body))
	if err != nil {
		t.Error(err)

		return 0, ""
	}

	resp, err := srv.Client().Do(req)
	if err != nil {
		t.Error(err)

		return 0, ""
	}
	defer resp.Body.Close()

	b, _ := io.ReadAll(resp.Body)

	return resp.StatusCode, string(b)
}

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
		t.Errorf("CreateDBInstance %s: %v", id, err)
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
