package serverkit

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/sfn"
	"github.com/aws/aws-sdk-go-v2/service/sqs"

	"github.com/stackshy/cloudemu/v2/internal/sdkconfig"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/server/wire"
)

// promptStop is how long a stop may take that no open request holds up.
const promptStop = 5 * time.Second

// listening is an App whose listeners run, as in Serve.
type listening struct {
	*App
	servers []listenerServer
	url     string // of the first listener
}

func listen(t *testing.T, cfg *Config, wrap func(http.Handler) http.Handler) *listening {
	t.Helper()

	l := &listening{App: newTestApp(t, *cfg)}

	var err error
	if l.servers, _, err = l.buildServers(); err != nil {
		t.Fatal(err)
	}

	if wrap != nil {
		srv := l.servers[0].(*httpServer).srv
		srv.Handler = wrap(srv.Handler)
	}

	listeners, err := bindListeners(l.servers)
	if err != nil {
		t.Fatal(err)
	}

	serveAll(l.servers, listeners)
	l.url = "http://" + listeners[0].Addr().String()

	return l
}

func stopConfig(t *testing.T, strategy string) *Config {
	t.Helper()

	cfg := persistConfig(filepath.Join(t.TempDir(), "state.json"))
	cfg.PersistStrategy, cfg.PersistInterval = strategy, time.Hour

	return cfg
}

// restarted returns an App that restored what cfg's App saved.
func restarted(t *testing.T, cfg *Config) *App {
	t.Helper()

	return newTestApp(t, *cfg)
}

func bucketNames(t *testing.T, app *App) string {
	t.Helper()

	buckets, err := app.backend("aws").Seed.Storage.ListBuckets(t.Context())
	if err != nil {
		t.Fatal(err)
	}

	names := make([]string, len(buckets))
	for i := range buckets {
		names[i] = buckets[i].Name
	}

	return strings.Join(names, ",")
}

// TestStopSavesAfterRequestsAreCutOff: a request that never ends uses up its
// time. The stop reports it, cuts it off and still saves the state.
func TestStopSavesAfterRequestsAreCutOff(t *testing.T) {
	for _, strategy := range []string{StrategyScheduled, StrategyOnRequest, StrategyOnShutdown} {
		t.Run(strategy, func(t *testing.T) {
			cfg := stopConfig(t, strategy)
			cfg.ShutdownTimeout = 400 * time.Millisecond

			entered, left := make(chan struct{}), make(chan struct{})
			app := listen(t, cfg, func(next http.Handler) http.Handler {
				return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					if r.URL.Path != "/hold" {
						next.ServeHTTP(w, r)

						return
					}

					close(entered)
					<-r.Context().Done()
					close(left)
				})
			})

			if err := app.backend("aws").Seed.Storage.CreateBucket(t.Context(), "keep"); err != nil {
				t.Fatal(err)
			}

			go func() {
				req, _ := http.NewRequestWithContext(t.Context(), http.MethodGet, app.url+"/hold", http.NoBody)
				if resp, err := http.DefaultClient.Do(req); err == nil {
					_ = resp.Body.Close()
				}
			}()

			<-entered

			err := app.shutdown(app.servers)
			if !errors.Is(err, context.DeadlineExceeded) || errors.Is(err, errFinalSave) || !strings.Contains(err.Error(), "aws: requests still open") {
				t.Errorf("shutdown = %v, want only the error about the request that was cut off", err)
			}

			select {
			case <-left:
			case <-time.After(promptStop):
				t.Error("the request was not cut off")
			}

			if got := bucketNames(t, restarted(t, cfg)); got != "keep" {
				t.Errorf("buckets after the restart = %q, want keep", got)
			}
		})
	}
}

