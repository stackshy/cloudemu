// Package persist snapshots cloudemu provider state to disk and restores it, so
// emulated resources survive a stop/start of the standalone server.
//
// Persistence is fully generic and full-surface: it iterates the per-provider
// map of services that implement internal/snapshot.Snapshottable (produced by
// each provider factory's SnapshotServices()), captures each service's
// identity-preserving self-snapshot under ProviderState.Services keyed by
// service name, and restores each one through the same interface. Because
// resource ids and id-string cross-references are serialized as-is, a
// snapshot/restore round-trip is transparent to clients. The on-disk file is
// human-readable, diffable JSON rather than an opaque binary blob, and one
// snapshot format spans AWS, Azure, GCP, and OCI.
package persist

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"syscall"

	"github.com/stackshy/cloudemu/v2/internal/idgen"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
)

// Format names a snapshot document; FormatVersion is the one layout this build
// reads and writes. A file with any other version is refused, never converted:
// there is one reader, for the current layout. Change the layout and bump the
// version (TestGuardFormatBump).
const (
	Format        = "cloudemu-snapshot"
	FormatVersion = 6
)

const dirPerm = 0o755

var (
	// ErrOlderBuild means the document was written by a build before format 6
	// (it carries schemaVersion instead of format). Start fails on it, so the
	// file is kept for the build that wrote it.
	ErrOlderBuild = errors.New("written by an older build")
	// ErrFormat means the document is not a cloudemu snapshot of FormatVersion.
	ErrFormat = errors.New("unsupported snapshot format")

	errUnknownService = errors.New("unknown service")
	errNoTarget       = errors.New("provider is not running")
)

// Services maps a stable service name to the mock that snapshots itself. It is
// what a provider factory's SnapshotServices() returns and what Export/Restore
// iterate.
type Services = map[string]snapshot.Snapshottable

// Snapshot is a multi-cloud, point-in-time capture of provider state, written
// as one JSON document.
type Snapshot struct {
	Format        string                   `json:"format"`
	FormatVersion int                      `json:"formatVersion"`
	Meta          *Meta                    `json:"meta,omitempty"`
	Providers     map[string]ProviderState `json:"providers,omitempty"`

	// Bodies holds the object bodies of every service by digest. Two objects
	// with the same content, in one cloud or two, share one entry.
	Bodies snapshot.BodyTable `json:"bodies,omitempty"`
}

// Meta is optional descriptive header for a named snapshot (the auto
// persist-on-stop file leaves it nil). It lets tooling describe a snapshot
// without restoring it.
type Meta struct {
	Name            string   `json:"name,omitempty"`
	CreatedAt       string   `json:"createdAt,omitempty"`
	CloudemuVersion string   `json:"cloudemuVersion,omitempty"`
	Providers       []string `json:"providers,omitempty"`
}

// ProviderState is a single provider's persisted resources: the per-service
// identity-preserving snapshots keyed by service name.
type ProviderState struct {
	Services map[string]json.RawMessage `json:"services,omitempty"`

	// IDCounter is the shared id counter (internal/idgen) read after the
	// services were captured, so it is at least the suffix of every
	// counter-minted id in Services. Restore moves the counter past it, so a
	// resource created after the restore never reuses a restored id.
	IDCounter uint64 `json:"idCounter,omitempty"`

	// Bodies holds the object bodies of a state from Export. ExportAll leaves
	// it empty: a Snapshot has one table for all its providers.
	Bodies snapshot.BodyTable `json:"bodies,omitempty"`
}

// Options controls what Export captures.
type Options struct {
	// IncludeAssets includes object bodies (e.g. S3 object bytes). When false
	// (the default) the snapshot is metadata-only, which keeps the file small:
	// its objects restore empty, with size 0.
	IncludeAssets bool
}

// ExportAll captures the state of every provider in targets into one Snapshot.
// It is the whole-emulator core shared by the persist-on-stop path and the
// snapshot admin endpoint. Each provider's value is its SnapshotServices() map.
//
// Providers are captured in the order of their names, so the clouds that
// register Kubernetes clusters (aws, azure, gcp) come before kubernetes. A
// cluster created in between is then saved in the data plane only, and never
// as a cloud's cluster with no data plane behind it.
func ExportAll(ctx context.Context, targets map[string]Services, opts Options) (Snapshot, error) {
	snap := Snapshot{
		Format: Format, FormatVersion: FormatVersion,
		Providers: make(map[string]ProviderState, len(targets)), Bodies: snapshot.BodyTable{},
	}

	for _, name := range sortedKeys(targets) {
		ps, err := exportServices(ctx, targets[name], opts, snap.Bodies)
		if err != nil {
			return Snapshot{}, fmt.Errorf("export %s: %w", name, err)
		}

		snap.Providers[name] = ps
	}

	return snap, nil
}

// Ensure returns the services of a provider key that has no target yet, or
// false when there is no such provider. A restore uses it to create the AWS
// region of an "aws@<region>" key.
type Ensure func(providerKey string) (Services, bool, error)

// RestoreError lists everything that failed in a restore.
type RestoreError struct{ Failures []error }

