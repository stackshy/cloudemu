package persist

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"github.com/stackshy/cloudemu/v2/internal/memstore"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
)

// note is a service with one text and one object body.
type note struct {
	Text string
	Body memstore.Body
}

type noteState struct {
	Text string            `json:"text"`
	Body *snapshot.BodyRef `json:"body"`
}

func newNote(text, body string) *note { return &note{Text: text, Body: memstore.NewBody([]byte(body))} }

func (n *note) Snapshot(_ context.Context, o snapshot.Options) (snapshot.Frozen, error) {
	bodies := &snapshot.Bodies{Options: o}

	return bodies.Frozen(noteState{Text: n.Text, Body: bodies.Ref(n.Body)}), nil
}

func (n *note) Restore(_ context.Context, seg snapshot.Segment) error {
	var s noteState

	err := json.Unmarshal(seg.State, &s)
	if err != nil {
		return err
	}

	n.Text = s.Text
	n.Body, _, err = seg.Body(*s.Body)

	return err
}

// failingFrozen cannot be encoded, like a service whose file cannot be written.
type failingFrozen struct{ err error }

func (f failingFrozen) Encode(context.Context, *snapshot.Encoder) error { return f.err }

func none(string, string) bool { return false }

// openAndRestore opens the state in file and loads it into targets.
func openAndRestore(t *testing.T, file string, targets map[string]Services, off func(string, string) bool) *StateDir {
	t.Helper()

	d, err := OpenStateDir(file)
	if err != nil {
		t.Fatalf("OpenStateDir: %v", err)
	}

	t.Cleanup(func() { _ = d.Close() })

	if err := d.Restore(t.Context(), targets, nil, off); err != nil {
		t.Fatalf("Restore: %v", err)
	}

	return d
}

func saveNotes(t *testing.T, d *StateDir, targets map[string]Services, o Options) (changed bool) {
	t.Helper()

	f, err := Freeze(t.Context(), targets, o, nil, 0)
	if err != nil {
		t.Fatal(err)
	}

	if changed, err = d.Save(t.Context(), f); err != nil {
		t.Fatalf("Save: %v", err)
	}

	return changed
}

// tree returns the content of every file at and next to file by name, without
// the lock.
func tree(t *testing.T, file string) map[string]string {
	t.Helper()

	out := map[string]string{}

	err := filepath.WalkDir(filepath.Dir(file), func(name string, e fs.DirEntry, err error) error {
		if err != nil || e.IsDir() || e.Name() == lockName {
			return err
		}

		b, err := os.ReadFile(name)
		out[strings.TrimPrefix(name, filepath.Dir(file)+"/")] = string(b)

		return err
	})
	if err != nil {
		t.Fatal(err)
	}

	return out
}

func included() Options { return Options{IncludeBodies: true} }

// savedNotes saves aws/a and gcp/b in a new state directory and closes it.
func savedNotes(t *testing.T) (file string) {
	t.Helper()

	file = filepath.Join(t.TempDir(), "state.json")
	targets := map[string]Services{"aws": {"a": newNote("one", "body one")}, "gcp": {"b": newNote("two", "body two")}}

	d := openAndRestore(t, file, targets, none)
	saveNotes(t, d, targets, included())

	if err := d.Close(); err != nil {
		t.Fatal(err)
	}

	return file
}

// TestStateDirWritesOnlyChanges: a save writes the segment that changed and the
// manifest, removes the files nothing refers to any more, and writes nothing
// when nothing changed.
func TestStateDirWritesOnlyChanges(t *testing.T) {
	file := filepath.Join(t.TempDir(), "state.json")
	a := newNote("one", "body one")
	targets := map[string]Services{"aws": {"a": a, "b": newNote("two", "body two")}}
	d := openAndRestore(t, file, targets, none)

	if !saveNotes(t, d, targets, included()) {
		t.Fatal("the first save reports no change")
	}

	first := tree(t, file)
	if len(first) != 5 {
		t.Fatalf("%d files after the first save, want the manifest, 2 segments and 2 bodies: %v", len(first), first)
	}

	info, err := os.Stat(file)
	if err != nil {
		t.Fatal(err)
	}

	if saveNotes(t, d, targets, included()) {
		t.Error("a save without a change reports one")
	}

	if again, err := os.Stat(file); err != nil || !os.SameFile(info, again) {
		t.Errorf("a save without a change replaced the manifest (%v)", err)
	}

	a.Text, a.Body = "changed", memstore.NewBody([]byte("body two"))

	if !saveNotes(t, d, targets, included()) {
		t.Error("a save after a change reports none")
	}

	second := tree(t, file)
	if len(second) != 4 {
		t.Errorf("%d files, want 4: the two services share a body now: %v", len(second), second)
	}

	fresh := map[string]Services{"aws": {"a": &note{}, "b": &note{}}}

	if err := d.Close(); err != nil {
		t.Fatal(err)
	}

	openAndRestore(t, file, fresh, none)

	if got := fresh["aws"]["a"].(*note); got.Text != "changed" || string(got.Body.Bytes()) != "body two" {
		t.Errorf("restored %q %q", got.Text, got.Body.Bytes())
	}
}

