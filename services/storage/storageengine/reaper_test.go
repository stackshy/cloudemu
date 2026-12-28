package storageengine_test

import (
	"testing"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/enginetest"
	"github.com/stackshy/cloudemu/v2/internal/memstore"
	"github.com/stackshy/cloudemu/v2/services/storage/storageengine"
)

func store(t *testing.T, engine config.StorageEngine, data string) memstore.Body {
	t.Helper()

	body, err := storageengine.Store(t.Context(), engine, config.StorageObject{Namespace: "n", Bucket: "b", Key: "k", Data: []byte(data)})
	if err != nil {
		t.Fatalf("Store: %v", err)
	}

	return body
}

func wantLoad(t *testing.T, engine config.StorageEngine, b memstore.Body, want string) {
	t.Helper()

	got, err := storageengine.Load(t.Context(), engine, b)
	if err != nil || string(got) != want {
		t.Fatalf("Load = %q, %v, want %q", got, err, want)
	}
}

func wantRefs(t *testing.T, disk *enginetest.Storage, want int) {
	t.Helper()

	if refs := disk.Refs(); len(refs) != want {
		t.Fatalf("the engine holds %v, want %d references", refs, want)
	}
}

// TestGuardReferenceNeverOverwritten: writing a key again leaves the bytes of
// the write before it alone, so a saved state that names them stays readable.
func TestGuardReferenceNeverOverwritten(t *testing.T) {
	disk := new(enginetest.Recorder).Storage()

	first := store(t, disk, "one")
	second := store(t, disk, "two")

	copied, err := storageengine.Copy(t.Context(), disk, config.StorageRef{Namespace: "n", Bucket: "b", Key: "k"}, first)
	if err != nil {
		t.Fatalf("Copy: %v", err)
	}

	wantRefs(t, disk, 3)
	wantLoad(t, disk, first, "one")
	wantLoad(t, disk, second, "two")
	wantLoad(t, disk, copied, "one")
}

func TestReaperDeletesAfterLastHold(t *testing.T) {
	disk := new(enginetest.Recorder).Storage()
	r := storageengine.NewReaper(disk)
	body := store(t, r, "one")

	saved := r.Hold()
	checkpoint := r.Hold()

	storageengine.Retire(t.Context(), r, body)
	wantLoad(t, r, body, "one")

	later := r.Hold()

	saved(t.Context())
	saved(t.Context())
	wantLoad(t, r, body, "one")

	checkpoint(t.Context())
	wantRefs(t, disk, 0)

	later(t.Context())

	unheld := store(t, r, "two")
	storageengine.Retire(t.Context(), r, unheld)
	wantRefs(t, disk, 0)
}

func TestReaperKeepsRestoredBytes(t *testing.T) {
	disk := new(enginetest.Recorder).Storage()
	r := storageengine.NewReaper(disk)
	body := store(t, r, "one")

	release := r.Hold()

	storageengine.Retire(t.Context(), r, body)

	ref, ok := body.Stored()
	if !ok {
		t.Fatal("the body is not stored")
	}

	r.Restored([]memstore.StoredRef{ref})
	release(t.Context())
	wantLoad(t, disk, body, "one")
}

func TestReadFollowsAnOverwrite(t *testing.T) {
	disk := new(enginetest.Recorder).Storage()
	old, cur := store(t, disk, "one"), store(t, disk, "two")
	storageengine.Retire(t.Context(), disk, old)

	calls := 0
	_, data, err := storageengine.Read(t.Context(), disk, func() (int, memstore.Body, error) {
		calls++
		if calls == 1 {
			return calls, old, nil
		}

		return calls, cur, nil
	})

	if err != nil || string(data) != "two" {
		t.Fatalf("Read = %q, %v, want the bytes of the new record", data, err)
	}
}
