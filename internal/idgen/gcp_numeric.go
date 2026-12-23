package idgen

import (
	"hash/fnv"
	"math"
	"strconv"
)

// GCPNumericID returns the stable numeric id GCP APIs report for a resource,
// derived from its driver id. The top bit is cleared so it fits an int64.
func GCPNumericID(driverID string) string {
	h := fnv.New64a()
	_, _ = h.Write([]byte(driverID))

	return strconv.FormatUint(h.Sum64()&math.MaxInt64, 10)
}
