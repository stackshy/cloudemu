package emr

import (
	"cmp"
	"slices"
	"strconv"
	"strings"
)

// release is a parsed EMR release label: major, minor and patch.
type release [3]int

// parseRelease reads "emr-6.15.0" or "6.15.0". ok is false for anything else,
// including the empty label of an AMI-version cluster.
func parseRelease(label string) (r release, ok bool) {
	parts := strings.Split(strings.TrimPrefix(label, "emr-"), ".")
	if len(parts) != len(r) {
		return r, false
	}

	for i, p := range parts {
		n, err := strconv.Atoi(p)
		if err != nil {
			return r, false
		}

		r[i] = n
	}

	return r, true
}

func (r release) compare(o release) int {
	return cmp.Or(cmp.Compare(r[0], o[0]), cmp.Compare(r[1], o[1]), cmp.Compare(r[2], o[2]))
}

// atLeast reports whether label is minimum or later and none of the excluded
// releases. A cluster without a label is not restricted.
func atLeast(label, minimum string, excluded ...string) bool {
	r, ok := parseRelease(label)
	if !ok {
		return true
	}

	least, _ := parseRelease(minimum)

	return r.compare(least) >= 0 && !slices.Contains(excluded, label)
}

// Release requirements from the EMR Management Guide.
func supportsCancelSteps(label string) bool   { return atLeast(label, "emr-4.8.0", "emr-5.0.0") }
func supportsCancelRunning(label string) bool { return atLeast(label, "emr-5.28.0") }
func supportsManagedScaling(label string) bool {
	return atLeast(label, "emr-5.30.0", "emr-6.0.0")
}
func supportsFleets(label string) bool {
	return atLeast(label, "emr-4.8.0", "emr-5.0.0", "emr-5.0.1", "emr-5.0.2", "emr-5.0.3")
}
