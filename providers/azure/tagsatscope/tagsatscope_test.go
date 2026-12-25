package tagsatscope

import (
	"context"
	"maps"
	"strconv"
	"sync"
	"testing"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

// TestMoveTree re-keys a scope and its children onto the new id and leaves a
// sibling that only shares a name prefix alone.
func TestMoveTree(t *testing.T) {
	m := New()
	m.Set("subscriptions/s/resourceGroups/rg1/providers/P/t/a", map[string]string{"k": "a"})
	m.Set("subscriptions/s/resourceGroups/rg1/providers/P/t/a/c/x", map[string]string{"k": "child"})
	m.Set("subscriptions/s/resourceGroups/rg1/providers/P/t/ab", map[string]string{"k": "ab"})

	m.MoveTree(scope.Move{
		ResourceID: "/subscriptions/s/resourceGroups/RG1/providers/P/t/A",
		OldRoot:    "/subscriptions/s/resourceGroups/RG1",
		NewRoot:    "/subscriptions/s/resourceGroups/rg2",
	})

	if got := m.Get("subscriptions/s/resourceGroups/rg2/providers/P/t/a"); got["k"] != "a" {
		t.Errorf("moved scope = %v", got)
	}

	if got := m.Get("subscriptions/s/resourceGroups/rg2/providers/P/t/a/c/x"); got["k"] != "child" {
		t.Errorf("moved child = %v", got)
	}

	if got := m.Get("subscriptions/s/resourceGroups/rg1/providers/P/t/a"); len(got) != 0 {
		t.Errorf("old scope left behind: %v", got)
	}

	if got := m.Get("subscriptions/s/resourceGroups/rg1/providers/P/t/ab"); got["k"] != "ab" {
		t.Errorf("prefix sibling moved: %v", got)
	}
}

// TestParseOp accepts the three operations in any case and the empty one as
// Merge, and rejects anything else as InvalidArgument.
func TestParseOp(t *testing.T) {
	for in, want := range map[string]Op{"": OpMerge, "merge": OpMerge, "REPLACE": OpReplace, "Delete": OpDelete} {
		if got, err := ParseOp(in); err != nil || got != want {
			t.Errorf("ParseOp(%q) = %q, %v; want %q", in, got, err, want)
		}
	}

	if _, err := ParseOp("Bogus"); !cerrors.IsInvalidArgument(err) {
		t.Errorf("ParseOp(Bogus) error = %v, want InvalidArgument", err)
	}
}

// TestApplyOps: Merge adds and overwrites, Delete drops the named keys
// whatever their value, Replace swaps the whole set, and neither the stored
// set nor the result aliases the caller's maps.
func TestApplyOps(t *testing.T) {
	ctx := context.Background()
	m := New()
	in := map[string]string{"a": "1", "b": "2"}

	got := m.Apply(ctx, "subscriptions/s", OpMerge, in)
	in["a"] = "changed"
	got["b"] = "changed"

	steps := []struct {
		op   Op
		tags map[string]string
		want map[string]string
	}{
		{OpMerge, nil, map[string]string{"a": "1", "b": "2"}},
		{OpMerge, map[string]string{"b": "3", "c": "4"}, map[string]string{"a": "1", "b": "3", "c": "4"}},
		{OpDelete, map[string]string{"a": "not-the-value", "zz": ""}, map[string]string{"b": "3", "c": "4"}},
		{OpReplace, map[string]string{"d": "5"}, map[string]string{"d": "5"}},
		{OpReplace, nil, map[string]string{}},
	}

	for i, s := range steps {
		res := m.Apply(ctx, "subscriptions/s", s.op, s.tags)
		if !maps.Equal(res, s.want) || !maps.Equal(m.Get("subscriptions/s"), s.want) {
			t.Fatalf("step %d %s: result %v, stored %v; want %v", i, s.op, res, m.Get("subscriptions/s"), s.want)
		}
	}
}

// TestApplyConcurrent: concurrent merges of distinct keys at one scope all
// land, and concurrent deletes of them, racing a reset of the scope, leave it
// empty. Run with -race.
func TestApplyConcurrent(t *testing.T) {
	ctx := context.Background()
	m := New()

	const writers = 64

	var wg sync.WaitGroup

	for i := range writers {
		wg.Go(func() {
			m.Apply(ctx, "subscriptions/s", OpMerge, map[string]string{"k" + strconv.Itoa(i): "v"})
		})
	}

	wg.Wait()

	if got := m.Get("subscriptions/s"); len(got) != writers {
		t.Fatalf("after %d concurrent merges the set has %d keys: %v", writers, len(got), got)
	}

	for i := range writers {
		wg.Go(func() {
			m.Apply(ctx, "subscriptions/s", OpDelete, map[string]string{"k" + strconv.Itoa(i): ""})
		})
		wg.Go(func() { m.Delete("subscriptions/s") })
	}

	wg.Wait()

	if got := m.Get("subscriptions/s"); len(got) != 0 {
		t.Fatalf("after concurrent deletes the set is %v, want empty", got)
	}
}
