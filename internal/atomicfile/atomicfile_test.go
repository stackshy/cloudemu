package atomicfile

import (
	"errors"
	"io"
	"os"
	"path/filepath"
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