// TestStopEndsWaitingRequests: polls and stalled uploads end when the stop
// begins, and a poll answers as if its time was over.
func TestStopEndsWaitingRequests(t *testing.T) {
	ctx := t.Context()

	for name, open := range map[string]func(t *testing.T, app *listening) (wait func() error){
		"sqs": func(t *testing.T, app *listening) func() error {
			c := awsClientsFor(app.url).sqs

			q, err := c.CreateQueue(ctx, &sqs.CreateQueueInput{QueueName: aws.String("q")})
			if err != nil {
				t.Fatal(err)
			}

			return func() error {
				out, err := c.ReceiveMessage(ctx, &sqs.ReceiveMessageInput{QueueUrl: q.QueueUrl, WaitTimeSeconds: 20})
				if err == nil && len(out.Messages) != 0 {
					err = errors.New("got messages")
				}

				return err
			}
		},
		"sfn-activity": func(t *testing.T, app *listening) func() error {
			c := sfn.NewFromConfig(sdkconfig.AWS(app.url, "us-east-1", "test", "test", ""))

			a, err := c.CreateActivity(ctx, &sfn.CreateActivityInput{Name: aws.String("a")})
			if err != nil {
				t.Fatal(err)
			}

			return func() error {
				out, err := c.GetActivityTask(ctx, &sfn.GetActivityTaskInput{ActivityArn: a.ActivityArn})
				if err == nil && aws.ToString(out.TaskToken) != "" {
					err = errors.New("got a task")
				}

				return err
			}
		},
		"stalled-upload": func(t *testing.T, app *listening) func() error {
			if err := app.backend("aws").Seed.Storage.CreateBucket(ctx, "up"); err != nil {
				t.Fatal(err)
			}

			body, client := io.Pipe()
			t.Cleanup(func() { _ = client.Close() })

			go func() { _, _ = client.Write(make([]byte, 1000)) }()

			return func() error {
				req, _ := http.NewRequestWithContext(ctx, http.MethodPut, app.url+"/up/k", body)
				req.ContentLength = 2000

				resp, err := http.DefaultClient.Do(req)
				if err != nil {
					return nil //nolint:nilerr // a closed connection ends the upload too
				}
				defer resp.Body.Close()

				if resp.StatusCode < http.StatusBadRequest {
					return errors.New("half an upload was accepted: " + resp.Status)
				}

				return nil
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			cfg := stopConfig(t, StrategyOnShutdown)

			var arrived atomic.Int64

			app := listen(t, cfg, func(next http.Handler) http.Handler {
				return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					arrived.Add(1)
					next.ServeHTTP(w, r)
				})
			})
			wait := open(t, app)

			if err := app.backend("aws").Seed.Storage.CreateBucket(ctx, "keep"); err != nil {
				t.Fatal(err)
			}

			before := arrived.Load()

			ended := make(chan error, 1)

			var end time.Time

			go func() {
				err := wait()
				end = time.Now()
				ended <- err
			}()

			waitParked(t, app.gate, func() bool { return arrived.Load() > before })

			start := time.Now()

			if err := app.shutdown(app.servers); err != nil {
				t.Errorf("shutdown: %v", err)
			}

			if err := <-ended; err != nil {
				t.Errorf("the open request: %v", err)
			}

			// The final save is not part of it: its time is the disk's.
			if took := end.Sub(start); took > promptStop {
				t.Errorf("the open request ended %s after the stop began", took)
			}

			again := restarted(t, cfg)
			if got := bucketNames(t, again); !strings.Contains(got, "keep") {
				t.Errorf("buckets after the restart = %q, want keep", got)
			}

			if _, err := again.backend("aws").Seed.Storage.HeadObject(ctx, "up", "k"); err == nil {
				t.Error("half an upload was stored")
			}
		})
	}
}

// waitParked waits until the request arrived and its scope came to rest: it
// waits for the client or for work.
func waitParked(t *testing.T, gate *snapshot.Gate, arrived func() bool) {
	t.Helper()

	for deadline := time.Now().Add(promptStop); time.Now().Before(deadline); {
		if arrived() {
			time.Sleep(50 * time.Millisecond) // from the arrival to the wait

			if len(gate.Writers()) == 0 {
				return
			}
		}

		time.Sleep(time.Millisecond)
	}

	t.Fatal("no request waits")
}

// TestDrainTimeoutLeavesTimeForTheSave: open requests get all of the shutdown
// timeout only when no final save follows.
func TestDrainTimeoutLeavesTimeForTheSave(t *testing.T) {
	for _, tc := range []struct {
		strategy    string
		limit, want time.Duration
	}{
		{StrategyScheduled, 0, 6 * time.Second},
		{StrategyOnShutdown, time.Minute, 56 * time.Second},
		{StrategyOnRequest, 2 * time.Second, time.Second},
		{StrategyManual, 0, 10 * time.Second},
		{"", 0, 10 * time.Second},
	} {
		app := &App{cfg: Config{ShutdownTimeout: tc.limit}}
		if tc.strategy != "" {
			app.flusher = &flusher{strategy: tc.strategy}
		}

		if got := app.drainTimeout(); got != tc.want {
			t.Errorf("%q with %s: %s, want %s", tc.strategy, tc.limit, got, tc.want)
		}
	}
}

// TestSlowUploadSurvivesShutdown: an upload that still sends ends normally, and
// the limit on its waits is gone while the handler works on it.
func TestSlowUploadSurvivesShutdown(t *testing.T) {
	shutdown, begin := context.WithCancel(context.Background())
	app := newScopeTestApp(t)
	got := make(chan error, 1)

	srv := httptest.NewUnstartedServer(app.wrapStateScope(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		_, err := io.Copy(io.Discard, r.Body)

		select {
		case <-r.Context().Done():
			err = errors.Join(err, r.Context().Err())
		case <-time.After(uploadIdleLimit + 500*time.Millisecond):
		}

		got <- err
	}), "upload"))
	srv.Config.BaseContext = func(net.Listener) context.Context { return wire.WithShutdown(context.Background(), shutdown) }
	srv.Start()
	t.Cleanup(srv.Close)

	body, client := io.Pipe()

	go func() {
		_, _ = client.Write([]byte("a"))

		begin()

		for range 4 {
			time.Sleep(uploadIdleLimit / 3)

			_, _ = client.Write([]byte("b"))
		}

		_ = client.Close()
	}()

	req, _ := http.NewRequestWithContext(t.Context(), http.MethodPut, srv.URL, body)

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()

	if err := <-got; err != nil {
		t.Errorf("the upload failed: %v", err)
	}
}
