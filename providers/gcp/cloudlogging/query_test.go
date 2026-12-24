package cloudlogging

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/logging/driver"
)

func TestQueryLanguage(t *testing.T) {
	e := &driver.GCPLogEntry{
		LogName:     "projects/p/logs/app%2Fweb",
		Severity:    "ERROR",
		InsertID:    "abc",
		Timestamp:   time.Date(2026, 3, 4, 5, 6, 7, 0, time.UTC),
		Resource:    &driver.MonitoredResource{Type: "gce_instance", Labels: map[string]string{"zone": "us-east1-b"}},
		Labels:      map[string]string{"env": "prod", "k8s.io/app": "web"},
		JSONPayload: map[string]any{"status": float64(503), "msg": "Upstream Timeout", "tags": []any{"a", "b"}},
	}

	tests := []struct {
		filter string
		want   bool
	}{
		{``, true},
		{`severity>=ERROR`, true},
		{`severity>=CRITICAL`, false},
		{`severity<WARNING`, false},
		{`severity=error`, true},
		{`resource.type="gce_instance"`, true},
		{`resource.type=gcs_bucket`, false},
		{`resource.labels.zone:"east"`, true},
		{`labels.env="PROD"`, true},
		{`labels."k8s.io/app"=web`, true},
		{`labels.missing="x"`, false},
		{`labels.missing!="x"`, false},
		{`NOT labels.missing="x"`, true},
		{`labels.env:*`, true},
		{`jsonPayload.status>=500 AND jsonPayload.status<600`, true},
		{`jsonPayload.status=200 OR jsonPayload.status=503`, true},
		{`jsonPayload.status=(200 OR 503)`, true},
		{`jsonPayload.msg=~"Upstream .*"`, true},
		{`jsonPayload.msg=~"upstream"`, false},
		{`jsonPayload.msg!~"upstream"`, true},
		{`jsonPayload.tags="b"`, true},
		{`timestamp>="2026-03-04T00:00:00Z" timestamp<"2026-03-05"`, true},
		{`timestamp>"2026-03-04T05:06:07Z"`, false},
		{`"timeout"`, true},
		{`-"timeout"`, false},
		{`resource.type="x" OR severity=ERROR AND labels.env=prod`, true},
		{`(resource.type="x" OR severity=INFO) AND labels.env=prod`, false},
		{`log_id("app/web")`, true},
		{`logName="projects/p/logs/app%2Fweb" -- trailing comment`, true},
		{`SEARCH("upstream timeout")`, true},
		{`insertId=abc`, true},
		{`textPayload:"x"`, false},
	}

	r := newRecord(e)

	for _, tc := range tests {
		t.Run(tc.filter, func(t *testing.T) {
			n, err := parseFilter(tc.filter)
			require.NoError(t, err)
			assert.Equal(t, tc.want, n == nil || n.match(r))
		})
	}
}

func TestQueryLanguageErrors(t *testing.T) {
	for _, filter := range []string{
		`severity>=`, `severity>=LOUD`, `(severity=ERROR`, `severity=ERROR)`, `bogusField="x"`,
		`jsonPayload.a=~"("`, `timestamp>"yesterday"`, `nope("x")`, `"unterminated`, `AND severity=ERROR`,
	} {
		t.Run(filter, func(t *testing.T) {
			_, err := parseFilter(filter)
			require.Error(t, err)
			assert.True(t, errors.IsInvalidArgument(err), "%v", err)
		})
	}
}
