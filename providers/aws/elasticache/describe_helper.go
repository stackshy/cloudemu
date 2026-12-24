package elasticache

import (
	"strings"

	"github.com/stackshy/cloudemu/v2/internal/memstore"
)

// describeStored returns one stored item by id, or every item in id order,
// each rendered through view. The caller holds mu.
func describeStored[V, T any](st *memstore.Store[V], id string, notFound func(string) error, view func(*V) T) ([]T, error) {
	if id != "" {
		v, ok := st.Get(strings.ToLower(id))
		if !ok {
			return nil, notFound(id)
		}

		return []T{view(&v)}, nil
	}

	all := st.SortedValues()
	out := make([]T, 0, len(all))

	for i := range all {
		out = append(out, view(&all[i]))
	}

	return out, nil
}
