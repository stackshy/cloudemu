package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// module writes a module whose command calls run() from a file per platform.
func module(t *testing.T, files map[string]string) string {
	t.Helper()

	dir := t.TempDir()
	files["go.mod"] = "module example.com/m\n\ngo 1.25\n"

	for name, src := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(src), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	return dir
}

const (
	mainSrc = "package main\n\nimport \"fmt\"\n\nfunc main() { fmt.Println(run()) }\n"
	killSrc = "package main\n\nimport \"syscall\"\n\nfunc run() error { return syscall.Kill(1, 0) }\n"
)

func TestCheckPlatform(t *testing.T) {
	t.Parallel()

	for name, tc := range map[string]struct {
		files    map[string]string
		platform string
		want     string // part of the error; empty: it passes
	}{
		"unix-call-on-linux":     {map[string]string{"main.go": mainSrc, "run.go": killSrc}, "linux/arm64", ""},
		"unix-call-on-darwin":    {map[string]string{"main.go": mainSrc, "run.go": killSrc}, "darwin/amd64", ""},
		"unix-call-on-windows":   {map[string]string{"main.go": mainSrc, "run.go": killSrc}, "windows/amd64", "syscall.Kill"},
		"no-file-for-windows":    {map[string]string{"main.go": mainSrc, "run_linux.go": killSrc}, "windows/arm64", "undefined: run"},
		"file-for-each-platform": {map[string]string{"main.go": mainSrc, "run_linux.go": killSrc, "run_windows.go": "package main\n\nfunc run() error { return nil }\n"}, "windows/arm64", ""},
		"arch-file-missing":      {map[string]string{"main.go": mainSrc, "run_amd64.go": killSrc}, "linux/arm64", "undefined: run"},
		"unused-variable":        {map[string]string{"main.go": mainSrc, "run.go": "package main\n\nfunc run() error { x := 1; return nil }\n"}, "linux/amd64", "declared and not used"},
		"missing-package":        {map[string]string{"main.go": "package main\n\nimport _ \"example.com/m/none\"\n\nfunc main() {}\n"}, "linux/amd64", "go list"},
		"not-a-platform":         {map[string]string{"main.go": mainSrc}, "linux", "usage"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			n, err := checkPlatform(t.Context(), module(t, tc.files), ".", tc.platform)

			switch {
			case tc.want == "" && (err != nil || n == 0):
				t.Fatalf("checked %d packages, error %v", n, err)
			case tc.want != "" && (err == nil || !strings.Contains(err.Error(), tc.want)):
				t.Fatalf("error = %v, want one with %q", err, tc.want)
			}
		})
	}
}

func TestRunNeedsAPlatform(t *testing.T) {
	t.Parallel()

	if err := run(t.Context(), []string{"platformcheck", "."}, &bytes.Buffer{}); err == nil {
		t.Fatal("no platform given, want the usage")
	}
}

// TestRunReportsEveryPlatform checks this command itself: a failing platform
// fails the run and does not hide the one after it.
func TestRunReportsEveryPlatform(t *testing.T) {
	t.Parallel()

	var out bytes.Buffer

	err := run(t.Context(), []string{"platformcheck", ".", "linux/none", "windows/amd64"}, &out)
	if err == nil || !strings.Contains(err.Error(), "linux/none") {
		t.Fatalf("error = %v, want one for linux/none", err)
	}

	if !strings.Contains(out.String(), "windows/amd64: ") {
		t.Fatalf("output %q does not name windows/amd64", out.String())
	}
}
