package serverkit

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/stackshy/cloudemu/v2/persist/persisttest"
)

const (
	carriedRounds = 20
	carriedBucket = "gcp-carried"
)

// TestCarriedStateRace: writes, the flusher, admin restores and resets run
// together on a server that keeps the saved state of GCP without running it.
// Every state on disk is whole, and GCP has its bucket when it runs again.
func TestCarriedStateRace(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.json")
	ctx := t.Context()

	both := newTestApp(t, *carriedConfig(path, "aws", "gcp"))
	if err := errors.Join(both.backend("gcp").Seed.Storage.CreateBucket(ctx, carriedBucket),
		both.saveState(ctx, true), both.state.Close()); err != nil {
		t.Fatal(err)
	}

	app := newTestApp(t, *carriedConfig(path, "aws"))
	srv := httptest.NewServer(app.handlerFor(app.backends["aws"], app.seedFor("aws")))
	t.Cleanup(srv.Close)

	bundle, err := bundleOf(app)
	if err != nil {
		t.Fatal(err)
	}

	app.flusher.Start()

	work, stop := context.WithCancel(ctx)
	defer stop()

	var writers, admins sync.WaitGroup

	writers.Go(func() {
		c := awsClientsFor(srv.URL)
		for n := 0; work.Err() == nil; n++ {
			if err := writeOnce(ctx, c, fmt.Sprintf("carried-%d", n)); err != nil {
				t.Errorf("write %d: %v", n, err)

				return
			}
		}
	})

	for _, call := range []struct {
		path string
		body []byte
	}{{"snapshot", bundle}, {"reset", nil}} {
		admins.Go(func() {
			for range carriedRounds {
				if code, body := postAdmin(t, srv, call.path, call.body); code != http.StatusOK {
					t.Errorf("%s = %d %s", call.path, code, body)

					return
				}
			}
		})
	}

	admins.Wait()
	stop()
	writers.Wait()

	if err := errors.Join(app.flusher.Stop(ctx), app.state.Close()); err != nil {
		t.Fatal(err)
	}

	if _, err := persisttest.ReadState(path); err != nil {
		t.Fatalf("saved state: %v", err)
	}

	again := newTestApp(t, *carriedConfig(path, "aws", "gcp"))

	buckets, err := again.backend("gcp").Seed.Storage.ListBuckets(ctx)
	if err != nil || len(buckets) != 1 || buckets[0].Name != carriedBucket {
		t.Fatalf("GCS buckets once GCP runs again = %v (%v), want %s", buckets, err, carriedBucket)
	}
}

// carriedConfig saves to path every few milliseconds.
func carriedConfig(path string, providers ...string) *Config {
	cfg := &Config{
		Providers: providers, Host: "127.0.0.1", Ports: map[string]string{}, Admin: true, Quiet: true, Out: io.Discard,
		Persist: true, StateFile: path, PersistStrategy: StrategyScheduled, PersistInterval: 5 * time.Millisecond,
	}

	for _, p := range providers {
		cfg.Ports[p] = "0"
	}

	return cfg
}
