package aps_test

import (
	"context"
	"encoding/base64"
	"fmt"
	"strings"
	"testing"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/aps/driver"
)

const (
	validRules = "groups:\n  - name: g\n    interval: 1m\n    rules:\n      - record: up:sum\n        expr: sum(up)\n" +
		"      - alert: Down\n        expr: up == 0\n        for: 5m\n        labels: {severity: page}\n        annotations: {summary: down}\n"
	validScrape = "global:\n  scrape_interval: 30s\nscrape_configs:\n  - job_name: pods\n    kubernetes_sd_configs:\n      - role: pod\n"
)

func b64(s string) string { return base64.StdEncoding.EncodeToString([]byte(s)) }

// assertQuota checks for a ServiceQuotaExceededException carrying code.
func assertQuota(t *testing.T, err error, code string) {
	t.Helper()
	assertException(t, err, driver.ExServiceQuotaExceeded)

	if detail, ok := cerrors.DetailOf[driver.ErrorDetail](err); !ok || detail.QuotaCode != code {
		t.Fatalf("quota code = %q, want %q", detail.QuotaCode, code)
	}
}

// ruleGroup renders a rules file with one group holding the given YAML lines.
func ruleGroup(lines string) string {
	return "groups:\n  - name: g\n" + lines
}

func oneRule(lines string) string {
	return ruleGroup("    rules:\n      - " + strings.ReplaceAll(lines, "\n", "\n        ") + "\n")
}

func TestRulesFileValidation(t *testing.T) {
	ctx := context.Background()
	m := newMock()
	ws := createWorkspace(t, m, "rules")

	tests := []struct {
		name  string
		rules string
		ok    bool
	}{
		{"full file", validRules, true},
		{"no groups", "groups: []\n", true},
		{"zero interval means unset", ruleGroup("    interval: 0s\n"), true},
		{"query offset and limit", ruleGroup("    query_offset: 1m30s\n    limit: 10\n"), true},
		{"empty document", "# nothing\n", false},
		{"plain text", "not a rules file", false},
		{"broken yaml", "groups: [", false},
		{"unknown top-level key", "groupz: []\n", false},
		{"unknown group key", ruleGroup("    evaluate: 1m\n"), false},
		{"unknown rule key", oneRule("record: a\nexpr: b\nfoo: c"), false},
		{"unnamed group", "groups:\n  - rules: []\n", false},
		{"duplicate group", "groups:\n  - name: g\n  - name: g\n", false},
		{"bad interval", ruleGroup("    interval: 5 minutes\n"), false},
		{"overflowing interval", ruleGroup("    interval: 99999999y\n"), false},
		{"bad query offset", ruleGroup("    query_offset: x\n"), false},
		{"bad group label", ruleGroup("    labels: {a-b: c}\n"), false},
		{"record and alert", oneRule("record: a\nalert: b\nexpr: c"), false},
		{"neither record nor alert", oneRule("expr: c"), false},
		{"no expr", oneRule("record: a"), false},
		{"for on a recording rule", oneRule("record: a\nexpr: b\nfor: 1m"), false},
		{"annotations on a recording rule", oneRule("record: a\nexpr: b\nannotations: {x: y}"), false},
		{"bad metric name", oneRule("record: a-b\nexpr: b"), false},
		{"bad for", oneRule("alert: a\nexpr: b\nfor: soon"), false},
		{"bad annotation name", oneRule("alert: a\nexpr: b\nannotations: {x-y: z}"), false},
		{"reserved label", oneRule("alert: a\nexpr: b\nlabels: {__name__: z}"), false},
		{"over the size limit", "groups: []\n#" + strings.Repeat("x", 1_000_000), false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			in := &driver.RuleGroupsNamespaceInput{WorkspaceID: ws.WorkspaceID, Name: "ns", Data: b64(tt.rules)}

			_, err := m.PutRuleGroupsNamespace(ctx, in)
			if tt.ok {
				requireNoError(t, err)

				return
			}

			assertException(t, err, driver.ExValidation)

			_, err = m.CreateRuleGroupsNamespace(ctx, &driver.RuleGroupsNamespaceInput{
				WorkspaceID: ws.WorkspaceID, Name: "other", Data: b64(tt.rules),
			})
			assertException(t, err, driver.ExValidation)
		})
	}

	for name, data := range map[string]string{"missing": "", "not base64": "%%%"} {
		_, err := m.PutRuleGroupsNamespace(ctx, &driver.RuleGroupsNamespaceInput{WorkspaceID: ws.WorkspaceID, Name: name, Data: data})
		assertException(t, err, driver.ExValidation)
	}
}

func TestRuleQuotas(t *testing.T) {
	ctx := context.Background()
	m := newMock()
	ws := createWorkspace(t, m, "rules")

	put := func(name, rules string) error {
		_, err := m.PutRuleGroupsNamespace(ctx, &driver.RuleGroupsNamespaceInput{
			WorkspaceID: ws.WorkspaceID, Name: name, Data: b64(rules),
		})

		return err
	}

	assertQuota(t, put("fast", ruleGroup("    interval: 10s\n")), "L-8DEDEE8E")

	many := func(n int) string {
		return ruleGroup("    rules:\n" + strings.Repeat("      - {record: a, expr: b}\n", n))
	}

	requireNoError(t, put("a", many(1500)))
	assertQuota(t, put("b", many(501)), "L-3D15CDB4")
	requireNoError(t, put("b", many(500)))
	// Replacing a namespace does not count its own previous rules.
	requireNoError(t, put("a", many(1500)))
	assertQuota(t, put("a", many(1501)), "L-3D15CDB4")
}

