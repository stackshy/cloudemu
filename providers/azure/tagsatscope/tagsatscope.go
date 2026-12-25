// Package tagsatscope holds the Azure Tags resource-provider tag sets
// (Microsoft.Resources/tags/default), one per scope, in a persisted store so
// serve --persist keeps them across a restart, and the Merge/Replace/Delete
// rules of a Tags API patch, for these sets and for tags that live on a
// resource.
package tagsatscope

import (
	"context"
	"maps"
	"slices"
	"strings"
	"sync"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/memstore"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

// tagsType is the resource type of a tag set.
const tagsType = "/providers/Microsoft.Resources/tags/"

// Mock is the tag-set store keyed by the normalized scope.
type Mock struct {
	store *memstore.Store[map[string]string]

	// turns holds each resource whose tags are being changed; its channel
	// closes when the change is done. turnsMu guards the map alone and is
	// never held while a change runs.
	turnsMu sync.Mutex
	turns   map[string]chan struct{}
}

// New returns an empty tag-set store.
func New() *Mock {
	return &Mock{store: memstore.New[map[string]string](), turns: map[string]chan struct{}{}}
}

// Get returns a copy of the tag set at scope. An unknown scope has an empty set.
func (m *Mock) Get(scope string) map[string]string {
	tags, _ := m.store.Get(scope)

	out := make(map[string]string, len(tags))
	maps.Copy(out, tags)

	return out
}

// Set replaces the tag set at scope with a copy of tags.
func (m *Mock) Set(scope string, tags map[string]string) {
	stored := make(map[string]string, len(tags))
	maps.Copy(stored, tags)
	m.store.Set(scope, stored)
}

// Delete clears the tag set at scope.
func (m *Mock) Delete(scope string) {
	m.store.Delete(scope)
}

// PurgeResourceGroup drops the tag set of the resource group and of every
// resource inside it, so a resource-group delete leaves no tags behind for a
// later group or resource of the same name.
func (m *Mock) PurgeResourceGroup(_ context.Context, subscription, resourceGroup string) error {
	for _, k := range m.store.Keys() {
		if scope.IDInResourceGroup(k, subscription, resourceGroup) {
			m.store.Delete(k)
		}
	}

	return nil
}

// EvictTree clears the tag set at the ARM id and at every scope nested under
// it, compared case-insensitively and bounded by a slash, so a deleted
// resource or resource group leaves no stale tags for a same-named successor.
func (m *Mock) EvictTree(id string) {
	target := strings.ToLower(strings.Trim(id, "/"))
	if target == "" {
		return
	}

	prefix := target + "/"

	for _, key := range m.store.Keys() {
		lk := strings.ToLower(strings.Trim(key, "/"))
		if lk == target || strings.HasPrefix(lk, prefix) {
			m.store.Delete(key)
		}
	}
}

// MoveTree re-keys the tag set of a resource that moved to another resource
// group, and of every scope nested under it, into the new group. Only the
// group root of each key changes (see scope.Move.Apply).
func (m *Mock) MoveTree(mv scope.Move) {
	for _, key := range m.store.Keys() {
		moved, ok := mv.Apply(key)
		if !ok || moved == key {
			continue
		}

		tags, _ := m.store.Get(key)
		m.store.Delete(key)
		m.store.Set(moved, tags)
	}
}

// Op is the operation of a Tags API PATCH (TagsPatchResource.operation).
type Op string

const (
	OpMerge   Op = "Merge"
	OpReplace Op = "Replace"
	OpDelete  Op = "Delete"
)

// ParseOp reads a PATCH operation in any case. An empty operation is Merge,
// as in ARM; any other unknown one is InvalidArgument.
func ParseOp(s string) (Op, error) {
	for _, op := range []Op{OpMerge, OpReplace, OpDelete} {
		if strings.EqualFold(s, string(op)) {
			return op, nil
		}
	}

	if s == "" {
		return OpMerge, nil
	}

	return "", cerrors.Newf(cerrors.InvalidArgument, "unsupported tags patch operation: %s", s)
}

// Apply changes the tag set at scopeID by op in one store step and returns a
// copy of the new set, so concurrent patches never lose each other's keys.
func (m *Mock) Apply(_ context.Context, scopeID string, op Op, tags map[string]string) map[string]string {
	var out map[string]string

	change := func(cur map[string]string) map[string]string {
		next := Patch(cur, op, tags)
		out = maps.Clone(next)

		return next
	}

	// Update covers a stored set and SetIfAbsent a new one. A delete between
	// the two only sends the loop round again.
	for {
		if m.store.Update(scopeID, change) || m.store.SetIfAbsent(scopeID, change(nil)) {
			return out
		}
	}
}

// ResourceTags reads and writes the tags of one resource, in whichever
// provider holds it.
type ResourceTags interface {
	Tags(ctx context.Context) (map[string]string, error)
	SetTags(ctx context.Context, tags map[string]string) error
}

// ApplyToResource changes the tags of the resource at scopeID by op and
// returns a copy of the new set. The read and the write are two calls to the
// resource, so changes to one resource take turns and never lose each other's
// keys. A caller whose ctx ends while it waits gets the ctx error and changes
// nothing. An error of res is returned as it is.
func (m *Mock) ApplyToResource(
	ctx context.Context, scopeID string, op Op, tags map[string]string, res ResourceTags,
) (map[string]string, error) {
	done, err := m.takeTurn(ctx, strings.ToLower(strings.Trim(scopeID, "/")))
	if err != nil {
		return nil, err
	}
	defer done()

	current, err := res.Tags(ctx)
	if err != nil {
		return nil, err
	}

	next := Patch(current, op, tags)
	if err := res.SetTags(ctx, maps.Clone(next)); err != nil {
		return nil, err
	}

	return next, nil
}

// CheckScope rejects a scope that is itself a tag set: tags are not a taggable
// resource.
func CheckScope(scopeID string) error {
	if strings.Contains(strings.ToLower("/"+strings.Trim(scopeID, "/")+"/"), strings.ToLower(tagsType)) {
		return cerrors.Newf(cerrors.InvalidArgument, "the scope %q is a tags resource, which does not support tags", scopeID)
	}

	return nil
}

// takeTurn waits until no other change to the resource id runs, or ctx ends.
// The caller calls done to let the next change in.
func (m *Mock) takeTurn(ctx context.Context, id string) (done func(), err error) {
	mine := make(chan struct{})

	for {
		held := m.holdTurn(id, mine)
		if held == nil {
			return func() { m.endTurn(id, mine) }, nil
		}

		select {
		case <-held:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
}

// holdTurn records mine as the change running on id, or returns the channel of
// the one that already is.
func (m *Mock) holdTurn(id string, mine chan struct{}) <-chan struct{} {
	m.turnsMu.Lock()
	defer m.turnsMu.Unlock()

	if held, ok := m.turns[id]; ok {
		return held
	}

	m.turns[id] = mine

	return nil
}

func (m *Mock) endTurn(id string, mine chan struct{}) {
	m.turnsMu.Lock()
	defer m.turnsMu.Unlock()

	delete(m.turns, id)
	close(mine)
}

// Patch returns current changed by op as a new set that aliases neither
// current nor in. Tag names are case-insensitive: a merge replaces the tag a
// name already has and keeps the casing it was given, a delete removes the tag
// in any casing. Values are case-sensitive.
func Patch(current map[string]string, op Op, in map[string]string) map[string]string {
	out := clone(current)

	switch op {
	case OpReplace:
		out = clone(in)
	case OpMerge:
		// Sorted, so names of in that differ only in case always end the same.
		for _, name := range slices.Sorted(maps.Keys(in)) {
			deleteFold(out, name)
			out[name] = in[name]
		}
	case OpDelete:
		// ARM removes each named tag whatever value the request gives it.
		for name := range in {
			deleteFold(out, name)
		}
	}

	return out
}

// deleteFold removes the tag called name in any casing.
func deleteFold(tags map[string]string, name string) {
	maps.DeleteFunc(tags, func(k, _ string) bool { return strings.EqualFold(k, name) })
}

// clone copies in; a nil in gives an empty, non-nil set.
func clone(in map[string]string) map[string]string {
	out := make(map[string]string, len(in))
	maps.Copy(out, in)

	return out
}
