package persist

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path"
	"path/filepath"
	"slices"
	"sync"
	"sync/atomic"
	"syscall"

	"github.com/stackshy/cloudemu/v2/internal/atomicfile"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
)

const (
	dataSuffix = ".d"
	lockName   = "LOCK"
	// firstSaveName is there until the first manifest is: files without a
	// manifest are then an unfinished first save and no lost state.
	firstSaveName = "first-save"

	dataDirPerm = 0o755
	markerPerm  = 0o600

	bodyWriters = 16
)

var (
	// ErrStateInUse means another server has the state directory open.
	ErrStateInUse = errors.New("the state is in use by another cloudemu server")
	// ErrStateChanged means somebody else wrote or removed the state file, so
	// a save would destroy what they did.
	ErrStateChanged = errors.New("the state file was changed by something else; it is not overwritten")

	// ErrStateMounted means the state file is a mount point, so no save could
	// replace it.
	ErrStateMounted = errors.New("the state file is a mount of its own, so it cannot be replaced: mount the directory, not the file")

	errNoManifest = errors.New("the state file is missing or empty")
	errNotRegular = errors.New("not a regular file")
)

// StateDir is the state that serve --persist keeps: a small manifest, which is
// the state file, and next to it the directory <state file>.d with one file per
// service and one per object body. A save writes the services that changed and
// the bodies that are new, and commits them by replacing the manifest, so a
// crash leaves the state of before or after it.
//
// One goroutine at a time may use a StateDir.
type StateDir struct {
	path     string // of the manifest, with the symbolic links resolved
	data     string
	lock     *os.File
	warnings []string

	manifest *manifest // the last one read or written; nil before the first save
	seen     fingerprint
	entries  entries         // the services in manifest
	carried  entries         // those of entries this server does not run
	files    map[string]bool // every file in data but LOCK
	added    map[string]bool // those of files no manifest names yet
	unsynced map[string]bool // directories with new files in them
}

// entry is one saved service.
type entry struct {
	ref    segmentRef
	bodies []string // the digests it refers to
	ver    version  // of the state in it, when this StateDir saved it
}

// entries are saved services by provider key and service.
type entries map[string]map[string]entry

func (e entries) set(provider, service string, en *entry) {
	if e[provider] == nil {
		e[provider] = map[string]entry{}
	}

	e[provider][service] = *en
}

// OpenStateDir opens the state directory whose manifest is file, and creates
// the data directory when there is none. It fails, and changes no file, when
// another server uses it, when the manifest cannot be read and when it is
// missing although there is saved data. Call Restore next.
func OpenStateDir(file string) (*StateDir, error) { return openStateDir(file, lockFile) }

func openStateDir(file string, lock func(*os.File) error) (*StateDir, error) {
	file, err := resolve(file)
	if err != nil {
		return nil, err
	}

	err = checkStateFile(file)
	if err != nil {
		return nil, err
	}

	d := &StateDir{
		path: file, data: StateDataDir(file),
		entries: entries{}, carried: entries{}, files: map[string]bool{}, added: map[string]bool{}, unsynced: map[string]bool{},
	}

	if err = d.open(lock); err != nil {
		return nil, errors.Join(err, d.Close())
	}

	return d, nil
}

// StateDataDir returns the data directory of the state file file. It is next to
// the real file when file is a symbolic link.
func StateDataDir(file string) string {
	target, err := os.Readlink(file)
	if err != nil {
		return file + dataSuffix
	}

	resolved, err := filepath.EvalSymlinks(file)
	if errors.Is(err, fs.ErrNotExist) {
		return StateDataDir(linkTarget(file, target))
	}

	if err != nil {
		return file + dataSuffix
	}

	return resolved + dataSuffix
}

func linkTarget(link, target string) string {
	if filepath.IsAbs(target) {
		return target
	}

	return filepath.Join(filepath.Dir(link), target)
}

// resolve returns file without symbolic links, so the data directory is next to
// the real file. The file need not exist, and its directory is created.
func resolve(file string) (string, error) {
	resolved, err := filepath.EvalSymlinks(file)
	if !errors.Is(err, fs.ErrNotExist) {
		return resolved, err
	}

	if target, linkErr := os.Readlink(file); linkErr == nil {
		return resolve(linkTarget(file, target))
	}

	dir := filepath.Dir(file)

	err = os.MkdirAll(dir, dataDirPerm)
	if err != nil {
		return "", err
	}

	if dir, err = filepath.EvalSymlinks(dir); err != nil {
		return "", err
	}

	return filepath.Join(dir, filepath.Base(file)), nil
}

