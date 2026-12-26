package firestore_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	gcpfirestore "cloud.google.com/go/firestore"
	"google.golang.org/grpc/codes"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
	gcpprovider "github.com/stackshy/cloudemu/v2/providers/gcp"
	gcpserver "github.com/stackshy/cloudemu/v2/server/gcp"
)

// TestTransactionAbortedAfterRestore restores the provider while a transaction
// is open. Its commit fails like that of an expired transaction and writes
// nothing, and running the transaction again succeeds.
func TestTransactionAbortedAfterRestore(t *testing.T) {
	ctx := context.Background()
	p := cloudemu.NewGCP()
	ts := httptest.NewServer(gcpserver.New(gcpserver.Drivers{Firestore: p.Firestore}))
	t.Cleanup(ts.Close)

	client := newRESTClientForProject(t, ts, "par")
	doc := client.Doc("c/counter")

	if _, err := doc.Set(ctx, map[string]any{"n": 1}); err != nil {
		t.Fatalf("seed: %v", err)
	}

	restore := func() {
		seg, err := snapshottest.Take(ctx, p.Firestore, snapshot.Options{})
		if err != nil {
			t.Fatalf("snapshot: %v", err)
		}

		if err := p.Firestore.Restore(ctx, seg); err != nil {
			t.Fatalf("restore: %v", err)
		}
	}

	add := func(during func()) error {
		return client.RunTransaction(ctx, func(_ context.Context, tx *gcpfirestore.Transaction) error {
			snap, err := tx.Get(doc)
			if err != nil {
				return err
			}

			during()

			return tx.Set(doc, map[string]any{"n": snap.Data()["n"].(int64) + 1})
		})
	}

	if err := add(restore); dbSDKCode(err) != codes.InvalidArgument || !strings.Contains(err.Error(), "expired") {
		t.Errorf("commit of a transaction opened before the restore = %v, want the expired transaction error", err)
	}

	if err := add(func() {}); err != nil {
		t.Fatalf("transaction after the restore: %v", err)
	}

	snap, err := doc.Get(ctx)
	if err != nil {
		t.Fatalf("Get: %v", err)
	}

	if got := snap.Data()["n"]; got != int64(2) {
		t.Errorf("n = %v, want 2: only the second transaction may write", got)
	}
}

// TestCommitTimeAdvancesAfterRestore restores into a new server whose clock
// has not moved: its writes still get later times than the restored ones, and
// a read is never older than the document it returns.
func TestCommitTimeAdvancesAfterRestore(t *testing.T) {
	ctx := context.Background()
	at := time.Date(2030, 1, 2, 3, 4, 5, 0, time.UTC)
	src := cloudemu.NewGCP(config.WithClock(config.NewFakeClock(at)))
	dst := cloudemu.NewGCP(config.WithClock(config.NewFakeClock(at)))

	serve := func(p *gcpprovider.Provider) *gcpfirestore.Client {
		ts := httptest.NewServer(gcpserver.New(gcpserver.Drivers{Firestore: p.Firestore, Clock: p.Clock}))
		t.Cleanup(ts.Close)

		return newRESTClientForProject(t, ts, "par")
	}

	before := serve(src)

	var last time.Time

	for n := range 3 {
		res, err := before.Doc("c/d").Set(ctx, map[string]any{"n": n})
		if err != nil {
			t.Fatalf("Set: %v", err)
		}

		last = res.UpdateTime
	}

	seg, err := snapshottest.Take(ctx, src.Firestore, snapshot.Options{})
	if err != nil {
		t.Fatalf("snapshot: %v", err)
	}

	if err := dst.Firestore.Restore(ctx, seg); err != nil {
		t.Fatalf("restore: %v", err)
	}

	after := serve(dst)

	snap, err := after.Doc("c/d").Get(ctx)
	if err != nil {
		t.Fatalf("Get: %v", err)
	}

	if !snap.UpdateTime.Equal(last) || snap.ReadTime.Before(snap.UpdateTime) {
		t.Errorf("restored document updated %v, read at %v; want updated %v and read no earlier", snap.UpdateTime, snap.ReadTime, last)
	}

	res, err := after.Doc("c/d").Set(ctx, map[string]any{"n": 9})
	if err != nil {
		t.Fatalf("Set after restore: %v", err)
	}

	if !res.UpdateTime.After(last) {
		t.Errorf("commit after the restore at %v, want later than %v", res.UpdateTime, last)
	}
}

// TestConcurrentCreateHasOneWinner sends the same createDocument call many
// times at once: one creates the document, the others get ALREADY_EXISTS.
func TestConcurrentCreateHasOneWinner(t *testing.T) {
	ts := newParityServer(t)

	const callers = 16

	for round := range 20 {
		var (
			wg       sync.WaitGroup
			statuses [callers]int
		)

		path := parityDocs + "/c?documentId=d" + strconv.Itoa(round)

		for i := range callers {
			wg.Add(1)

			go func() {
				defer wg.Done()

				statuses[i], _ = rest(t, ts, http.MethodPost, path, `{}`)
			}()
		}

		wg.Wait()

		created := 0

		for _, code := range statuses {
			switch code {
			case http.StatusOK:
				created++
			case http.StatusConflict:
			default:
				t.Errorf("round %d: create = %d, want 200 or 409", round, code)
			}
		}

		if created != 1 {
			t.Fatalf("round %d: %d creates of one document succeeded, want 1", round, created)
		}
	}
}
