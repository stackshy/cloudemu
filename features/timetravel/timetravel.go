// Package timetravel adds named in-memory snapshots to a running emulator.
//
// It holds a registry of name -> persist.Capture. On top of a plain
// save and restore it offers:
//
//   - Rewind: restore live emulator state to a named snapshot (undo).
//   - Fork:   store a snapshot under a second name, so a "what-if" branch can
//     be explored (rewind to it, mutate, re-save it) without disturbing the
//     branch it was forked from or any other branch.
//   - Save/List/Delete: manage the named snapshots by label.
//
// The registry reaches the state only through two funcs and never touches a
// provider mock. A stored capture never changes, so forks share one, and it
// shares the object bodies with the live state. Everything stays in memory, and
// timestamps come from a config.Clock so tests observe fixed times.
package timetravel

import (
	"context"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"sync"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/persist"
)

// maxNameLen bounds a snapshot label.
const maxNameLen = 64

// nameRE matches an acceptable snapshot label: 1-64 chars of [A-Za-z0-9._-].
// The bare "." and ".." are rejected separately so a label can never be a
// path-traversal token if a caller ever persists it to disk.
var nameRE = regexp.MustCompile(`^[A-Za-z0-9._-]{1,` + strconv.Itoa(maxNameLen) + `}$`)

// CaptureFunc returns the whole-emulator live state. The Registry keeps it and
// nobody may change it later.
type CaptureFunc func() (*persist.Capture, error)

// RestoreFunc replaces the whole-emulator live state with one that Registry
// stored, and does not change it. warnings are what went wrong with the
// replaced state; an error means nothing changed.
type RestoreFunc func(state *persist.Capture) (warnings []string, err error)

// shared is a capture that forks and running rewinds have in common. It is
// released when the last of them is done with it.
type shared struct {
	*persist.Capture

	uses int // guarded by Registry.mu
}

// entry is one stored named snapshot.
type entry struct {
	state      *shared
	createdAt  time.Time
	forkedFrom string
}

// Info describes a stored snapshot. Size is the bytes of its encoded state and
// object bodies.
type Info struct {
	Name       string    `json:"name"`
	CreatedAt  time.Time `json:"createdAt"`
	ForkedFrom string    `json:"forkedFrom,omitempty"`
	Providers  []string  `json:"providers,omitempty"`
	Size       int       `json:"size"`
}

// Registry is a thread-safe store of named emulator snapshots supporting
// save/list/delete plus rewind and fork.
type Registry struct {
	clock   config.Clock
	capture CaptureFunc
	restore RestoreFunc

	mu      sync.RWMutex
	entries map[string]*entry
}

// New builds a registry that captures and restores live state through the given
// funcs. clock gives the time of each snapshot.
func New(clock config.Clock, capture CaptureFunc, restore RestoreFunc) *Registry {
	return &Registry{
		clock:   clock,
		capture: capture,
		restore: restore,
		entries: map[string]*entry{},
	}
}

// Save captures current live state and stores it under name, overwriting any
// existing snapshot with that name (so a branch can be re-saved after a rewind
// and mutation). An error of the CaptureFunc, such as a *snapshot.BusyError, is
// wrapped and nothing is stored.
func (r *Registry) Save(name string) error {
	if !validName(name) {
		return errInvalidName(name)
	}

	state, err := r.capture()
	if err != nil {
		return fmt.Errorf("capture state: %w", err)
	}

	r.mu.Lock()
	old := r.entries[name]
	r.entries[name] = &entry{state: &shared{Capture: state, uses: 1}, createdAt: r.clock.Now()}
	r.mu.Unlock()

	if old != nil {
		r.done(old.state)
	}

	return nil
}

// Rewind restores live state to the snapshot stored under name and returns the
// warnings of the RestoreFunc.
func (r *Registry) Rewind(name string) (warnings []string, err error) {
	r.mu.Lock()
	e, ok := r.entries[name]

	if ok {
		e.state.uses++
	}
	r.mu.Unlock()

	if !ok {
		return nil, errNotFound(name)
	}

	defer r.done(e.state)

	warnings, err = r.restore(e.state.Capture)
	if err != nil {
		return nil, fmt.Errorf("restore state: %w", err)
	}

	return warnings, nil
}

// Fork stores the snapshot from under a second name, to. Rewinding to and
// re-saving either branch never affects the other. It fails if to already exists, so an
// existing branch is never silently clobbered.
func (r *Registry) Fork(from, to string) error {
	if !validName(to) {
		return errInvalidName(to)
	}

	r.mu.Lock()
	defer r.mu.Unlock()

	src, ok := r.entries[from]
	if !ok {
		return errNotFound(from)
	}

	if _, exists := r.entries[to]; exists {
		return cerrors.Newf(cerrors.AlreadyExists, "snapshot %q already exists", to)
	}

	src.state.uses++
	r.entries[to] = &entry{state: src.state, createdAt: r.clock.Now(), forkedFrom: from}

	return nil
}

// Delete removes the snapshot stored under name.
func (r *Registry) Delete(name string) error {
	r.mu.Lock()
	e, ok := r.entries[name]
	delete(r.entries, name)
	r.mu.Unlock()

	if !ok {
		return errNotFound(name)
	}

	r.done(e.state)

	return nil
}

// done ends one use of s. The release is engine work, so it runs outside the
// lock.
func (r *Registry) done(s *shared) {
	r.mu.Lock()
	s.uses--
	last := s.uses == 0
	r.mu.Unlock()

	if last && s.Release != nil {
		s.Release(context.Background())
	}
}

// List returns the stored snapshots ordered by name.
func (r *Registry) List() []Info {
	r.mu.RLock()
	defer r.mu.RUnlock()

	out := make([]Info, 0, len(r.entries))
	for name, e := range r.entries {
		out = append(out, Info{
			Name:       name,
			CreatedAt:  e.createdAt,
			ForkedFrom: e.forkedFrom,
			Providers:  slices.Sorted(maps.Keys(e.state.Providers)),
			Size:       e.state.Size(),
		})
	}

	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })

	return out
}

func validName(name string) bool {
	return name != "." && name != ".." && nameRE.MatchString(name)
}

func errNotFound(name string) error {
	return cerrors.Newf(cerrors.NotFound, "snapshot %q not found", name)
}

func errInvalidName(name string) error {
	return cerrors.Newf(cerrors.InvalidArgument,
		"invalid snapshot name %q: 1-%d chars of [A-Za-z0-9._-], excluding . and ..", name, maxNameLen)
}
