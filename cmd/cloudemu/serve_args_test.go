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
