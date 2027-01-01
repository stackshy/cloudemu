package gcs

import (
	"bytes"
	"context"
	"reflect"
	"sync"
	"testing"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
	"github.com/stackshy/cloudemu/v2/services/storage/driver"
)

func newClockMock(t *testing.T) (*Mock, *config.FakeClock) {
	clk := config.NewFakeClock(time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC))

	m := New(config.NewOptions(config.WithClock(clk)))
	requireNoError(t, m.CreateBucket(t.Context(), "bkt"))
	return m, clk
}

func resumableTarget() *driver.ResumableUpload {
	none := int64(0)

	return &driver.ResumableUpload{
		Bucket: "bkt", Key: "big", ContentType: "text/plain", Metadata: map[string]string{"owner": "rt"},
		Attrs:        driver.GCSObjectAttrs{CacheControl: "no-store", ACLJSON: []byte(`[]`)},
		Precondition: driver.GCSPrecondition{IfGenerationMatch: &none},
	}
}

func startResumable(t *testing.T, m *Mock) string {
	t.Helper()

	id, err := m.StartResumableUpload(context.Background(), resumableTarget())
	if err != nil {
		t.Fatalf("StartResumableUpload: %v", err)
	}

	return id
}

func appendResumable(t *testing.T, m *Mock, id string, offset int64, data string, want int64) {
	t.Helper()

	got, err := m.AppendResumableUpload(context.Background(), id, offset, []byte(data))
	if err != nil || got != want {
		t.Fatalf("append at %d = %d, %v; want %d stored", offset, got, err, want)
	}
}

// TestResumableUploadParts: only data that continues what the session holds is
// kept, the target is the provider's own copy, and a session is used once.
func TestResumableUploadParts(t *testing.T) {
	ctx := context.Background()
	m, _ := newClockMock(t)

	target := resumableTarget()

	id, err := m.StartResumableUpload(ctx, target)
	if err != nil {
		t.Fatal(err)
	}

	target.Metadata["owner"], *target.Precondition.IfGenerationMatch = "changed", 9

	appendResumable(t, m, id, 0, "abc", 3)
	appendResumable(t, m, id, 0, "abc", 3)  // sent again
	appendResumable(t, m, id, 1, "XYZ", 3)  // overlapping
	appendResumable(t, m, id, 10, "zzz", 3) // after a gap
	appendResumable(t, m, id, 0, "", 3)     // asks for the status
	appendResumable(t, m, id, 3, "def", 6)

	got, data, err := m.TakeResumableUpload(ctx, id)
	if err != nil || string(data) != "abcdef" || !reflect.DeepEqual(got, resumableTarget()) {
		t.Fatalf("take = %+v, %q, %v", got, data, err)
	}

	canceled := startResumable(t, m)
	if err := m.CancelResumableUpload(ctx, canceled); err != nil {
		t.Fatalf("cancel: %v", err)
	}

	for _, id := range []string{id, canceled, "unknown"} {
		wantNoSession(t, m, id)
	}
}

func wantNoSession(t *testing.T, m *Mock, id string) {
	t.Helper()

	ctx := context.Background()
	_, appendErr := m.AppendResumableUpload(ctx, id, 0, []byte("x"))
	_, _, takeErr := m.TakeResumableUpload(ctx, id)

	for op, err := range map[string]error{"append": appendErr, "take": takeErr, "cancel": m.CancelResumableUpload(ctx, id)} {
		if !cerrors.IsNotFound(err) {
			t.Errorf("%s on closed session %q = %v, want NotFound", op, id, err)
		}
	}
}

// TestResumableUploadExpiry: a session works for 7 days from its start, also
// after a restore, and the next start drops it.
func TestResumableUploadExpiry(t *testing.T) {
	ctx := context.Background()
	src, srcClock := newClockMock(t)
	id := startResumable(t, src)

	srcClock.Advance(7*24*time.Hour - time.Second)
	appendResumable(t, src, id, 0, "abc", 3)

	seg, err := snapshottest.Take(ctx, src, snapshot.Options{IncludeBodies: true})
	if err != nil {
		t.Fatal(err)
	}

	dst, dstClock := newClockMock(t)
	dstClock.Set(srcClock.Now())

	if err := dst.Restore(ctx, seg); err != nil {
		t.Fatal(err)
	}

	appendResumable(t, dst, id, 3, "def", 6)

	dstClock.Advance(time.Second)
	wantNoSession(t, dst, id)

	srcClock.Advance(time.Second)
	startResumable(t, src)

	if n := len(src.resumables.sessions); n != 1 {
		t.Errorf("%d sessions are kept after one of two expired, want 1", n)
	}
}