// TestStateDirKeepsWhatIsOff: the saved state of a provider that does not run
// survives every save, and comes back when it runs again.
func TestStateDirKeepsWhatIsOff(t *testing.T) {
	file := savedNotes(t)
	aws := map[string]Services{"aws": {"a": &note{}}}
	d := openAndRestore(t, file, aws, func(provider, _ string) bool { return provider == "gcp" })

	aws["aws"]["a"] = newNote("later", "")
	saveNotes(t, d, aws, included())
	saveNotes(t, d, aws, included())

	if err := d.Close(); err != nil {
		t.Fatal(err)
	}

	all := map[string]Services{"aws": {"a": &note{}}, "gcp": {"b": &note{}}}
	openAndRestore(t, file, all, none)

	if a, b := all["aws"]["a"].(*note), all["gcp"]["b"].(*note); a.Text != "later" || b.Text != "two" || string(b.Body.Bytes()) != "body two" {
		t.Errorf("restored %q, %q %q", a.Text, b.Text, b.Body.Bytes())
	}
}

// TestStateDirWithoutBodies: a save without bodies writes no new body and keeps
// the ones that were saved before.
func TestStateDirWithoutBodies(t *testing.T) {
	file := savedNotes(t)
	targets := map[string]Services{"aws": {"a": &note{}}, "gcp": {"b": &note{}}}
	d := openAndRestore(t, file, targets, none)
	targets["gcp"]["b"] = newNote("new", "not saved")

	saveNotes(t, d, targets, Options{Saved: d.Saved})

	if err := d.Close(); err != nil {
		t.Fatal(err)
	}

	got := map[string]Services{"aws": {"a": &note{}}, "gcp": {"b": &note{}}}
	openAndRestore(t, file, got, none)

	if a, b := got["aws"]["a"].(*note), got["gcp"]["b"].(*note); string(a.Body.Bytes()) != "body one" || b.Text != "new" || b.Body.Len() != 0 {
		t.Errorf("restored %q, and %q with %d bytes", a.Body.Bytes(), b.Text, b.Body.Len())
	}
}

// TestStateDirRefusesToOverwrite: a manifest that something else changed or
// removed fails the save and stays as it is.
func TestStateDirRefusesToOverwrite(t *testing.T) {
	for name, change := range map[string]func(file string) error{
		"changed": func(file string) error { return os.WriteFile(file, []byte("theirs"), 0o600) },
		"removed": os.Remove,
	} {
		t.Run(name, func(t *testing.T) {
			file := savedNotes(t)
			targets := map[string]Services{"aws": {"a": &note{}}, "gcp": {"b": &note{}}}
			d := openAndRestore(t, file, targets, none)

			if err := change(file); err != nil {
				t.Fatal(err)
			}

			before := tree(t, file)
			targets["aws"]["a"] = newNote("mine", "")

			f, err := Freeze(t.Context(), targets, included(), nil, 0)
			if err != nil {
				t.Fatal(err)
			}

			if _, err := d.Save(t.Context(), f); !errors.Is(err, ErrStateChanged) {
				t.Errorf("Save = %v, want ErrStateChanged", err)
			}

			if after := tree(t, file); !maps.Equal(before, after) {
				t.Errorf("the refused save changed the state: %v, then %v", before, after)
			}
		})
	}
}

