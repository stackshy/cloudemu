package enginetest

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
)

// Service is a mock with engine-backed resources.
type Service interface {
	snapshot.Snapshottable
	config.EngineReconciler
}

// CheckReconcile restores the state of from into to, a new mock with engines on
// rec, and reconciles it. It fails tb unless the restore calls no engine and the
// reconcile asks the engines for want, in any order, and nothing else.
func CheckReconcile(tb testing.TB, from, to Service, rec *Recorder, want ...any) {
	tb.Helper()

	seg, err := snapshottest.Take(tb.Context(), from, snapshot.Options{IncludeBodies: true})
	if err != nil {
		tb.Fatal(err)
	}

	if err := to.Restore(tb.Context(), seg); err != nil {
		tb.Fatal(err)
	}

	if calls := rec.Calls(); len(calls) != 0 {
		tb.Fatalf("Restore called the engines: %v", calls)
	}

	if err := to.ReconcileEngines(tb.Context()); err != nil {
		tb.Fatal(err)
	}

	if got, want := sortedText(rec.Requests()), sortedText(want); !slices.Equal(got, want) {
		tb.Errorf("ReconcileEngines asked for\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

func sortedText(requests []any) []string {
	out := make([]string, 0, len(requests))
	for _, r := range requests {
		out = append(out, fmt.Sprintf("%T%+v", r, r))
	}

	slices.Sort(out)

	return out
}
