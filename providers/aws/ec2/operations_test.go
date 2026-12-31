package ec2

import (
	"context"
	"testing"
	"time"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
)

// TestConsoleOutputTimestamp: the console output carries the provider clock
// time of the read, and an unknown instance is NotFound.
func TestConsoleOutputTimestamp(t *testing.T) {
	ctx := context.Background()
	m := newEngineMock(&fakeComputeEngine{ip: "10.0.0.9", console: []byte("booted")})

	instances, err := m.RunInstances(ctx, defaultConfig(), 1)
	if err != nil {
		t.Fatalf("RunInstances: %v", err)
	}

	out, err := m.ConsoleOutput(ctx, instances[0].ID)
	if err != nil {
		t.Fatalf("ConsoleOutput: %v", err)
	}

	want := time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC)
	if string(out.Output) != "booted" || !out.Timestamp.Equal(want) {
		t.Fatalf("ConsoleOutput = %q at %v, want %q at %v", out.Output, out.Timestamp, "booted", want)
	}

	if _, err := m.ConsoleOutput(ctx, "i-missing"); !cerrors.IsNotFound(err) {
		t.Fatalf("ConsoleOutput(unknown) err = %v, want NotFound", err)
	}
}
