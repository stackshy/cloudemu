package main

import (
	"bytes"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/stackshy/cloudemu/v2/internal/servetest"
)

// fakeDocker writes an executable script standing in for the docker CLI.
func fakeDocker(t *testing.T, body string) string {
	t.Helper()

	if runtime.GOOS == "windows" {
		servetest.ToolUnusable(t, "sh", "the fake docker CLI is a shell script")
	}

	path := filepath.Join(t.TempDir(), "docker")
	if err := os.WriteFile(path, []byte("#!/bin/sh\n"+body+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}

	return path
}

func TestDockerDaemonReachable(t *testing.T) {
	tests := []struct {
		name string
		bin  func(t *testing.T) string
		want bool
	}{
		{
			name: "cli present, daemon unreachable",
			bin: func(t *testing.T) string {
				return fakeDocker(t, `echo "Cannot connect to the Docker daemon at unix:///var/run/docker.sock" >&2; exit 1`)
			},
			want: false,
		},
		{
			name: "cli present, empty server version",
			bin:  func(t *testing.T) string { return fakeDocker(t, `exit 0`) },
			want: false,
		},
		{
			name: "cli missing",
			bin:  func(t *testing.T) string { return filepath.Join(t.TempDir(), "no-such-docker") },
			want: false,
		},
		{
			name: "daemon hangs past the timeout",
			bin:  func(t *testing.T) string { return fakeDocker(t, `exec sleep 5`) },
			want: false,
		},
		{
			name: "daemon answers",
			bin:  func(t *testing.T) string { return fakeDocker(t, `echo 27.3.1`) },
			want: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := dockerDaemonReachable(tt.bin(t), 500*time.Millisecond); got != tt.want {
				t.Fatalf("dockerDaemonReachable = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestWarnDegradedAddsSocketHint(t *testing.T) {
	var buf bytes.Buffer

	warnDegraded(&buf, []engineMode{
		{capCompute, modeMemory, reasonNoDocker},
		{capContainers, modeMemory, reasonNoDocker},
	})

	out := buf.String()
	if got := strings.Count(out, "/var/run/docker.sock:/var/run/docker.sock"); got != 1 {
		t.Fatalf("want one socket-mount hint, got %d in:\n%s", got, out)
	}

	buf.Reset()
	warnDegraded(&buf, []engineMode{{capDB, modeReal, "embedded postgres"}})

	if buf.Len() != 0 {
		t.Fatalf("no warning expected without a degrade, got %q", buf.String())
	}
}