// TestStateDirSavesAfterAFailure: a save that could not write a body leaves the
// saved state as it was, and the next one has everything.
func TestStateDirSavesAfterAFailure(t *testing.T) {
	const content = "a new body"

	file := savedNotes(t)
	targets := map[string]Services{"aws": {"a": &note{}}, "gcp": {"b": &note{}}}
	d := openAndRestore(t, file, targets, none)
	targets["aws"]["a"] = newNote("later", content)

	// A file where the directory of the new body belongs.
	digest := memstore.NewChunk([]byte(content)).Digest()

	inTheWay := filepath.Dir(filepath.Join(StateDataDir(file), filepath.FromSlash(bodyFile(digest))))
	if err := os.WriteFile(inTheWay, nil, 0o600); err != nil {
		t.Fatal(err)
	}

	before := tree(t, file)

	f, err := Freeze(t.Context(), targets, included(), nil, 0)
	if err != nil {
		t.Fatal(err)
	}

	if _, err := d.Save(t.Context(), f); err == nil {
		t.Fatal("Save wrote a body it has no directory for")
	}

	if after := tree(t, file); !maps.Equal(before, after) {
		t.Errorf("the failed save changed the state: %v, then %v", before, after)
	}

	if err := os.Remove(inTheWay); err != nil {
		t.Fatal(err)
	}

	saveNotes(t, d, targets, included())

	if err := d.Close(); err != nil {
		t.Fatal(err)
	}

	got := map[string]Services{"aws": {"a": &note{}}, "gcp": {"b": &note{}}}
	openAndRestore(t, file, got, none)

	if a := got["aws"]["a"].(*note); a.Text != "later" || string(a.Body.Bytes()) != content {
		t.Errorf("restored %q %q", a.Text, a.Body.Bytes())
	}
}

// TestStateDirFailedSavesLeaveNothing: a save that writes its files but not its
// manifest removes them again, also when it is the first one, so many of them
// take no more room than one. The next good save has everything.
func TestStateDirFailedSavesLeaveNothing(t *testing.T) {
	errDisk := errors.New("no space left on device")

	for name, file := range map[string]string{"a first save": filepath.Join(t.TempDir(), "state.json"), "a later save": savedNotes(t)} {
		t.Run(name, func(t *testing.T) {
			targets := map[string]Services{"aws": {"a": &note{}}, "gcp": {"b": &note{}}}
			d := openAndRestore(t, file, targets, none)
			before := tree(t, file)

			for _, body := range []string{"x", "y", "z"} {
				targets["aws"]["a"] = newNote("new", body)

				f, err := Freeze(t.Context(), targets, included(), nil, 0)
				if err != nil {
					t.Fatal(err)
				}

				// The bodies and the first segment are written then.
				f.providers["gcp"]["b"] = failingFrozen{errDisk}

				if _, err := d.Save(t.Context(), f); !errors.Is(err, errDisk) {
					t.Fatalf("Save = %v, want %v", err, errDisk)
				}

				if after := tree(t, file); !maps.Equal(before, after) {
					t.Fatalf("the failed save left files: %v, then %v", before, after)
				}
			}

			saveNotes(t, d, targets, included())

			if err := d.Close(); err != nil {
				t.Fatal(err)
			}

			got := map[string]Services{"aws": {"a": &note{}}, "gcp": {"b": &note{}}}
			openAndRestore(t, file, got, none)

			if a := got["aws"]["a"].(*note); string(a.Body.Bytes()) != "z" {
				t.Errorf("restored %q, want z", a.Body.Bytes())
			}
		})
	}
}

func TestStateDirInUse(t *testing.T) {
	file := savedNotes(t)
	d := openAndRestore(t, file, map[string]Services{"aws": {"a": &note{}}, "gcp": {"b": &note{}}}, none)

	if _, err := OpenStateDir(file); !errors.Is(err, ErrStateInUse) {
		t.Fatalf("a second OpenStateDir = %v, want ErrStateInUse", err)
	}

	if err := d.Close(); err != nil {
		t.Fatal(err)
	}

	again, err := OpenStateDir(file)
	if err != nil {
		t.Fatalf("OpenStateDir after Close: %v", err)
	}

	_ = again.Close()
}

