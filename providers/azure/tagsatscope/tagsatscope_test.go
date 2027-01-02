package tagsatscope

import (
	"context"
	"errors"
	"maps"
	"strconv"
	"sync"
	"testing"
	"time"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/scope"
	"github.com/stackshy/cloudemu/v2/services/tagsatscope/driver"
)

// TestMoveTree re-keys a scope and its children onto the new id and leaves a
// sibling that only shares a name prefix alone.
func TestMoveTree(t *testing.T) {
	m := New()
	m.Set("subscriptions/s/resourceGroups/rg1/providers/P/t/a", map[string]string{"k": "a"})
	m.Set("subscriptions/s/resourceGroups/rg1/providers/P/t/a/c/x", map[string]string{"k": "child"})
	m.Set("subscriptions/s/resourceGroups/rg1/providers/P/t/ab", map[string]string{"k": "ab"})

	if err := m.MoveTree(t.Context(), scope.Move{
		ResourceID: "/subscriptions/s/resourceGroups/RG1/providers/P/t/A",
		OldRoot:    "/subscriptions/s/resourceGroups/RG1",
		NewRoot:    "/subscriptions/s/resourceGroups/rg2",
	}); err != nil {
		t.Fatal(err)
	}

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
	for in, want := range map[string]driver.Op{"": driver.OpMerge, "merge": driver.OpMerge, "REPLACE": driver.OpReplace, "Delete": driver.OpDelete} {
		if got, err := driver.ParseOp(in); err != nil || got != want {
			t.Errorf("ParseOp(%q) = %q, %v; want %q", in, got, err, want)
		}
	}

	if _, err := driver.ParseOp("Bogus"); !cerrors.IsInvalidArgument(err) {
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

	got := m.Apply(ctx, "subscriptions/s", driver.OpMerge, in)
	in["a"] = "changed"
	got["b"] = "changed"

	steps := []struct {
		op   driver.Op
		tags map[string]string
		want map[string]string
	}{
		{driver.OpMerge, nil, map[string]string{"a": "1", "b": "2"}},
		{driver.OpMerge, map[string]string{"b": "3", "c": "4"}, map[string]string{"a": "1", "b": "3", "c": "4"}},
		{driver.OpDelete, map[string]string{"a": "not-the-value", "zz": ""}, map[string]string{"b": "3", "c": "4"}},
		{driver.OpReplace, map[string]string{"d": "5"}, map[string]string{"d": "5"}},
		{driver.OpReplace, nil, map[string]string{}},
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
			m.Apply(ctx, "subscriptions/s", driver.OpMerge, map[string]string{"k" + strconv.Itoa(i): "v"})
		})
	}

	wg.Wait()

	if got := m.Get("subscriptions/s"); len(got) != writers {
		t.Fatalf("after %d concurrent merges the set has %d keys: %v", writers, len(got), got)
	}

	for i := range writers {
		wg.Go(func() {
			m.Apply(ctx, "subscriptions/s", driver.OpDelete, map[string]string{"k" + strconv.Itoa(i): ""})
		})
		wg.Go(func() { m.Delete("subscriptions/s") })
	}

	wg.Wait()

	if got := m.Get("subscriptions/s"); len(got) != 0 {
		t.Fatalf("after concurrent deletes the set is %v, want empty", got)
	}
}

// TestPatchFoldsTagNames: a tag name matches in any casing, one tag remains per
// name with the casing of the merge, and the value keeps its own casing.
func TestPatchFoldsTagNames(t *testing.T) {
	current := map[string]string{"env": "dev", "team": "x"}

	for _, tc := range []struct {
		op   driver.Op
		in   map[string]string
		want map[string]string
	}{
		{driver.OpMerge, map[string]string{"Env": "Prod"}, map[string]string{"Env": "Prod", "team": "x"}},
		{driver.OpMerge, map[string]string{"ENV": "a", "env": "b"}, map[string]string{"env": "b", "team": "x"}},
		{driver.OpDelete, map[string]string{"TEAM": "other"}, map[string]string{"env": "dev"}},
	} {
		if got := Patch(current, tc.op, tc.in); !maps.Equal(got, tc.want) {
			t.Errorf("Patch(%v, %s, %v) = %v, want %v", current, tc.op, tc.in, got, tc.want)
		}
	}

	if len(current) != 2 || current["env"] != "dev" {
		t.Errorf("Patch changed its input: %v", current)
	}
}

