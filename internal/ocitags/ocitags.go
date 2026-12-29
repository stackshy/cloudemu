// Package ocitags holds what the OCI services share about tags.
package ocitags

import "maps"

// CloneDefined returns a deep copy of defined tags: namespace, key, value.
func CloneDefined(in map[string]map[string]string) map[string]map[string]string {
	out := maps.Clone(in)
	for namespace, tags := range out {
		out[namespace] = maps.Clone(tags)
	}

	return out
}