// checkStateFile refuses a state file that cannot be a manifest before
// anything is created next to it.
func checkStateFile(file string) error {
	fi, err := os.Stat(file)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}

	if err != nil {
		return err
	}

	if !fi.Mode().IsRegular() {
		return fmt.Errorf("%s: %w", file, errNotRegular)
	}

	dir, err := os.Stat(filepath.Dir(file))
	if err != nil {
		return err
	}

	if !sameDevice(fi, dir) || isMount(file) {
		return ErrStateMounted
	}

	_, _, err = readManifest(file)

	return err
}

// open takes the lock and reads the manifest and the names of the files.
func (d *StateDir) open(lock func(*os.File) error) error {
	if err := os.MkdirAll(d.data, dataDirPerm); err != nil {
		return err
	}

	var err error
	if d.lock, err = os.OpenFile(filepath.Join(d.data, lockName), os.O_CREATE|os.O_RDWR, markerPerm); err != nil {
		return err
	}

	switch err = lock(d.lock); {
	case errors.Is(err, errors.ErrUnsupported), errors.Is(err, syscall.ENOLCK):
		d.warnings = append(d.warnings, fmt.Sprintf(
			"%s cannot be locked (%v): do not start a second server on this state", d.data, err))
	case err != nil:
		return err
	}

	if d.manifest, d.seen, err = readManifest(d.path); err != nil {
		return err
	}

	err = d.listFiles()
	if err != nil {
		return err
	}

	if d.manifest == nil && len(d.files) > 0 && !d.files[firstSaveName] {
		return fmt.Errorf("%w, but %s holds saved data", errNoManifest, d.data)
	}

	return nil
}

func (d *StateDir) listFiles() error {
	return filepath.WalkDir(d.data, func(file string, e fs.DirEntry, err error) error {
		if err != nil || e.IsDir() {
			return err
		}

		rel, err := filepath.Rel(d.data, file)
		if err == nil && rel != lockName {
			d.files[filepath.ToSlash(rel)] = true
		}

		return err
	})
}

// Warnings returns what the user should know about the open state directory.
func (d *StateDir) Warnings() []string { return d.warnings }

// Restore loads the saved state into targets, which must be freshly built. off
// says which services this server does not run: Restore checks them, and every
// Save keeps them as they are. Nothing on disk changes unless all of it loads.
// See Apply for ensure and for what a failure leaves behind.
func (d *StateDir) Restore(ctx context.Context, targets map[string]Services, ensure Ensure, off func(provider, service string) bool) error {
	if d.manifest == nil {
		d.clean()

		return nil
	}

	c := &Capture{IDCounter: d.manifest.IDCounter, Providers: map[string]Segments{}, Bodies: snapshot.BodyTable{}}
	saved, carried := entries{}, entries{}

	var failures []error

	for _, provider := range sortedKeys(d.manifest.Providers) {
		for _, service := range sortedKeys(d.manifest.Providers[provider]) {
			ref := d.manifest.Providers[provider][service]
			keep := off != nil && off(provider, service)

			seg, err := d.load(ref, c.Bodies, keep)
			if err != nil {
				failures = append(failures, fmt.Errorf("%s: %w", path.Join(provider, service), err))

				continue
			}

			en := entry{ref: ref, bodies: seg.Bodies}
			saved.set(provider, service, &en)

			if keep {
				carried.set(provider, service, &en)

				continue
			}

			if c.Providers[provider] == nil {
				c.Providers[provider] = Segments{}
			}

			c.Providers[provider][service] = seg.State
		}
	}

	if err := restoreError(failures); err != nil {
		return err
	}

	if err := Apply(ctx, c, targets, ensure); err != nil {
		return err
	}

	d.entries, d.carried = saved, carried
	d.clean()

	return nil
}

// clean removes what a crash left behind: files no manifest names, and the
// unfinished manifest next to the state file. The next start tries again to
// remove what stays.
func (d *StateDir) clean() {
	d.removeUnused()

	_ = atomicfile.RemoveUnfinished(d.path)
}

// load reads the segment of ref and puts its bodies in table. For a service
// that is only kept it makes sure the bodies are there.
func (d *StateDir) load(ref segmentRef, table snapshot.BodyTable, keep bool) (segment, error) {
	seg, err := readSegment(d.data, ref)
	if err != nil {
		return segment{}, err
	}

	for _, digest := range seg.Bodies {
		if !isDigest(digest) {
			return segment{}, fmt.Errorf("%w: %s names the body %q", ErrDamaged, ref.File, digest)
		}

		if !d.files[bodyFile(digest)] {
			return segment{}, fmt.Errorf("%w: %s is missing", ErrDamaged, bodyFile(digest))
		}

		if keep || table[digest] != nil {
			continue
		}

		if table[digest], err = readBody(d.data, digest); err != nil {
			return segment{}, err
		}
	}

	return seg, nil
}