func (e *RestoreError) Error() string {
	msgs := make([]string, len(e.Failures))
	for i, f := range e.Failures {
		msgs[i] = f.Error()
	}

	return strings.Join(msgs, "; ")
}

// Unwrap returns the failures, for errors.Is and errors.As.
func (e *RestoreError) Unwrap() []error { return e.Failures }

// Failures returns the parts of a restore that failed when err holds a
// *RestoreError, else nil.
func Failures(err error) []error {
	var failed *RestoreError
	if errors.As(err, &failed) {
		return failed.Failures
	}

	return nil
}

// restoreError returns nil when nothing failed.
func restoreError(failures []error) error {
	if len(failures) == 0 {
		return nil
	}

	return &RestoreError{Failures: failures}
}

// RestoreAll is Apply for targets that all exist.
func RestoreAll(ctx context.Context, snap *Snapshot, targets map[string]Services) error {
	return Apply(ctx, snap, targets, nil)
}

// Apply restores every provider of snap into its target, which must be freshly
// built (empty). ensure, when not nil, creates a missing target. Apply goes on
// after a failure and returns all of them in one *RestoreError: a service that
// does not load, a service key the target does not have, and a provider without
// a target. The targets of a failed Apply hold a part of snap and must be
// thrown away. Providers are restored in the order ExportAll captures them,
// because GKE adds its nodes to the data plane once that is back.
func Apply(ctx context.Context, snap *Snapshot, targets map[string]Services, ensure Ensure) error {
	// Move the shared id counter past every provider's ids before restoring any
	// of them.
	for name := range snap.Providers {
		idgen.AdvanceTo(snap.Providers[name].IDCounter)
	}

	var failures []error

	for _, name := range sortedKeys(snap.Providers) {
		svcs, err := targetFor(name, targets, ensure)
		if err != nil {
			failures = append(failures, err)

			continue
		}

		ps := snap.Providers[name]

		bodies := snap.Bodies
		if ps.Bodies != nil {
			bodies = ps.Bodies
		}

		for _, err := range restoreServices(ctx, svcs, &ps, bodies) {
			failures = append(failures, fmt.Errorf("%s/%w", name, err))
		}
	}

	return restoreError(failures)
}

// targetFor returns the services provider name is restored into.
func targetFor(name string, targets map[string]Services, ensure Ensure) (Services, error) {
	if svcs, ok := targets[name]; ok {
		return svcs, nil
	}

	if ensure != nil {
		svcs, ok, err := ensure(name)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", name, err)
		}

		if ok {
			return svcs, nil
		}
	}

	return nil, fmt.Errorf("%s: %w", name, errNoTarget)
}

// Export captures a provider's current state by calling each service's
// identity-preserving self-snapshot, keyed by service name under
// ProviderState.Services. Keys are visited in sorted order for stable output.
func Export(ctx context.Context, services Services, opts Options) (ProviderState, error) {
	bodies := snapshot.BodyTable{}

	ps, err := exportServices(ctx, services, opts, bodies)
	if err != nil {
		return ProviderState{}, err
	}

	ps.Bodies = bodies

	return ps, nil
}

// exportServices is Export with the object bodies put in bodies.
func exportServices(ctx context.Context, services Services, opts Options, bodies snapshot.BodyTable) (ProviderState, error) {
	ps := ProviderState{Services: map[string]json.RawMessage{}}

	for _, name := range sortedKeys(services) {
		s := services[name]
		if s == nil {
			continue
		}

		f, err := s.Snapshot(ctx, snapshot.Options{IncludeBodies: opts.IncludeAssets})
		if err != nil {
			return ProviderState{}, fmt.Errorf("snapshot %s: %w", name, err)
		}

		seg, err := snapshot.Encode(ctx, f, bodies)
		if err != nil {
			return ProviderState{}, fmt.Errorf("encode %s: %w", name, err)
		}

		ps.Services[name] = seg.State
	}

	if len(ps.Services) == 0 {
		ps.Services = nil
	}

	// Read after every service was captured: any id inside the snapshot was
	// minted before this load, so the value covers all of them.
	ps.IDCounter = idgen.Counter()

	return ps, nil
}

// Restore writes a provider state back into what should be a freshly-built
// (empty) provider, restoring each captured service through its mock's
// Snapshottable.Restore. Like Apply it reports every failure, a service key
// that services does not have included, and leaves services half restored then.
// The shared id counter is first moved past the snapshot's ids, so later
// creates do not collide with restored resources.
func Restore(ctx context.Context, services Services, ps *ProviderState) error {
	idgen.AdvanceTo(ps.IDCounter)

	return restoreError(restoreServices(ctx, services, ps, ps.Bodies))
}

