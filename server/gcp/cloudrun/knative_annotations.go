package cloudrun

import (
	"encoding/json"
	"strconv"

	"github.com/stackshy/cloudemu/v2/services/cloudrun/driver"
)

// unreadableAnnotations lists the values that cannot be read into the typed
// field their annotation holds, for the provider to refuse.
func unreadableAnnotations(sets ...map[string]string) []driver.UnreadableValue {
	var out []driver.UnreadableValue

	const integer = "an integer"

	number := func(v string) bool { _, err := strconv.Atoi(v); return err == nil }
	checks := []struct {
		key, want string
		ok        func(string) bool
	}{
		{annServiceMin, integer, number},
		{annServiceMax, integer, number},
		{annManualCount, integer, number},
		{annMinScale, integer, number},
		{annMaxScale, integer, number},
		{annShutdownHours, integer, number},
		{annGPURedundancy, "true or false", func(v string) bool { _, err := strconv.ParseBool(v); return err == nil }},
		{annAudiences, "a JSON list of strings", isJSON[[]string]},
		{annInterfaces, "a JSON list of network interfaces", isJSON[[]networkInterface]},
		{annDependencies, "a JSON object of container name lists", isJSON[map[string][]string]},
		{annBaseImages, "a JSON object of image names", isJSON[map[string]string]},
	}

	for _, ann := range sets {
		for _, c := range checks {
			if v := ann[c.key]; v != "" && !c.ok(v) {
				out = append(out, driver.UnreadableValue{Field: "metadata.annotations[" + c.key + "]", Value: v, Want: c.want})
			}
		}
	}

	return out
}

func isJSON[T any](v string) bool {
	var out T

	return json.Unmarshal([]byte(v), &out) == nil
}
