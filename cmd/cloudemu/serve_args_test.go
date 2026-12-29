package main

import (
	"strings"
	"testing"
)

func TestServeRejectsUnexpectedArgument(t *testing.T) {
	// The unknown provider keeps a regression from starting a real server here.
	err := runServe([]string{"--providers", "none", "true"})
	if err == nil || !strings.Contains(err.Error(), `unexpected argument "true"`) {
		t.Fatalf("runServe err = %v, want an unexpected argument error", err)
	}
}

// TestHelpIsNoError: -h prints the usage, so the command exits with 0.
func TestHelpIsNoError(t *testing.T) {
	for name, run := range map[string]func([]string) error{"serve": runServe, "env": runEnv, "doctor": runDoctor} {
		for _, arg := range []string{"-h", "--help"} {
			if err := run([]string{arg}); err != nil {
				t.Errorf("%s %s = %v, want no error", name, arg, err)
			}
		}
	}
}
