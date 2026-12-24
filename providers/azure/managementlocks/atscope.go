package managementlocks

import "sort"

// AtScope returns the locks that apply at scope, the ones on it and on every
// scope above it (the $filter=atScope() listing), ordered by (scope, name).
func (m *Mock) AtScope(scope string) []Lock {
	out := m.Covering(scope)

	sort.Slice(out, func(i, j int) bool {
		if out[i].Scope != out[j].Scope {
			return out[i].Scope < out[j].Scope
		}

		return out[i].Name < out[j].Name
	})

	return out
}