// restoreServices is Restore without the id counter step, for Apply which
// advances the counter for every provider up front. bodies holds the object
// bodies of the services. It returns one error per service that failed, in the
// order of their names.
func restoreServices(ctx context.Context, services Services, ps *ProviderState, bodies snapshot.BodyTable) []error {
	var failures []error

	for _, name := range sortedKeys(ps.Services) {
		s, ok := services[name]
		if !ok || s == nil {
			failures = append(failures, fmt.Errorf("%s: %w", name, errUnknownService))

			continue
		}

		if err := s.Restore(ctx, snapshot.Segment{State: ps.Services[name], Bodies: bodies}); err != nil {
			failures = append(failures, fmt.Errorf("%s: %w", name, err))
		}
	}

	return failures
}

func sortedKeys[V any](m map[string]V) []string { return slices.Sorted(maps.Keys(m)) }

// WriteFile writes the snapshot as indented JSON, creating parent directories.
func (s Snapshot) WriteFile(path string) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, dirPerm); err != nil {
		return err
	}

	b, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return err
	}

	// Write to a temp file in the same dir, fsync it, then rename onto the
	// target. The full ordering (temp-write, fsync file, rename, best-effort
	// fsync parent dir) is what makes the write crash-safe: fsync forces the
	// data blocks to disk before the rename publishes the name, so power loss can
	// leave the previous snapshot (or none) but never a truncated/empty file, and
	// rename is atomic on the same filesystem. The parent-dir fsync then makes the
	// rename entry itself durable. Darwin caveat: Go's File.Sync issues fsync(2),
	// which on macOS flushes to the drive but does NOT flush the drive's own write
	// cache (a true device flush needs fcntl(F_FULLFSYNC), which is not issued
	// here), so on darwin this is best-effort, not a hard power-loss guarantee.
	tmp, err := os.CreateTemp(dir, ".snapshot-*.tmp")
	if err != nil {
		return err
	}

	tmpName := tmp.Name()

	if _, err := tmp.Write(b); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpName)

		return err
	}

	// fsync the data to disk before the rename. This is the critical fix: without
	// it the rename can be committed to the directory before the file's blocks
	// reach disk, leaving an empty/truncated state file after a crash.
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpName)

		return err
	}

	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpName)

		return err
	}

	if err := os.Rename(tmpName, path); err != nil {
		_ = os.Remove(tmpName)

		return err
	}

	// Make the rename entry itself durable. Best-effort by design (see fsyncDir).
	if err := fsyncDir(dir); err != nil {
		return err
	}

	return nil
}

// fsyncDir fsyncs a directory so a rename into it is durable across a crash. It
// is best-effort: opening a directory handle for fsync fails on Windows, and
// some filesystems reject a directory fsync with EINVAL/ENOTSUP. Those are
// swallowed (there is nothing the caller can do and the file data is already
// synced); genuinely unexpected errors are returned.
func fsyncDir(dir string) error {
	if runtime.GOOS == "windows" {
		// Windows has no fsync-the-directory concept; the rename is durable once
		// the file was synced above.
		return nil
	}

	d, err := os.Open(dir)
	if err != nil {
		// Cannot open the directory as a handle on this platform/FS; treat as
		// unsupported rather than failing the whole write.
		return nil
	}

	syncErr := d.Sync()

	if closeErr := d.Close(); closeErr != nil && syncErr == nil {
		syncErr = closeErr
	}

	if syncErr == nil || errors.Is(syncErr, syscall.EINVAL) || errors.Is(syncErr, syscall.ENOTSUP) {
		// EINVAL/ENOTSUP: this filesystem does not support fsync on a directory.
		return nil
	}

	return syncErr
}

// ReadFile loads a snapshot from disk. Every error names the file and says it
// was not changed; a file of another format fails with ErrOlderBuild or
// ErrFormat.
func ReadFile(path string) (Snapshot, error) {
	b, err := os.ReadFile(path)
	if err == nil {
		var s Snapshot
		if s, err = Decode(b); err == nil {
			return s, nil
		}
	}

	return Snapshot{}, fmt.Errorf("state file %s: %w; the file was not changed", path, err)
}

// header is the part of a document Decode reads before the body, to tell a
// file of an older build from one of this format.
type header struct {
	Format        string `json:"format"`
	FormatVersion int    `json:"formatVersion"`
	SchemaVersion int    `json:"schemaVersion"`
}

// Decode parses a snapshot document of FormatVersion. A document from before
// format 6 fails with ErrOlderBuild, any other mismatch with ErrFormat.
func Decode(b []byte) (Snapshot, error) {
	var h header
	if err := json.Unmarshal(b, &h); err != nil {
		return Snapshot{}, fmt.Errorf("parse snapshot: %w", err)
	}

	switch {
	case h.Format == "" && h.SchemaVersion != 0:
		return Snapshot{}, fmt.Errorf("%w (schema %d); this build reads format %d", ErrOlderBuild, h.SchemaVersion, FormatVersion)
	case h.Format != Format || h.FormatVersion != FormatVersion:
		return Snapshot{}, fmt.Errorf("%w: format %q version %d; this build reads %q version %d",
			ErrFormat, h.Format, h.FormatVersion, Format, FormatVersion)
	}

	var s Snapshot
	if err := json.Unmarshal(b, &s); err != nil {
		return Snapshot{}, fmt.Errorf("parse snapshot: %w", err)
	}

	return s, nil
}