// TestStateDirWithoutLocks: a file system without flock warns and works.
func TestStateDirWithoutLocks(t *testing.T) {
	for _, unsupported := range []error{syscall.ENOTSUP, syscall.EOPNOTSUPP, syscall.ENOLCK} {
		d, err := openStateDir(filepath.Join(t.TempDir(), "state.json"), func(*os.File) error { return unsupported })
		if err != nil {
			t.Fatalf("%v: %v", unsupported, err)
		}

		if w := d.Warnings(); len(w) != 1 || !strings.Contains(w[0], "cannot be locked") {
			t.Errorf("%v: warnings = %q, want one", unsupported, w)
		}

		_ = d.Close()
	}
}

// TestStateDirFollowsLinks: the data directory is next to the real file, also
// when a link points to a file that is not there yet, and the link stays.
func TestStateDirFollowsLinks(t *testing.T) {
	target, links := t.TempDir(), t.TempDir()
	link := filepath.Join(links, "state.json")

	if err := os.Symlink(filepath.Join(target, "sub", "real.json"), link); err != nil {
		t.Fatal(err)
	}

	targets := map[string]Services{"aws": {"a": newNote("one", "")}}

	for range 2 {
		d := openAndRestore(t, link, targets, none)
		targets["aws"]["a"].(*note).Text += "+"
		saveNotes(t, d, targets, included())

		if err := d.Close(); err != nil {
			t.Fatal(err)
		}
	}

	if fi, err := os.Lstat(link); err != nil || fi.Mode()&fs.ModeSymlink == 0 {
		t.Errorf("the link was replaced (%v)", err)
	}

	if _, err := os.Stat(filepath.Join(target, "sub", "real.json.d", "segments")); err != nil {
		t.Errorf("the data directory is not next to the real file: %v", err)
	}
}

// brokenState is a way to damage the state savedNotes left behind.
type brokenState struct {
	name   string
	want   error
	damage func(t *testing.T, file string)
}

// one returns the only file in the data directory that matches pattern.
func one(t *testing.T, file, pattern string) string {
	t.Helper()

	names, err := filepath.Glob(filepath.Join(StateDataDir(file), filepath.FromSlash(pattern)))
	if err != nil || len(names) != 1 {
		t.Fatalf("%s matches %v (%v), want one file", pattern, names, err)
	}

	return names[0]
}

