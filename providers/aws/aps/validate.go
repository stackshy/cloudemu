package aps

import (
	"regexp"
	"strings"
	"unicode/utf8"
)

// Field limits from the APS service model.
const (
	maxAliasLen         = 100
	maxNamespaceNameLen = 128
)

var (
	alphanumericPattern = regexp.MustCompile(`[0-9A-Za-z]`)
	namePattern         = regexp.MustCompile(`^[0-9A-Za-z][-.0-9A-Z_a-z]*$`)
	labelNamePattern    = regexp.MustCompile(`^[a-zA-Z_][a-zA-Z0-9_]*$`)
	metricNamePattern   = regexp.MustCompile(`^[a-zA-Z_:][a-zA-Z0-9_:]*$`)
	logGroupArnPattern  = regexp.MustCompile(`^arn:aws[a-z0-9-]*:logs:[a-z0-9-]+:\d{12}:log-group:[A-Za-z0-9.\-_#/]{1,512}:\*$`)
)

// metricNameLabel is the reserved label holding a series' metric name.
const metricNameLabel = "__name__"

// cleanWorkspaceAlias checks a workspace alias and trims the blank space around
// it. An empty alias means none.
func cleanWorkspaceAlias(alias string) (string, error) {
	if utf8.RuneCountInString(alias) > maxAliasLen {
		return "", validation("alias", "alias must have length less than or equal to %d", maxAliasLen)
	}

	return strings.TrimSpace(alias), nil
}

// checkNamespaceName checks a rule-groups namespace name: 1-128 characters on
// one line, at least one of them alphanumeric.
func checkNamespaceName(name string) error {
	switch {
	case name == "":
		return validation("name", "name is required")
	case utf8.RuneCountInString(name) > maxNamespaceNameLen:
		return validation("name", "name must have length less than or equal to %d", maxNamespaceNameLen)
	case strings.ContainsAny(name, "\r\n") || !alphanumericPattern.MatchString(name):
		return validation("name", "name %q must contain an alphanumeric character and no line breaks", name)
	default:
		return nil
	}
}

// checkAlias checks an optional scraper or anomaly detector alias.
func checkAlias(alias string, maxLen int) error {
	if len(alias) > maxLen {
		return validation("alias", "alias must have length less than or equal to %d", maxLen)
	}

	if !namePattern.MatchString(alias) {
		return validation("alias", "alias %q must satisfy the pattern [0-9A-Za-z][-.0-9A-Z_a-z]*", alias)
	}

	return nil
}

// checkLogGroupArn checks a CloudWatch Logs log group ARN, which APS requires to
// end in ":*".
func checkLogGroupArn(arn string) error {
	if !logGroupArnPattern.MatchString(arn) {
		return validation("logGroupArn", "logGroupArn %q is not a CloudWatch Logs log group ARN ending in \":*\"", arn)
	}

	return nil
}

func isLabelName(s string) bool {
	return labelNamePattern.MatchString(s)
}
