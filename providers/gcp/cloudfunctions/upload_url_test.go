package cloudfunctions

import (
	"context"
	"fmt"
	"sync"
	"testing"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
	storagedriver "github.com/stackshy/cloudemu/v2/services/storage/driver"
)

func openUpload(t *testing.T, m *Mock, code string) string {
	t.Helper()

	ctx := context.Background()

	token, err := m.GenerateUploadURL(ctx)
	if err != nil {
		t.Fatalf("GenerateUploadURL: %v", err)
	}

	if code != "" {
		if err := m.PutUpload(ctx, token, []byte(code)); err != nil {
			t.Fatalf("PutUpload: %v", err)
		}
	}

	return token
}

func wantUpload(t *testing.T, m *Mock, token, want string) {
	t.Helper()

	got, err := m.TakeUpload(context.Background(), token)
	if want == "" {
		// Nothing to deploy: the slot is unknown, used or empty.
		if len(got) != 0 || !cerrors.IsInvalidArgument(err) {
			t.Errorf("TakeUpload = %q, %v, want InvalidArgument", got, err)
		}

		return
	}

	if err != nil || string(got) != want {
		t.Errorf("TakeUpload = %q, %v, want %q", got, err, want)
	}
}

func TestUploadURLTakenOnce(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()
	token := openUpload(t, m, "first")

	if err := m.PutUpload(ctx, token, []byte("second")); err != nil {
		t.Fatalf("second PutUpload: %v", err)
	}

	wantUpload(t, m, token, "second")
	wantUpload(t, m, token, "")

	if err := m.PutUpload(ctx, token, []byte("late")); !cerrors.IsNotFound(err) {
		t.Errorf("PutUpload to a used token = %v, want NotFound", err)
	}
}

// TestUploadURLCapAndSnapshot opens one slot more than the cap and restores
// the rest: the oldest is gone, every other token still works.
func TestUploadURLCapAndSnapshot(t *testing.T) {
	ctx := context.Background()
	src := newTestMock()
	evicted := openUpload(t, src, "evicted")
	pending := openUpload(t, src, "")

	tokens := make([]string, maxSourceUploads-1)
	for i := range tokens {
		tokens[i] = openUpload(t, src, fmt.Sprintf("zip %d", i))
	}

	for name, bodies := range map[string]bool{"with bodies": true, "metadata only": false} {
		t.Run(name, func(t *testing.T) {
			seg, err := snapshottest.Take(ctx, src, snapshot.Options{IncludeBodies: bodies})
			if err != nil {
				t.Fatalf("snapshot: %v", err)
			}

			dst := newTestMock()
			if err := dst.Restore(ctx, seg); err != nil {
				t.Fatalf("restore: %v", err)
			}

			if err := dst.PutUpload(ctx, evicted, []byte("x")); !cerrors.IsNotFound(err) {
				t.Errorf("PutUpload to the oldest token = %v, want NotFound", err)
			}

			if err := dst.PutUpload(ctx, pending, []byte("late")); err != nil {
				t.Errorf("PutUpload to a pending token: %v", err)
			}

			wantUpload(t, dst, pending, "late")

			for i, token := range tokens {
				want := fmt.Sprintf("zip %d", i)
				if !bodies {
					want = ""
				}

				wantUpload(t, dst, token, want)
			}
		})
	}
}

// TestUploadURLConcurrent takes one upload from many goroutines: one gets it.
func TestUploadURLConcurrent(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()
	token := openUpload(t, m, "zip")

	const callers = 16

	var wg sync.WaitGroup

	got := make([]string, callers)

	for i := range callers {
		wg.Add(1)

		go func() {
			defer wg.Done()

			code, _ := m.TakeUpload(ctx, token)
			got[i] = string(code)

			_, _ = m.GenerateUploadURL(ctx)
			_, _ = snapshottest.Take(ctx, m, snapshot.Options{IncludeBodies: true})
		}()
	}

	wg.Wait()

	n := 0

	for _, code := range got {
		if code == "zip" {
			n++
		}
	}

	if n != 1 {
		t.Errorf("%d callers got the upload, want 1", n)
	}
}

// TestObjectStoreNeedsTheCheckedWrite: a wrapper with only the unchecked
// PutObject could write an upload into the bucket of another project.
func TestObjectStoreNeedsTheCheckedWrite(t *testing.T) {
	type unchecked interface {
		GetObject(ctx context.Context, bucket, key string) (*storagedriver.Object, error)
		CreateBucket(ctx context.Context, name string) error
		PutObject(ctx context.Context, bucket, key string, data []byte, contentType string, metadata map[string]string) error
	}

	if _, ok := any(struct{ unchecked }{}).(ObjectStore); ok {
		t.Error("a store without PutObjectInProject is accepted as an ObjectStore")
	}
}
