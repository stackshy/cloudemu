package main

import (
	"bytes"
	"path/filepath"
	"strings"
	"testing"
)

func TestLocalFSWithoutPersistNote(t *testing.T) {
	getenv := func(string) string { return "" }
	note := "add --persist --state-file"

	tests := []struct {
		name string
		args []string
		want bool
	}{
		{"localfs with dir, no persist", []string{"--storage", "localfs", "--storage-dir", t.TempDir()}, true},
		{"localfs with dir and persist", []string{"--storage", "localfs", "--storage-dir", t.TempDir(),
			"--persist", "--state-file", filepath.Join(t.TempDir(), "s.json")}, false},
		{"localfs temp dir", []string{"--storage", "localfs"}, false},
		{"no storage engine", nil, false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var out bytes.Buffer
			if _, err := parseFlags(tt.args, getenv, &out); err != nil {
				t.Fatalf("parseFlags: %v", err)
			}

			if got := strings.Contains(out.String(), note); got != tt.want {
				t.Fatalf("note printed = %v, want %v (output %q)", got, tt.want, out.String())
			}
		})
	}
}
