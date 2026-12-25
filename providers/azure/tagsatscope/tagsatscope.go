// Package tagsatscope holds the Azure Tags resource-provider tag sets
// (Microsoft.Resources/tags/default), one per scope, in a persisted store so
// serve --persist keeps them across a restart, and the Merge/Replace/Delete
// rules of a Tags API patch.
package tagsatscope

import (
	"context"
	"maps"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/memstore"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

// Mock is the tag-set store keyed by the normalized scope.
type Mock struct {
	store *memstore.Store[map[string]string]
}

// New returns an empty tag-set store.
func New() *Mock {
	return &Mock{store: memstore.New[map[string]string]()}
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

// Patch returns current changed by op as a new set that aliases neither
// current nor in. Resource scopes, whose tags live on the resource itself,
// use it to compute the set they write back.
func Patch(current map[string]string, op Op, in map[string]string) map[string]string {
	out := clone(current)

	switch op {
	case OpReplace:
		out = clone(in)
	case OpMerge:
		maps.Copy(out, in)
	case OpDelete:
		// ARM removes each named tag whatever value the request gives it.
		for k := range in {
			delete(out, k)
		}
	}

	return out
}

// clone copies in; a nil in gives an empty, non-nil set.
func clone(in map[string]string) map[string]string {
	out := make(map[string]string, len(in))
	maps.Copy(out, in)

	return out
}
