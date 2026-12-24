package secretmanager

import (
	"encoding/json"
	"regexp"
	"strings"
	"time"

	secretsdriver "github.com/stackshy/cloudemu/v2/services/secrets/driver"
)

// List filters are evaluated against the lower-cased wire form of a resource,
// with each camelCase field also reachable by its snake_case name.

// filterItem renders a wire resource as the map filters run over.
func filterItem(resource any) map[string]any {
	raw, err := json.Marshal(resource)
	if err != nil {
		return nil
	}

	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		return nil
	}

	return lowerMap(m)
}

func lowerMap(m map[string]any) map[string]any {
	out := make(map[string]any, len(m))

	for k, v := range m {
		low := lowerValue(v)
		out[strings.ToLower(k)] = low
		out[snakeCase(k)] = low
	}

	return out
}

func lowerValue(v any) any {
	switch t := v.(type) {
	case string:
		return strings.ToLower(t)
	case map[string]any:
		return lowerMap(t)
	case []any:
		out := make([]any, len(t))
		for i := range t {
			out[i] = lowerValue(t[i])
		}

		return out
	}

	return v
}

func snakeCase(s string) string {
	upper := regexp.MustCompile(`[A-Z]`)

	return strings.ToLower(upper.ReplaceAllString(s, "_$0"))
}

func filterVersions(scope, secret string, versions []secretsdriver.SecretVersion, rep *secretsdriver.GCPReplication,
	filter string,
) ([]secretsdriver.SecretVersion, error) {
	match, err := compileFilter(filter)
	if err != nil {
		return nil, err
	}

	out := make([]secretsdriver.SecretVersion, 0, len(versions))

	for i := range versions {
		if match(filterItem(toVersionJSON(scope, secret, &versions[i], rep))) {
			out = append(out, versions[i])
		}
	}

	return out, nil
}

// totalSize is reported as 0 on filtered lists, as the API documents.
func totalSize(filter string, n int) int {
	if strings.TrimSpace(filter) != "" {
		return 0
	}

	return n
}

// newerSecret orders secrets newest first.
//
//nolint:gocritic // hugeParam: the comparator signature is fixed by pagination.
func newerSecret(a, b secretsdriver.SecretInfo) bool {
	at, aErr := time.Parse(time.RFC3339Nano, a.CreatedAt)
	bt, bErr := time.Parse(time.RFC3339Nano, b.CreatedAt)

	if aErr == nil && bErr == nil && !at.Equal(bt) {
		return at.After(bt)
	}

	return a.Name < b.Name
}
