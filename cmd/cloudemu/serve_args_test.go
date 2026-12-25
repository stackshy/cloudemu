package main

import (
	"strings"
	"testing"
)

func TestServeRejectsUnexpectedArgument(t *testing.T) {
	err := runServe([]string{"--quiet", "true", "--providers", "aws"})
	if err == nil || !strings.Contains(err.Error(), `unexpected argument "true"`) {
		t.Fatalf("runServe err = %v, want an unexpected argument error", err)
	}
}
