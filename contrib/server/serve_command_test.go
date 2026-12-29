package main

import (
	"io"
	"slices"
	"strings"
	"testing"
)

// TestParseFlagsAcceptsServeCommand: `docker run <image> serve --host 0.0.0.0
// --providers ...` must mean the same on the engines image as on the plain one.
func TestParseFlagsAcceptsServeCommand(t *testing.T) {
	flags := []string{"--host", "0.0.0.0", "--providers", "aws,oci"}

	for _, args := range [][]string{flags, append([]string{"serve"}, flags...)} {
		cfg, err := parseFlags(args, noEnv, io.Discard)
		if err != nil {
			t.Fatalf("parseFlags(%v): %v", args, err)
		}

		if cfg.Host != "0.0.0.0" {
			t.Errorf("parseFlags(%v) host = %q, want 0.0.0.0", args, cfg.Host)
		}

		if !slices.Contains(cfg.providers, "oci") {
			t.Errorf("parseFlags(%v) providers = %v, want oci in it", args, cfg.providers)
		}
	}
}

func TestParseFlagsRejectsUnexpectedArgument(t *testing.T) {
	for _, args := range [][]string{
		{"start", "--host", "0.0.0.0"},
		{"serve", "serve", "--host", "0.0.0.0"},
		{"--quiet", "true", "--host", "0.0.0.0"},
	} {
		_, err := parseFlags(args, noEnv, io.Discard)
		if err == nil || !strings.Contains(err.Error(), "unexpected argument") {
			t.Errorf("parseFlags(%v) err = %v, want an unexpected argument error", args, err)
		}
	}
}

// TestHelpIsNoError: -h prints the usage, so the server exits with 0.
func TestHelpIsNoError(t *testing.T) {
	var usage strings.Builder

	if err := run([]string{"-h"}, io.Discard, &usage); err != nil {
		t.Errorf("run(-h) = %v, want no error", err)
	}

	if !strings.Contains(usage.String(), "-db") {
		t.Errorf("run(-h) printed no usage: %q", usage.String())
	}
}