// Saved reports whether the state directory holds the body with this digest.
// It is Options.Saved for a Freeze whose Frozen goes to Save.
func (d *StateDir) Saved(digest string) bool { return isDigest(digest) && d.files[bodyFile(digest)] }

// Unchanged reports whether the last save has this generation of s. It is
// Options.Unchanged for a Freeze whose Frozen goes to Save.
func (d *StateDir) Unchanged(service string, s snapshot.Versioned, generation uint64) bool {
	provider, name := path.Split(service)

	return version{service: s, generation: generation}.same(d.entries[path.Clean(provider)][name].ver)
}

// Save makes f, with the services this server does not run, the saved state.
// It writes nothing and returns false when that is what is saved already. After
// an error the state of the last save is still the saved one, and the files of
// the failed save are gone, so they take no room from the next one.
func (d *StateDir) Save(ctx context.Context, f *Frozen) (changed bool, err error) {
	defer d.dropAdded()

	err = d.checkUnchanged()
	if err != nil {
		return false, err
	}

	next, err := d.writeSegments(ctx, f)
	if err != nil {
		return false, err
	}

	for provider, services := range d.carried {
		for service, en := range services {
			next.set(provider, service, &en)
		}
	}

	if d.manifest != nil && sameServices(next, d.entries) {
		d.entries = next // with the newer versions

		return false, nil
	}

	return true, d.commit(f, next)
}

// checkUnchanged fails when the state file is not the one this StateDir read or
// wrote last.
func (d *StateDir) checkUnchanged() error {
	now, err := fingerprintOf(d.path)
	if err != nil {
		return err
	}

	if now != d.seen {
		return ErrStateChanged
	}

	return nil
}

// writeSegments writes the services of f that are not saved yet, one at a time.
// It keeps the file of a service that did not change since the last save.
func (d *StateDir) writeSegments(ctx context.Context, f *Frozen) (entries, error) {
	next := entries{}
	bodies := snapshot.BodyTable{}

	for _, provider := range sortedKeys(f.versions) {
		for _, service := range sortedKeys(f.versions[provider]) {
			name := path.Join(provider, service)

			if err := ctx.Err(); err != nil {
				return nil, err
			}

			ver := f.versions[provider][service]
			if saved, ok := d.entries[provider][service]; ok && ver.same(saved.ver) {
				next.set(provider, service, &saved)

				continue
			}

			seg, err := snapshot.Encode(ctx, f.providers[provider][service], bodies)
			if err != nil {
				return nil, fmt.Errorf("encode %s: %w", name, err)
			}

			ref, err := d.writeSegment(ctx, provider, service, seg, bodies)
			if err != nil {
				return nil, fmt.Errorf("write %s: %w", name, err)
			}

			next.set(provider, service, &entry{ref: ref, bodies: seg.Digests, ver: ver})
		}
	}

	return next, nil
}

func (d *StateDir) writeSegment(
	ctx context.Context, provider, service string, seg snapshot.Segment, bodies snapshot.BodyTable,
) (segmentRef, error) {
	enc, err := encodeSegment(seg)
	if err != nil {
		return segmentRef{}, err
	}

	err = d.writeBodies(ctx, seg.Digests, bodies)
	if err != nil {
		return segmentRef{}, err
	}

	ref := enc.ref(provider, service)
	if d.files[ref.File] {
		return ref, nil
	}

	err = d.markFirstSave()
	if err != nil {
		return segmentRef{}, err
	}

	err = enc.write(filepath.Join(d.data, filepath.FromSlash(ref.File)))
	if err != nil {
		return segmentRef{}, err
	}

	d.created(ref.File)

	return ref, nil
}