func write(t *testing.T, file, content string) {
	t.Helper()

	if err := os.WriteFile(file, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func remove(t *testing.T, file string) {
	t.Helper()

	if err := os.Remove(file); err != nil {
		t.Fatal(err)
	}
}

// replaceIn replaces the first old in the manifest.
func replaceIn(t *testing.T, file, old, with string) {
	t.Helper()

	b, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}

	if !strings.Contains(string(b), old) {
		t.Fatalf("no %q in %s", old, b)
	}

	write(t, file, strings.Replace(string(b), old, with, 1))
}

// bodyOf is where a body file with this content is.
func bodyOf(content string) string {
	return bodyFile(memstore.NewBody([]byte(content)).Chunks()[0].Digest())
}

func brokenStates() []brokenState {
	return []brokenState{
		{"missing segment", fs.ErrNotExist, func(t *testing.T, f string) { remove(t, one(t, f, "segments/aws/a.*")) }},
		{"other bytes in a segment", ErrDamaged, func(t *testing.T, f string) { write(t, one(t, f, "segments/aws/a.*"), `{"state":{}}`) }},
		{"missing segment of a stopped provider", fs.ErrNotExist, func(t *testing.T, f string) { remove(t, one(t, f, "segments/gcp/b.*")) }},
		{"missing body", ErrDamaged, func(t *testing.T, f string) { remove(t, one(t, f, bodyOf("body one"))) }},
		{"other bytes in a body", ErrDamaged, func(t *testing.T, f string) { write(t, one(t, f, bodyOf("body one")), "body 0ne") }},
		{"missing body of a stopped provider", ErrDamaged, func(t *testing.T, f string) { remove(t, one(t, f, bodyOf("body two"))) }},
		{"other format", ErrFormat, func(t *testing.T, f string) { replaceIn(t, f, StateFormat, "something-else") }},
		{"other version", ErrFormat, func(t *testing.T, f string) { replaceIn(t, f, `"formatVersion": 9`, `"formatVersion": 10`) }},
		{"unknown service", errUnknownService, func(t *testing.T, f string) {
			seg := one(t, f, "segments/aws/a.*")
			if err := os.Rename(seg, strings.Replace(seg, "a.", "nobody.", 1)); err != nil {
				t.Fatal(err)
			}

			replaceIn(t, f, `"a": {`, `"nobody": {`)
			replaceIn(t, f, "segments/aws/a.", "segments/aws/nobody.")
		}},
		{"unknown member", errParse, func(t *testing.T, f string) { replaceIn(t, f, `"providers"`, `"provider"`) }},
		{"no providers", ErrDamaged, func(t *testing.T, f string) { write(t, f, `{"format":"cloudemu-state","formatVersion":9}`) }},
		{"a path out of the directory", ErrDamaged, func(t *testing.T, f string) { replaceIn(t, f, "segments/aws/a.", "../segments/aws/a.") }},
		{"cut short", errParse, func(t *testing.T, f string) { write(t, f, `{"format":"cloudemu-state","formatVer`) }},
		{"missing manifest", errNoManifest, remove},
		{"empty manifest", errNoManifest, func(t *testing.T, f string) { write(t, f, "") }},
		{"a bundle", ErrBundle, func(t *testing.T, f string) {
			write(t, f, `{"format":"cloudemu-snapshot","formatVersion":9,"idCounter":1`)
		}},
		{"an older build", ErrOlderBuild, func(t *testing.T, f string) { write(t, f, `{"schemaVersion":5,"providers":{}}`) }},
	}
}

// TestGuardBrokenStateNeverLoadsOrChanges: a state that is not whole is not
// loaded, not even in part, and nothing on disk changes, whatever is wrong with
// it. Every damage of a stopped provider counts too: a later start would need it.
func TestGuardBrokenStateNeverLoadsOrChanges(t *testing.T) {
	for _, c := range brokenStates() {
		t.Run(c.name, func(t *testing.T) {
			file := savedNotes(t)
			c.damage(t, file)
			before := tree(t, file)

			a := &note{}
			err := loadNotes(t.Context(), file, map[string]Services{"aws": {"a": a}})

			if !errors.Is(err, c.want) {
				t.Errorf("start = %v, want %v", err, c.want)
			}

			if after := tree(t, file); !maps.Equal(before, after) {
				t.Errorf("the refused start changed the state: %v, then %v", before, after)
			}
		})
	}
}

// loadNotes starts on file with gcp stopped.
func loadNotes(ctx context.Context, file string, targets map[string]Services) error {
	d, err := OpenStateDir(file)
	if err != nil {
		return err
	}
	defer d.Close()

	return d.Restore(ctx, targets, nil, func(provider, _ string) bool { return provider == "gcp" })
}

// TestStateDirAfterCrash: what a save that never committed left behind is
// removed at the next start, after the saved state was loaded. That is also so
// when it was the first save, which has no manifest yet.
func TestStateDirAfterCrash(t *testing.T) {
	t.Run("a later save", func(t *testing.T) {
		file := savedNotes(t)
		want := tree(t, file)

		write(t, filepath.Join(StateDataDir(file), "segments", "aws", ".a.json.tmp-1"), "half")
		write(t, filepath.Join(StateDataDir(file), "segments", "aws", "a.0123456789abcdef.json"), "not committed")
		write(t, filepath.Join(filepath.Dir(file), ".state.json.tmp-123"), "half a manifest")

		if err := loadNotes(t.Context(), file, map[string]Services{"aws": {"a": &note{}}}); err != nil {
			t.Fatal(err)
		}

		if got := tree(t, file); !maps.Equal(got, want) {
			t.Errorf("after the start: %v, want %v", got, want)
		}
	})

	t.Run("the first save", func(t *testing.T) {
		file := filepath.Join(t.TempDir(), "state.json")
		targets := map[string]Services{"aws": {"a": newNote("one", "body")}}
		d := openAndRestore(t, file, targets, none)

		f, err := Freeze(t.Context(), targets, included(), nil, 0)
		if err != nil {
			t.Fatal(err)
		}

		if _, err := d.writeSegments(t.Context(), f); err != nil { // the crash is before commit
			t.Fatal(err)
		}

		_ = d.Close()

		if err := loadNotes(t.Context(), file, targets); err != nil {
			t.Fatalf("start after a crash in the first save: %v", err)
		}

		if got := tree(t, file); len(got) != 0 {
			t.Errorf("after the start: %v, want nothing", got)
		}
	})
}
