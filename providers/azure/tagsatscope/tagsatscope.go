// Package tagsatscope holds the Azure Tags resource-provider tag sets
// (Microsoft.Resources/tags/default), one per scope, in a persisted store so
// serve --persist keeps them across a restart, and the Merge/Replace/Delete
// rules of a Tags API patch, for these sets and for tags that live on a
// resource.
package tagsatscope

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"
	"sync"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/memstore"
	"github.com/stackshy/cloudemu/v2/services/scope"
	"github.com/stackshy/cloudemu/v2/services/tagsatscope/driver"
)

var _ scope.ExtensionMember = (*Mock)(nil)

// Mock is the tag-set store keyed by the normalized scope.
type Mock struct {
	store *memstore.Store[map[string]string]

	// turns holds each resource whose tags are being changed; its channel
	// closes when the change is done. turnsMu guards the map alone and is
	// never held while a change runs.
	turnsMu sync.Mutex
	turns   map[string]chan struct{}

	writes *memstore.Counter // of the whole state, for Generation
}

// New returns an empty tag-set store.
func New() *Mock {
	writes := memstore.NewCounter()
	counted := memstore.WithCounter(writes)

	return &Mock{writes: writes, store: memstore.New[map[string]string](counted), turns: map[string]chan struct{}{}}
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

// Purge drops the tag set of the resource group and of every
// resource inside it, so a resource-group delete leaves no tags behind for a
// later group or resource of the same name.
func (m *Mock) Purge(_ context.Context, in scope.Scope) error {
	for _, k := range m.store.Keys() {
		if scope.IDInResourceGroup(k, in.Subscription, in.ResourceGroup) {
			m.store.Delete(k)
		}
	}

	return nil
}

// PurgeTree clears the tag set at the ARM id and at every scope nested under
// it, compared case-insensitively and bounded by a slash, so a deleted
// resource or resource group leaves no stale tags for a same-named successor.
//
//cloudemu:nointercept part of the delete of a resource, not a tag operation
func (m *Mock) PurgeTree(_ context.Context, id string) error {
	target := strings.ToLower(strings.Trim(id, "/"))
	if target == "" {
		return nil
	}

	prefix := target + "/"

	for _, key := range m.store.Keys() {
		lk := strings.ToLower(strings.Trim(key, "/"))
		if lk == target || strings.HasPrefix(lk, prefix) {
			m.store.Delete(key)
		}
	}

	return nil
}

// MoveTree re-keys the tag set of a resource that moved to another resource
// group, and of every scope nested under it, into the new group. Only the
// group root of each key changes (see scope.Move.Apply).
//
//cloudemu:nointercept part of a resource move, not a tag operation
func (m *Mock) MoveTree(_ context.Context, mv scope.Move) error {
	for _, key := range m.store.Keys() {
		moved, ok := mv.Apply(key)
		if !ok || moved == key {
			continue
		}

		tags, _ := m.store.Get(key)
		m.store.Delete(key)
		m.store.Set(moved, tags)
	}

	return nil
}

// Apply changes the tag set at scopeID by op in one store step and returns a
// copy of the new set, so concurrent patches never lose each other's keys.
func (m *Mock) Apply(_ context.Context, scopeID string, op driver.Op, tags map[string]string) map[string]string {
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

// ApplyToResource changes the tags of the resource at scopeID by op and
// returns a copy of the new set. The read and the write are two calls to the
// resource, so changes to one resource take turns and never lose each other's
// keys. A caller whose ctx ends while it waits gets the ctx error and changes
// nothing. An error of res is returned as it is.
func (m *Mock) ApplyToResource(
	ctx context.Context, scopeID string, op driver.Op, tags map[string]string, res driver.ResourceTags,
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
	if err := Validate(next); err != nil {
		return nil, err
	}

	if err := res.SetTags(ctx, maps.Clone(next)); err != nil {
		return nil, err
	}

	return next, nil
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

const (
	maxTags      = 50
	maxNameLen   = 512
	maxValueLen  = 256
	invalidChars = "<>%&\\?/"
)

// Validate checks a tag set against Azure's tag rules: at most 50 tags,
// names of 1 to 512 characters without < > % & \\ ? /, values up to 256
// characters, and no two names that differ only in case.
func Validate(tags map[string]string) error {
	if len(tags) > maxTags {
		return cerrors.Newf(cerrors.InvalidArgument,
			"too many tags: %d given, at most %d allowed", len(tags), maxTags)
	}

	seen := make(map[string]string, len(tags))

	for _, name := range slices.Sorted(maps.Keys(tags)) {
		if err := ValidateName(name); err != nil {
			return err
		}

		if len(tags[name]) > maxValueLen {
			return cerrors.Newf(cerrors.InvalidArgument,
				"the value of tag '%s' is too long: at most %d characters", name, maxValueLen)
		}

		if other, ok := seen[strings.ToLower(name)]; ok {
			return cerrors.Newf(cerrors.InvalidArgument,
				"tag names '%s' and '%s' differ only in case; tag names are case-insensitive", other, name)
		}

		seen[strings.ToLower(name)] = name
	}

	return nil
}

// ValidateName checks one tag name against Azure's rules.
func ValidateName(name string) error {
	switch {
	case name == "" || len(name) > maxNameLen:
		return cerrors.Newf(cerrors.InvalidArgument,
			"the tag name '%s' is invalid: 1 to %d characters", name, maxNameLen)
	case strings.ContainsAny(name, invalidChars):
		return cerrors.Newf(cerrors.InvalidArgument,
			"the tag name '%s' is invalid: it cannot contain %s", name, fmt.Sprintf("%q", invalidChars))
	default:
		return nil
	}
}

// Patch returns current changed by op as a new set that aliases neither
// current nor in. Tag names are case-insensitive: a merge replaces the tag a
// name already has and keeps the casing it was given, a delete removes the tag
// in any casing. Values are case-sensitive.
func Patch(current map[string]string, op driver.Op, in map[string]string) map[string]string {
	out := clone(current)

	switch op {
	case driver.OpReplace:
		out = clone(in)
	case driver.OpMerge:
		// Sorted, so names of in that differ only in case always end the same.
		for _, name := range slices.Sorted(maps.Keys(in)) {
			deleteFold(out, name)
			out[name] = in[name]
		}
	case driver.OpDelete:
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
