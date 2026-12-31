// Package protoduration reads the proto3 JSON form of a duration.
package protoduration

import (
	"strings"
	"time"
)

// Parse reads a google.protobuf.Duration in its JSON form: decimal
// seconds with the suffix "s" and an optional leading sign, such as "60s",
// "+60s" or "1.5s".
func Parse(s string) (time.Duration, bool) {
	seconds, ok := strings.CutSuffix(s, "s")
	if !ok || strings.Trim(seconds, "+-.0123456789") != "" {
		return 0, false
	}

	d, err := time.ParseDuration(s)

	return d, err == nil
}
