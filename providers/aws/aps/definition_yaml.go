package aps

import (
	"bytes"
	"encoding/base64"
	"math"
	"regexp"
	"strconv"
	"time"

	"gopkg.in/yaml.v3"
)

// maxDefinitionBytes is the (non-adjustable) size limit of a rule-groups
// namespace or alert-manager definition file. The same limit is applied to a
// scrape configuration, for which AWS documents none.
const maxDefinitionBytes = 1_000_000

// decodeDefinition decodes the base64 blob a caller sent for a required YAML
// definition.
func decodeDefinition(field, data string) ([]byte, error) {
	if data == "" {
		return nil, validation(field, "%s is required", field)
	}

	raw, err := base64.StdEncoding.DecodeString(data)
	if err != nil {
		return nil, validation(field, "%s is not valid base64: %v", field, err)
	}

	if len(raw) > maxDefinitionBytes {
		return nil, validation(field, "%s must not be larger than %d bytes", field, maxDefinitionBytes)
	}

	return raw, nil
}

// decodeStrictYAML decodes one YAML document into out, rejecting unknown and
// duplicate keys.
func decodeStrictYAML(raw []byte, out any) error {
	dec := yaml.NewDecoder(bytes.NewReader(raw))
	dec.KnownFields(true)

	return dec.Decode(out)
}

// promDurationPattern is the Prometheus duration syntax, e.g. 1h30m. The units
// are optional but ordered.
var promDurationPattern = regexp.MustCompile(
	`^(?:(\d+)y)?(?:(\d+)w)?(?:(\d+)d)?(?:(\d+)h)?(?:(\d+)m)?(?:(\d+)s)?(?:(\d+)ms)?$`)

// promDurationUnits returns the unit of each promDurationPattern group.
func promDurationUnits() []time.Duration {
	const (
		day  = 24 * time.Hour
		week = 7 * day
		year = 365 * day
	)

	return []time.Duration{year, week, day, time.Hour, time.Minute, time.Second, time.Millisecond}
}

// parsePromDuration parses a Prometheus duration. It reports false for a
// malformed or overflowing one.
func parsePromDuration(s string) (time.Duration, bool) {
	if s == "0" {
		return 0, true
	}

	groups := promDurationPattern.FindStringSubmatch(s)
	if s == "" || groups == nil {
		return 0, false
	}

	var total time.Duration

	for i, unit := range promDurationUnits() {
		if groups[i+1] == "" {
			continue
		}

		n, err := strconv.ParseInt(groups[i+1], 10, 64)
		if err != nil || n > (math.MaxInt64-int64(total))/int64(unit) {
			return 0, false
		}

		total += time.Duration(n) * unit
	}

	return total, true
}
