package secretmanager

import (
	"encoding/json"
	"strings"
	"time"

	"github.com/stackshy/cloudemu/v2/internal/pagination"
	"github.com/stackshy/cloudemu/v2/internal/secretfilter"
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

	return m
}

func filterVersions(scope, secret string, versions []secretsdriver.SecretVersion, rep *secretsdriver.GCPReplication,
	filter string,
) ([]secretsdriver.SecretVersion, error) {
	match, err := secretfilter.Compile(filter)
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

// secretPosition orders secrets newest first, then by name.
//
//nolint:gocritic // hugeParam: the signature is fixed by pagination.
func secretPosition(s secretsdriver.SecretInfo) []string {
	created, _ := time.Parse(time.RFC3339Nano, s.CreatedAt)

	return []string{pagination.IntPosition(^created.UnixNano()), s.Name}
}