func TestNamespaceNameValidation(t *testing.T) {
	ctx := context.Background()
	m := newMock()
	ws := createWorkspace(t, m, "names")

	for name, ok := range map[string]bool{
		"a": true, "team/rules 1": true, strings.Repeat("x", 128): true,
		"": false, strings.Repeat("x", 129): false, "---": false, "a\nb": false,
	} {
		_, err := m.CreateRuleGroupsNamespace(ctx, &driver.RuleGroupsNamespaceInput{
			WorkspaceID: ws.WorkspaceID, Name: name, Data: b64(validRules),
		})
		if ok {
			requireNoError(t, err)
		} else {
			assertException(t, err, driver.ExValidation)
		}
	}
}

// amDefinition wraps an Alertmanager configuration in the APS envelope.
func amDefinition(config string) string {
	return "alertmanager_config: |\n  " + strings.ReplaceAll(strings.TrimSpace(config), "\n", "\n  ") + "\n"
}

func receiver(lines string) string {
	return amDefinition("route:\n  receiver: r\nreceivers:\n  - name: r\n    " + strings.ReplaceAll(lines, "\n", "\n    "))
}

func route(lines string) string {
	return amDefinition("route:\n  receiver: r\n  " + strings.ReplaceAll(lines, "\n", "\n  ") + "\nreceivers:\n  - name: r")
}

func TestAlertManagerValidation(t *testing.T) {
	ctx := context.Background()
	m := newMock()
	ws := createWorkspace(t, m, "am")

	const sns = "sns_configs:\n  - topic_arn: arn:aws:sns:us-east-1:123456789012:t\n"

	tests := []struct {
		name string
		def  string
		ok   bool
	}{
		{"receiver without integrations", receiver(""), true},
		{"sns", receiver(sns + "    sigv4: {region: us-east-1}\n    subject: hi\n    attributes: {k: v}"), true},
		{"pagerduty", receiver("pagerduty_configs:\n  - routing_key:\n      aws_secrets_manager: {secret_arn: a, secret_key: k}"), true},
		{"route tree", route("group_by: ['...']\ngroup_wait: 0s\nroutes:\n  - match: {a: b}\n    matchers: ['c=\"d\"']\n    continue: true"), true},
		{"templates", "template_files:\n  t: '{{ define \"x\" }}{{ end }}'\n" + amDefinition("route: {receiver: r}\nreceivers: [{name: r}]\ntemplates: [t]"), true},
		{
			"time intervals",
			amDefinition("route:\n  receiver: r\n  routes: [{mute_time_intervals: [w]}]\nreceivers: [{name: r}]\n" +
				"time_intervals: [{name: w, time_intervals: [{weekdays: ['saturday']}]}]"), true,
		},
		{"no envelope", "route: {receiver: r}\nreceivers: [{name: r}]\n", false},
		{"empty config", "alertmanager_config: ''\n", false},
		{"broken inner yaml", amDefinition("route: ["), false},
		{"unknown inner key", amDefinition("route: {receiver: r}\nreceivers: [{name: r}]\nfoo: 1"), false},
		{"no route", amDefinition("receivers: [{name: r}]"), false},
		{"no root receiver", amDefinition("route: {group_by: [a]}\nreceivers: [{name: r}]"), false},
		{"undefined receiver", amDefinition("route: {receiver: x}\nreceivers: [{name: r}]"), false},
		{"undefined nested receiver", route("routes: [{receiver: x}]"), false},
		{"null nested route", route("routes: [null]"), false},
		{"duplicate receiver", amDefinition("route: {receiver: r}\nreceivers: [{name: r}, {name: r}]"), false},
		{"unnamed receiver", amDefinition("route: {receiver: r}\nreceivers: [{name: r}, {}]"), false},
		{"root matchers", route("matchers: ['a=b']"), false},
		{"root mute interval", route("mute_time_intervals: [w]"), false},
		{"undefined interval", route("routes: [{active_time_intervals: [w]}]"), false},
		{"zero group interval", route("group_interval: 0s"), false},
		{"bad repeat interval", route("repeat_interval: often"), false},
		{"wildcard with labels", route("group_by: ['...', a]"), false},
		{"repeated group_by", route("group_by: [a, a]"), false},
		{"bad match_re", route("routes: [{match_re: {a: '('}}]"), false},
		{"unsupported receiver", receiver("slack_configs: [{channel: c}]"), false},
		{"sns without region", receiver(sns), false},
		{"sns without target", receiver("sns_configs: [{sigv4: {region: us-east-1}}]"), false},
		{"sns with api_url", receiver(sns + "    sigv4: {region: us-east-1}\n    api_url: https://x"), false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := m.PutAlertManagerDefinition(ctx, ws.WorkspaceID, b64(tt.def))
			if tt.ok {
				requireNoError(t, err)
			} else {
				assertException(t, err, driver.ExValidation)
			}
		})
	}
}

func TestAlertManagerQuotas(t *testing.T) {
	ctx := context.Background()
	m := newMock()
	ws := createWorkspace(t, m, "am")

	var templates strings.Builder
	for i := range 101 {
		fmt.Fprintf(&templates, "  t%d: x\n", i)
	}

	for code, def := range map[string]string{
		"L-46D5E194": route("group_by: [a]") + "  inhibit_rules: [" + strings.Repeat("{}, ", 101) + "]\n",
		"L-E3E60B3E": route("routes: [" + strings.Repeat("{}, ", 100) + "]"),
		"L-0F151AA2": "template_files:\n" + templates.String() + receiver(""),
	} {
		_, err := m.PutAlertManagerDefinition(ctx, ws.WorkspaceID, b64(def))
		assertQuota(t, err, code)
	}
}