// TestCheckScope: a tag set cannot carry tags; every other scope can.
func TestCheckScope(t *testing.T) {
	for _, s := range []string{
		"subscriptions/s/providers/Microsoft.Resources/tags/default",
		"/subscriptions/s/resourceGroups/rg/providers/microsoft.resources/TAGS/default/",
	} {
		if err := driver.CheckScope(s); !cerrors.IsInvalidArgument(err) {
			t.Errorf("CheckScope(%q) = %v, want InvalidArgument", s, err)
		}
	}

	for _, s := range []string{
		"subscriptions/s",
		"subscriptions/s/resourceGroups/tags",
		"subscriptions/s/resourceGroups/rg/providers/Microsoft.Resources/deployments/tags",
	} {
		if err := driver.CheckScope(s); err != nil {
			t.Errorf("CheckScope(%q) = %v, want nil", s, err)
		}
	}
}

// fakeResource is a resource whose tags live outside the store. Its read and
// write are two steps, as they are through a real resource's own provider.
type fakeResource struct {
	mu     sync.Mutex
	tags   map[string]string
	setErr error
	onRead func()
}

func (r *fakeResource) Tags(context.Context) (map[string]string, error) {
	if r.onRead != nil {
		r.onRead()
	}

	r.mu.Lock()
	defer r.mu.Unlock()

	return maps.Clone(r.tags), nil
}

func (r *fakeResource) SetTags(_ context.Context, tags map[string]string) error {
	r.mu.Lock()
	defer r.mu.Unlock()

	if r.setErr != nil {
		return r.setErr
	}

	r.tags = tags

	return nil
}

// TestApplyToResourceConcurrent: concurrent merges of distinct keys into one
// resource all land, whatever casing the callers spell its id in. Run with
// -race.
func TestApplyToResourceConcurrent(t *testing.T) {
	m := New()
	res := &fakeResource{}
	ids := []string{"subscriptions/s/resourceGroups/rg", "/Subscriptions/S/resourcegroups/RG/"}

	const writers = 64

	var wg sync.WaitGroup

	for i := range writers {
		wg.Go(func() {
			if _, err := m.ApplyToResource(context.Background(), ids[i%len(ids)], driver.OpMerge,
				map[string]string{"k" + strconv.Itoa(i): "v"}, res); err != nil {
				t.Errorf("merge %d: %v", i, err)
			}
		})
	}

	wg.Wait()

	if len(res.tags) != writers {
		t.Fatalf("after %d concurrent merges the resource has %d tags", writers, len(res.tags))
	}

	if len(m.turns) != 0 {
		t.Fatalf("scopes still taken after every change: %v", m.turns)
	}
}

