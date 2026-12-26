package enginetest

import (
	"bytes"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"testing"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
)

// errTeardown is what Deprovision returns after a DeleteDespiteFailure.
var errTeardown = cerrors.New(cerrors.Internal, "enginetest: the engine cannot stop the server")

// The outcomes DeleteDespiteFailure reports.
var (
	errDeprovisions = errors.New("want one Deprovision")
	errRecordKept   = errors.New("the record is still there after the delete")
	errNotLogged    = errors.New("the failure is not logged and counted")
)

func (r *Recorder) deprovisionErr() error {
	r.mu.Lock()
	defer r.mu.Unlock()

	if r.failDeprovision {
		return errTeardown
	}

	return nil
}

// DeleteDespiteFailure makes every later Deprovision fail and runs del, a
// delete of one engine-backed resource. In the clouds a delete is accepted
// and the server goes away later, so del must succeed, exists must report the
// record gone, and the failure must be logged with its count.
func (r *Recorder) DeleteDespiteFailure(tb testing.TB, del func() error, exists func() bool) error {
	tb.Helper()

	r.mu.Lock()
	r.failDeprovision = true
	r.mu.Unlock()

	var logs bytes.Buffer

	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))

	defer slog.SetDefault(old)

	if err := del(); err != nil {
		return fmt.Errorf("the delete failed with its engine: %w", err)
	}

	if r.Count("database.Deprovision")+r.Count("cache.Deprovision") != 1 {
		return fmt.Errorf("engine calls = %v: %w", r.Calls(), errDeprovisions)
	}

	if exists() {
		return errRecordKept
	}

	if !strings.Contains(logs.String(), "engine teardown failed") || !strings.Contains(logs.String(), "failures=1") {
		return fmt.Errorf("%w: %q", errNotLogged, logs.String())
	}

	return nil
}
