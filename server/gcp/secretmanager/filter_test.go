package secretmanager

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestCompileFilter(t *testing.T) {
	item := filterItem(map[string]any{
		"name":       "projects/demo/secrets/Alpha",
		"createTime": "2026-01-02T03:04:05.5Z",
		"labels":     map[string]any{"env": "prod"},
		"annotations": map[string]any{
			"note": "two  words NOT here",
		},
		"rotation": map[string]any{"rotationPeriod": "7200s"},
	})

	for filter, want := range map[string]bool{
		"":                                   true,
		"name:alpha":                         true,
		"name:al*":                           true,
		"name:lpha*":                         false,
		"labels.env:pro*":                    true,
		"labels.env:rod*":                    false,
		"labels.env:*":                       true,
		"labels:env":                         true,
		"labels.env = prod":                  true,
		"labels.env!=prod":                   false,
		"NOT labels.env=prod":                false,
		"-labels.env=dev":                    true,
		"NOT (labels.env=prod OR name:beta)": false,
		"NOT(labels.env=dev) name:alpha":     true,
		"(labels.env=dev OR name:alpha) AND (name:al*)": true,
		"labels.env:(dev OR prod)":                      true,
		"labels.env:(dev prod)":                         false,
		`annotations.note="two  words NOT here"`:        true,
		`annotations.note:'words not'`:                  true,
		"create_time>2026-01-02T03:04:05Z":              true,
		"create_time<2026-01-02T03:04:05.6Z":            true,
		"create_time=2026-01-02T08:34:05.5+05:30":       true,
		"create_time>2026-01-02T08:34:05+05:30":         true,
		"create_time<2026-01-02T08:34:05+05:30":         false,
		"create_time<2026-01-03":                        true,
		"rotation.rotation_period>3600s":                true,
	} {
		match, err := compileFilter(filter)
		require.NoError(t, err, filter)
		assert.Equal(t, want, match(item), filter)
	}

	for _, bad := range []string{"((", "name:", "name", "(name:a", "name:a)", `name:"a`, "NOT", "name:()", "a=b OR"} {
		_, err := compileFilter(bad)
		assert.Error(t, err, bad)
	}
}
