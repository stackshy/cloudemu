package atomicfile

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

var errFill = errors.New("fill failed")

func TestWriteFileFreshNestedDirAndOverwrite(t *testing.T) {
	path := filepath.Join(t.TempDir(), "new", "dir", "file")

	for _, want := range []string{"first", "second"} {
		if err := Write(path, func(w io.Writer) error {
			_, err := io.WriteString(w, want)

			return err
		}); err != nil {
			t.Fatal(err)
		}

		if got, err := os.ReadFile(path); err != nil || string(got) != want {
			t.Fatalf("file = %q, %v; want %q", got, err, want)
		}
	}

	onlyFile(t, path)
}

// TestWriteFailedFillKeepsTheFile: what fill wrote before it failed is gone and
// the old file is still there.
func TestWriteFailedFillKeepsTheFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(path, []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}

	err := Write(path, func(w io.Writer) error {
		_, _ = io.WriteString(w, "half of the n")

		return errFill
	})
	if !errors.Is(err, errFill) {
		t.Fatalf("Write = %v, want the error of fill", err)
	}

	if got, err := os.ReadFile(path); err != nil || string(got) != "old" {
		t.Fatalf("file = %q, %v; want the old one", got, err)
	}

	onlyFile(t, path)
}

// TestWriteOntoDirectoryFails: a rename that fails leaves no temp file.
func TestWriteOntoDirectoryFails(t *testing.T) {
	path := filepath.Join(t.TempDir(), "taken")
	if err := os.MkdirAll(filepath.Join(path, "sub"), 0o750); err != nil {
		t.Fatal(err)
	}

	if err := Write(path, func(io.Writer) error { return nil }); err == nil {
		t.Fatal("Write onto a directory succeeded")
	}

	onlyFile(t, path)
}

// TestRemoveUnfinished: only what an interrupted Write of this path left goes.
func TestRemoveUnfinished(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "state.json")
	keep := []string{".other.json.tmp-1", ".state.json.tmp-mine", "state.json", "state.json.tmp-1"}

	for _, name := range append([]string{".state.json.tmp-1", ".state.json.tmp-23"}, keep...) {
		if err := os.WriteFile(filepath.Join(dir, name), nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}

	if err := RemoveUnfinished(path); err != nil {
		t.Fatal(err)
	}

	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}

	got := make([]string, len(entries))
	for i, e := range entries {
		got[i] = e.Name()
	}

	if !slices.Equal(got, keep) {
		t.Fatalf("left %v, want %v", got, keep)
	}
}

func onlyFile(t *testing.T, path string) {
	t.Helper()

	entries, err := os.ReadDir(filepath.Dir(path))
	if err != nil {
		t.Fatal(err)
	}

	if len(entries) != 1 || entries[0].Name() != filepath.Base(path) {
		t.Fatalf("directory holds %v, want only %s", entries, filepath.Base(path))
	}
}
