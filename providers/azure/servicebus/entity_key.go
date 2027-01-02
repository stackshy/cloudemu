package servicebus

import "strings"

// entityKey returns the key under which m stores the entity called name, or
// name itself when m holds no such entity. Azure compares the names of queues,
// topics, subscriptions and rules without case, so a name finds the entity
// whatever its casing, and the entity keeps the casing it was created with.
//
// An exact match wins. State saved before names were compared this way can
// hold two keys that differ only in case; each of them is still found by its
// own name, and any other casing finds the smallest of them.
func entityKey[V any](m map[string]V, name string) string {
	if _, ok := m[name]; ok {
		return name
	}

	key := name

	for k := range m {
		if strings.EqualFold(k, name) && (key == name || k < key) {
			key = k
		}
	}

	return key
}

// hasKeyFold reports whether m holds an entity called name, in any casing.
func hasKeyFold[V any](m map[string]V, name string) bool {
	_, ok := m[entityKey(m, name)]

	return ok
}
