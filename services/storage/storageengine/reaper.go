package storageengine

import (
	"context"
	"slices"
	"sync"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/memstore"
)

// Reaper is a StorageEngine that keeps deleted bytes for as long as a saved
// state may name them. While someone holds it, Delete only notes the reference;
// the bytes go when the last Hold from before the delete is released.
type Reaper struct {
	config.StorageEngine

	mu      sync.Mutex
	clock   uint64 // counts holds and deletes, to order them
	holds   []uint64
	retired map[config.StorageRef]uint64
}

// NewReaper returns a Reaper for engine.
func NewReaper(engine config.StorageEngine) *Reaper {
	return &Reaper{StorageEngine: engine, retired: map[config.StorageRef]uint64{}}
}

// Delete removes the bytes at ref, now or when no hold needs them any more.
func (r *Reaper) Delete(ctx context.Context, ref config.StorageRef) error {
	r.mu.Lock()

	if len(r.holds) > 0 {
		r.clock++
		r.retired[ref] = r.clock
		r.mu.Unlock()

		return nil
	}

	r.mu.Unlock()

	return r.StorageEngine.Delete(ctx, ref)
}

// Hold keeps every reference that is in use now until release is called. Take
// it before the state that names the references can change.
func (r *Reaper) Hold() (release func(context.Context)) {
	r.mu.Lock()
	defer r.mu.Unlock()

	r.clock++
	at := r.clock
	r.holds = append(r.holds, at)

	return func(ctx context.Context) { r.release(ctx, at) }
}

// release ends the hold taken at and removes the bytes nobody needs now. A
// failure is ignored, as in Retire. A second call does nothing.
func (r *Reaper) release(ctx context.Context, at uint64) {
	for _, ref := range r.endHold(at) {
		_ = r.StorageEngine.Delete(ctx, ref)
	}
}

func (r *Reaper) endHold(at uint64) (free []config.StorageRef) {
	r.mu.Lock()
	defer r.mu.Unlock()

	i := slices.Index(r.holds, at)
	if i < 0 {
		return nil
	}

	r.holds = slices.Delete(r.holds, i, i+1)

	for ref, deleted := range r.retired {
		// holds is in order, so the first is the oldest.
		if len(r.holds) == 0 || deleted < r.holds[0] {
			free = append(free, ref)
			delete(r.retired, ref)
		}
	}

	return free
}

// Restored says that the records of a restored state use refs again, so a
// delete from before the restore no longer counts. The caller holds the state
// they come from.
func (r *Reaper) Restored(refs []memstore.StoredRef) {
	r.mu.Lock()
	defer r.mu.Unlock()

	for _, ref := range refs {
		delete(r.retired, config.StorageRef(ref))
	}
}
