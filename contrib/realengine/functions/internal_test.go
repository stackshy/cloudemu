package functions

import (
	"archive/zip"
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/stackshy/cloudemu/v2/config"
)

func zipWith(t *testing.T, name string, size int) []byte {
	t.Helper()

	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)

	w, err := zw.Create(name)
	if err != nil {
		t.Fatalf("zip create: %v", err)
	}

	if _, err := w.Write(bytes.Repeat([]byte("x"), size)); err != nil {
		t.Fatalf("zip write: %v", err)
	}

	if err := zw.Close(); err != nil {
		t.Fatalf("zip close: %v", err)
	}

	return buf.Bytes()
}

// TestUnzipRejectsOversizeEntry proves an entry larger than the per-entry cap is
// rejected outright, not silently truncated to the cap.
func TestUnzipRejectsOversizeEntry(t *testing.T) {
	dir := t.TempDir()

	err := unzip(zipWith(t, "big.py", maxUnzipBytes+1), dir)
	if !errors.Is(err, errEntryTooLarge) {
		t.Fatalf("want errEntryTooLarge, got %v", err)
	}
}

// TestUnzipRejectsZipSlip proves a path-traversal entry is rejected.
func TestUnzipRejectsZipSlip(t *testing.T) {
	dir := t.TempDir()

	err := unzip(zipWith(t, "../escape.py", 4), dir)
	if !errors.Is(err, errZipSlip) {
		t.Fatalf("want errZipSlip, got %v", err)
	}
}

// TestUnzipWritesEntry confirms a normal entry lands under dir intact.
func TestUnzipWritesEntry(t *testing.T) {
	dir := t.TempDir()

	if err := unzip(zipWith(t, "handler.py", 10), dir); err != nil {
		t.Fatalf("unzip: %v", err)
	}

	got, err := os.ReadFile(filepath.Join(dir, "handler.py"))
	if err != nil {
		t.Fatalf("read: %v", err)
	}

	if len(got) != 10 {
		t.Fatalf("want 10 bytes, got %d", len(got))
	}
}

// TestResetEngineRemovesDeployments checks that ResetEngine removes every
// deployment and its directory, and that the engine deploys again after.
func TestResetEngineRemovesDeployments(t *testing.T) {
	s := New()
	t.Cleanup(func() { _ = s.Close() })

	ctx := t.Context()
	fn := config.FunctionDeployment{Name: "f", Runtime: "python3.12", Handler: "main.handler", Code: zipWith(t, "main.py", 1)}

	if err := s.Deploy(ctx, fn); err != nil {
		t.Fatalf("Deploy: %v", err)
	}

	dir := s.funcs["f"].dir

	if err := s.ResetEngine(ctx); err != nil {
		t.Fatalf("ResetEngine: %v", err)
	}

	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatalf("deployment dir after ResetEngine: %v, want it removed", err)
	}

	if _, err := s.Invoke(ctx, "f", nil); !errors.Is(err, errNotDeployed) {
		t.Fatalf("Invoke after ResetEngine = %v, want errNotDeployed", err)
	}

	if err := s.Deploy(ctx, fn); err != nil {
		t.Fatalf("Deploy after ResetEngine: %v", err)
	}
}