// writeBodies writes the bodies that are not saved yet, several at a time:
// each waits for the disk. A file never changes, its name says what is in it.
func (d *StateDir) writeBodies(ctx context.Context, digests []string, bodies snapshot.BodyTable) error {
	digests = slices.DeleteFunc(slices.Clone(digests), d.Saved)
	if len(digests) == 0 {
		return nil
	}

	if err := d.markFirstSave(); err != nil {
		return err
	}

	var (
		wg     sync.WaitGroup
		next   atomic.Int64
		failed atomic.Bool
	)

	done, errs := make([]bool, len(digests)), make([]error, len(digests)+1)

	for range min(bodyWriters, len(digests)) {
		wg.Go(func() {
			for i := int(next.Add(1)) - 1; i < len(digests) && !failed.Load() && ctx.Err() == nil; i = int(next.Add(1)) - 1 {
				errs[i] = writeBody(d.data, digests[i], bodies[digests[i]])
				done[i] = errs[i] == nil

				if !done[i] {
					failed.Store(true)
				}
			}
		})
	}

	wg.Wait()

	for i, digest := range digests {
		if done[i] {
			d.created(bodyFile(digest))
		}
	}

	errs[len(digests)] = ctx.Err()

	return errors.Join(errs...)
}

// markFirstSave leaves the mark that there is no manifest yet, before the first
// file it would name.
func (d *StateDir) markFirstSave() error {
	if d.manifest != nil || d.files[firstSaveName] {
		return nil
	}

	if err := os.WriteFile(filepath.Join(d.data, firstSaveName), nil, markerPerm); err != nil {
		return err
	}

	d.created(firstSaveName)

	return nil
}

// created records the new file name of the data directory.
func (d *StateDir) created(name string) {
	d.files[name], d.added[name] = true, true

	for dir := path.Dir(name); ; dir = path.Dir(dir) {
		d.unsynced[dir] = true

		if dir == "." {
			return
		}
	}
}

// commit makes next the saved state and removes the files it does not use.
func (d *StateDir) commit(f *Frozen, next entries) error {
	if err := d.syncDirs(); err != nil {
		return err
	}

	m := newManifest(f, next)

	// Saving may have taken long, so look again.
	if err := d.checkUnchanged(); err != nil {
		return err
	}

	seen, err := m.write(d.path)
	if err != nil {
		// The error may be from after the rename.
		if now, readErr := fingerprintOf(d.path); readErr != nil || now != seen {
			return err
		}
	}

	d.manifest, d.seen, d.entries = m, seen, next
	clear(d.added)

	if err == nil {
		d.removeUnused()
	}

	return err
}

func (d *StateDir) syncDirs() error {
	for _, dir := range sortedKeys(d.unsynced) {
		if err := atomicfile.SyncDir(filepath.Join(d.data, filepath.FromSlash(dir))); err != nil {
			return err
		}

		delete(d.unsynced, dir)
	}

	return nil
}

// newManifest names the files of next, which f and the carried services are in.
func newManifest(f *Frozen, next entries) *manifest {
	m := &manifest{Format: StateFormat, FormatVersion: FormatVersion, IDCounter: f.idCounter, Providers: map[string]map[string]segmentRef{}}
	if f.Meta != nil {
		m.CloudemuVersion, m.SavedAt = f.Meta.CloudemuVersion, f.Meta.CreatedAt
	}

	for provider, services := range next {
		m.Providers[provider] = map[string]segmentRef{}
		for service, en := range services {
			m.Providers[provider][service] = en.ref
		}
	}

	return m
}

// removeUnused removes the files no saved service uses. One that stays is tried
// again after the next save.
func (d *StateDir) removeUnused() {
	used := map[string]bool{}

	for _, services := range d.entries {
		for _, en := range services {
			used[en.ref.File] = true
			for _, digest := range en.bodies {
				used[bodyFile(digest)] = true
			}
		}
	}

	for name := range d.files {
		if !used[name] {
			d.removeFile(name)
		}
	}
}

// dropAdded removes the files of a save that failed. The mark of the first save
// goes last: without it, files that have no manifest are lost state.
func (d *StateDir) dropAdded() {
	for name := range d.added {
		if name != firstSaveName {
			d.removeFile(name)
		}
	}

	if len(d.added) == 1 && d.added[firstSaveName] {
		d.removeFile(firstSaveName)
	}
}

// removeFile removes a file of the data directory. One that stays is still
// known, so it is tried again.
func (d *StateDir) removeFile(name string) {
	if err := os.Remove(filepath.Join(d.data, filepath.FromSlash(name))); err == nil || errors.Is(err, fs.ErrNotExist) {
		delete(d.files, name)
		delete(d.added, name)
	}
}

// Close gives up the lock.
func (d *StateDir) Close() error {
	if d == nil || d.lock == nil {
		return nil
	}

	err := d.lock.Close()
	d.lock = nil

	return err
}

// sameServices reports whether a and b hold the same services.
func sameServices(a, b entries) bool {
	return maps.EqualFunc(a, b, func(x, y map[string]entry) bool {
		return maps.EqualFunc(x, y, func(p, q entry) bool { return p.ref == q.ref })
	})
}