// TestApplyToResourceWaits: a change waits only for its own resource, a caller
// whose ctx ends while it waits changes nothing, and a failed write is
// returned and frees the resource.
func TestApplyToResourceWaits(t *testing.T) {
	m := New()
	reading, proceed := make(chan struct{}), make(chan struct{})
	slow := &fakeResource{onRead: func() { close(reading); <-proceed }}
	slowDone := make(chan error, 1)

	go func() {
		_, err := m.ApplyToResource(context.Background(), "a", driver.OpMerge, map[string]string{"k": "slow"}, slow)
		slowDone <- err
	}()

	<-reading

	other := &fakeResource{}
	if _, err := m.ApplyToResource(context.Background(), "b", driver.OpMerge, map[string]string{"k": "v"}, other); err != nil {
		t.Fatalf("change to another resource: %v", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()

	blocked := &fakeResource{}
	if _, err := m.ApplyToResource(ctx, "a", driver.OpMerge, map[string]string{"k": "v"}, blocked); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("change to a taken resource = %v, want the ctx error", err)
	}

	if len(blocked.tags) != 0 {
		t.Fatalf("a change that never got its turn wrote %v", blocked.tags)
	}

	close(proceed)

	if err := <-slowDone; err != nil {
		t.Fatalf("slow change: %v", err)
	}

	failing := &fakeResource{setErr: cerrors.New(cerrors.FailedPrecondition, "locked")}
	if _, err := m.ApplyToResource(context.Background(), "a", driver.OpReplace, nil, failing); !errors.Is(err, failing.setErr) {
		t.Fatalf("refused write = %v, want the resource's error", err)
	}

	failing.setErr = nil
	if _, err := m.ApplyToResource(context.Background(), "a", driver.OpMerge, map[string]string{"k": "v"}, failing); err != nil {
		t.Fatalf("change after a refused write: %v", err)
	}
}

// TestPurgeTree clears the tags of a deleted resource and its children, and
// keeps those of a sibling that only shares a name prefix.
func TestPurgeTree(t *testing.T) {
	m := New()
	for _, id := range []string{"a", "a/c/x", "ab"} {
		m.Set("subscriptions/s/resourceGroups/rg1/providers/P/t/"+id, map[string]string{"k": id})
	}

	if err := m.PurgeTree(t.Context(), "/subscriptions/s/resourceGroups/RG1/providers/P/t/A"); err != nil {
		t.Fatal(err)
	}

	for id, want := range map[string]int{"a": 0, "a/c/x": 0, "ab": 1} {
		if got := m.Get("subscriptions/s/resourceGroups/rg1/providers/P/t/" + id); len(got) != want {
			t.Errorf("tags of %s = %v, want %d", id, got, want)
		}
	}
}

// mergingResource models a resource whose non-empty PATCH merges tags and whose
// empty non-nil PATCH clears them.
type mergingResource struct {
	mu     sync.Mutex
	tags   map[string]string
	setErr error
}

func (r *mergingResource) Tags(context.Context) (map[string]string, error) {
	r.mu.Lock()
	defer r.mu.Unlock()

	return maps.Clone(r.tags), nil
}

func (r *mergingResource) SetTags(_ context.Context, tags map[string]string) error {
	r.mu.Lock()
	defer r.mu.Unlock()

	if r.setErr != nil {
		return r.setErr
	}

	if len(tags) == 0 {
		r.tags = map[string]string{}
		return nil
	}

	if r.tags == nil {
		r.tags = map[string]string{}
	}

	maps.Copy(r.tags, tags)

	return nil
}

// TestApplyToResourceDropsKeysOnMergingResource checks that Delete, Replace and
// case-folding Merge drop stale keys on a merging resource, while a refused
// write never clears existing tags.
func TestApplyToResourceDropsKeysOnMergingResource(t *testing.T) {
	ctx := context.Background()
	m := New()
	res := &mergingResource{tags: map[string]string{"a": "1", "b": "2"}}

	got, err := m.ApplyToResource(ctx, "s/rg/res", driver.OpDelete, map[string]string{"a": "1"}, res)
	if err != nil {
		t.Fatalf("Delete: %v", err)
	}

	if !maps.Equal(got, map[string]string{"b": "2"}) || !maps.Equal(res.tags, map[string]string{"b": "2"}) {
		t.Fatalf("after Delete: got %v, stored %v; want map[b:2]", got, res.tags)
	}

	got, err = m.ApplyToResource(ctx, "s/rg/res", driver.OpReplace, map[string]string{"c": "3"}, res)
	if err != nil {
		t.Fatalf("Replace: %v", err)
	}

	if !maps.Equal(got, map[string]string{"c": "3"}) || !maps.Equal(res.tags, map[string]string{"c": "3"}) {
		t.Fatalf("after Replace: got %v, stored %v; want map[c:3]", got, res.tags)
	}

	got, err = m.ApplyToResource(ctx, "s/rg/res", driver.OpMerge, map[string]string{"C": "4"}, res)
	if err != nil {
		t.Fatalf("Merge case-fold: %v", err)
	}

	if !maps.Equal(got, map[string]string{"C": "4"}) || !maps.Equal(res.tags, map[string]string{"C": "4"}) {
		t.Fatalf("after case-fold Merge: got %v, stored %v; want map[C:4]", got, res.tags)
	}

	// A write refused by validation or a lock must leave stored tags intact.
	res.setErr = cerrors.New(cerrors.InvalidArgument, "bad tag")
	if _, err := m.ApplyToResource(ctx, "s/rg/res", driver.OpReplace, map[string]string{"x": "1"}, res); !errors.Is(err, res.setErr) {
		t.Fatalf("refused Replace error = %v, want %v", err, res.setErr)
	}

	if !maps.Equal(res.tags, map[string]string{"C": "4"}) {
		t.Fatalf("tags after refused Replace = %v, want map[C:4]", res.tags)
	}
}

// failingRewrite refuses the first write that follows a clear.
type failingRewrite struct {
	mergingResource
	cleared, refused bool
	err              error
}

func (r *failingRewrite) SetTags(ctx context.Context, tags map[string]string) error {
	if r.cleared && !r.refused {
		r.refused = true
		return r.err
	}

	r.cleared = r.cleared || len(tags) == 0

	return r.mergingResource.SetTags(ctx, tags)
}

// TestApplyToResourceRestoresTagsWhenRewriteFails checks that a failure between
// the clear and the rewrite leaves the old tags.
func TestApplyToResourceRestoresTagsWhenRewriteFails(t *testing.T) {
	old := map[string]string{"a": "1", "b": "2"}
	res := &failingRewrite{
		mergingResource: mergingResource{tags: maps.Clone(old)},
		err:             cerrors.New(cerrors.Unavailable, "injected"),
	}

	_, err := New().ApplyToResource(context.Background(), "s/rg/res", driver.OpDelete, map[string]string{"a": "1"}, res)
	// The restore worked, so the resource's error comes back as it is.
	if err != res.err { //nolint:errorlint // the error must not be wrapped
		t.Fatalf("error = %v, want %v", err, res.err)
	}

	if !maps.Equal(res.tags, old) {
		t.Fatalf("tags = %v, want %v", res.tags, old)
	}
}
