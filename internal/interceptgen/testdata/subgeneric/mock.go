// Package subgeneric returns generic pagers held in a map.
package subgeneric

import "context"

type Mock struct{}

type Pager[T any] struct{ items []T }

func (p *Pager[T]) Next(ctx context.Context) ([]T, error) { return p.items, nil }

func (m *Mock) Pagers(ctx context.Context) (map[string]*Pager[string], error) { return nil, nil }
