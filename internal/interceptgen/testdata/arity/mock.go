// Package arity is the interceptgen golden fixture: one method per result
// list, variadics, unnamed and clashing parameters, excluded and marked
// methods.
package arity

import (
	"context"
	"io"

	cfg "github.com/stackshy/cloudemu/v2/config"
)

// config takes the name the generated file would import config as.
type config struct{}

// Mock is the fixture's provider mock.
type Mock struct {
	clock cfg.Clock
	conf  config
}

// Item has a method, but none that takes a context, so returning it is fine.
type Item struct{ ID string }

// Name is not ctx-first.
func (i *Item) Name() string { return i.ID }

func (m *Mock) None(ctx context.Context, id string) {}

func (m *Mock) Err(ctx context.Context, id string) error { return nil }

func (m *Mock) Value(ctx context.Context) int { return 0 }

func (m *Mock) Get(_ context.Context, id string) (*Item, error) { return &Item{ID: id}, nil }

func (m *Mock) Lookup(ctx context.Context, id string) (*Item, bool) { return nil, false }

func (m *Mock) Page(ctx context.Context, token string, limit int) ([]Item, string, error) {
	return nil, "", nil
}

func (m *Mock) Split(ctx context.Context, s string) (head, tail string, n int, err error) {
	return "", "", 0, nil
}

func (m *Mock) Tag(ctx context.Context, id string, tags ...string) error { return nil }

func (m *Mock) Unnamed(context.Context, string, int) error { return nil }

func (m *Mock) Blank(ctx context.Context, _ string, a string, arg2 string) error { return nil }

func (m *Mock) Shadow(ctx context.Context, intercept string, Item Item) (*Item, error) {
	return nil, nil
}

func (m *Mock) Finish(ctx context.Context, done bool) error { return nil }

func (m *Mock) Read(ctx context.Context, r io.Reader) (io.ReadCloser, error) { return nil, nil }

func (m Mock) ByValue(ctx context.Context) error { return nil }

func (m *Mock) Watch(ctx context.Context) (<-chan Item, map[string][]*Item, error) {
	return nil, nil, nil
}

func (m *Mock) Snapshot(ctx context.Context) error { return nil }

func (m *Mock) ReconcileEngines(ctx context.Context) error { return nil }

func (m *Mock) Restore(ctx context.Context) error { return nil }

func (m *Mock) Close(ctx context.Context) error { return nil }

func (m *Mock) Tick(ctx context.Context) {}

func (m *Mock) Generation(ctx context.Context) uint64 { return 0 }

// Reconcile is called by the engine loop, never by a request.
//
//cloudemu:nointercept engine reconcile runs outside any request
func (m *Mock) Reconcile(ctx context.Context) error { return nil }

// SetClock is not ctx-first, so it stays promoted from Mock.
func (m *Mock) SetClock(c cfg.Clock) { m.clock = c }

func (m *Mock) unexported(ctx context.Context) error { return nil }

type other struct{}

// Get is not a Mock method.
func (o *other) Get(ctx context.Context) error { return nil }