// TestResumableUploadSnapshot: a restored session holds its target and bytes;
// without bodies it holds none and takes them again from the start.
func TestResumableUploadSnapshot(t *testing.T) {
	ctx := context.Background()
	src, _ := newClockMock(t)
	id := startResumable(t, src)
	appendResumable(t, src, id, 0, "abc", 3)

	for name, tc := range map[string]struct {
		opts snapshot.Options
		held int64
		want string
	}{
		"with bodies":   {snapshot.Options{IncludeBodies: true}, 3, "abcdef"},
		"metadata only": {snapshot.Options{}, 0, "def"},
	} {
		t.Run(name, func(t *testing.T) {
			seg, err := snapshottest.Take(ctx, src, tc.opts)
			if err != nil {
				t.Fatal(err)
			}

			dst, _ := newClockMock(t)
			if err := dst.Restore(ctx, seg); err != nil {
				t.Fatal(err)
			}

			appendResumable(t, dst, id, tc.held, "def", tc.held+3)

			got, data, err := dst.TakeResumableUpload(ctx, id)
			if err != nil || string(data) != tc.want || !reflect.DeepEqual(got, resumableTarget()) {
				t.Fatalf("take = %+v, %q, %v; want %q", got, data, err, tc.want)
			}
		})
	}
}

// TestResumableUploadConcurrent runs whole uploads while snapshots are taken.
// It is for -race.
func TestResumableUploadConcurrent(t *testing.T) {
	ctx := context.Background()
	m, _ := newClockMock(t)
	part := bytes.Repeat([]byte("x"), 1000)

	var wg sync.WaitGroup

	for range 8 {
		wg.Go(func() {
			id, err := m.StartResumableUpload(ctx, resumableTarget())
			if err != nil {
				t.Errorf("start: %v", err)

				return
			}

			for i := range int64(20) {
				if _, err := m.AppendResumableUpload(ctx, id, i*int64(len(part)), part); err != nil {
					t.Errorf("append: %v", err)
				}

				if _, err := snapshottest.Take(ctx, m, snapshot.Options{IncludeBodies: true}); err != nil {
					t.Errorf("snapshot: %v", err)
				}
			}

			if _, data, err := m.TakeResumableUpload(ctx, id); err != nil || len(data) != 20*len(part) {
				t.Errorf("take = %d bytes, %v", len(data), err)
			}
		})
	}

	wg.Wait()
}

func TestResumableUploadChecksTargetAndRange(t *testing.T) {
	ctx := t.Context()
	m := newTestMock()
	target := resumableTarget()
	id, err := m.StartResumableUpload(ctx, target)
	if !cerrors.IsNotFound(err) || id != "" || len(m.resumables.sessions) != 0 {
		t.Fatalf("missing bucket opened session %q, err %v", id, err)
	}
	requireNoError(t, m.CreateBucket(ctx, target.Bucket))
	id = startResumable(t, m)
	appendResumable(t, m, id, 0, "abc", 3)
	for _, bad := range []driver.GCSUploadChunk{
		{Start: 3, End: 6, Total: 7}, // short body
		{Start: 3, End: 5, Total: 5}, // past the total
		{Start: -1, End: 1, Total: 3},
	} {
		_, err = m.AppendResumableChunk(ctx, id, &bad, []byte("bad"))
		requireCode(t, err, cerrors.InvalidArgument)
	}
	// Ignore the two bytes already held and append just the new suffix.
	result, err := m.AppendResumableChunk(ctx, id, &driver.GCSUploadChunk{Start: 1, End: 4, Total: 5}, []byte("XXde"))
	requireNoError(t, err)
	if result.Target == nil || string(result.Data) != "abcde" {
		t.Fatalf("completed upload = %+v", result)
	}
	wantNoSession(t, m, id)
}

func TestResumableDeferredTakeSnapshot(t *testing.T) {
	ctx := t.Context()
	src, _ := newClockMock(t)
	id := startResumable(t, src)
	chunk := &driver.GCSUploadChunk{End: 2, Total: 3, DeferTake: true}
	progress, err := src.AppendResumableChunk(ctx, id, chunk, []byte("abc"))
	requireNoError(t, err)
	if !progress.Complete || progress.Target != nil || progress.Data != nil {
		t.Fatalf("unexpected progress before take: %+v", progress)
	}

	for _, bodies := range []bool{true, false} {
		seg, err := snapshottest.Take(ctx, src, snapshot.Options{IncludeBodies: bodies})
		requireNoError(t, err)
		dst, _ := newClockMock(t)
		requireNoError(t, dst.Restore(ctx, seg))
		if bodies {
			// A concurrent append cannot change the bytes after the last chunk.
			_, err = dst.AppendResumableUpload(ctx, id, 3, []byte("extra"))
			requireCode(t, err, cerrors.NotFound)
		} else {
			appendResumable(t, dst, id, 0, "abc", 3)
		}

		_, data, err := dst.TakeResumableUpload(ctx, id)
		requireNoError(t, err)
		if string(data) != "abc" {
			t.Fatalf("include bodies %v: got %q", bodies, data)
		}
		wantNoSession(t, dst, id)
	}
}
