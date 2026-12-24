package wafv2

import (
	"context"
	"encoding/json"
	"time"

	"github.com/stackshy/cloudemu/v2/services/wafv2/driver"
)

const (
	maxSampledItems     = 500
	sampledWindowLimit  = 3 * time.Hour
	defaultActionMetric = "Default_Action"
)

type metricRule struct {
	VisibilityConfig struct {
		MetricName string `json:"MetricName"`
	} `json:"VisibilityConfig"`
}

// sampledMetricNames lists the metric names GetSampledRequests accepts for a web
// ACL: the ACL's own metric, each rule's metric, and the default action.
func sampledMetricNames(acl *driver.WebACL) []string {
	names := []string{defaultActionMetric}

	var own struct {
		MetricName string `json:"MetricName"`
	}

	_ = json.Unmarshal(acl.VisibilityConfig, &own)

	if own.MetricName != "" {
		names = append(names, own.MetricName)
	}

	var rules []metricRule

	_ = json.Unmarshal(acl.Rules, &rules)

	for i := range rules {
		if n := rules[i].VisibilityConfig.MetricName; n != "" {
			names = append(names, n)
		}
	}

	return names
}

// validateSampledInput checks the request-shape rules that need no stored state.
func validateSampledInput(in *driver.GetSampledRequestsInput) error {
	if in.WebACLARN == "" || in.RuleMetricName == "" || in.Scope == "" {
		return invalidParameter("WebAclArn, RuleMetricName and Scope are required")
	}

	if err := validateScope(in.Scope); err != nil {
		return err
	}

	if in.MaxItems < 1 || in.MaxItems > maxSampledItems {
		return invalidParameter("MaxItems must be between 1 and %d", maxSampledItems)
	}

	return validateSampledWindow(in.StartTime, in.EndTime)
}

func validateSampledWindow(start, end time.Time) error {
	if start.IsZero() || end.IsZero() || !start.Before(end) {
		return invalidParameter("TimeWindow StartTime must be before EndTime")
	}

	if end.Sub(start) > sampledWindowLimit {
		return invalidParameter("TimeWindow must not span more than 3 hours")
	}

	return nil
}

// GetSampledRequests validates the request like WAFv2 and returns an empty
// sample: the emulator does not evaluate traffic against web ACLs, so there is
// never a request to sample (real WAF returns PopulationSize 0 in that case).
//
//nolint:gocritic // in is the public input, taken by value to match the driver API.
func (m *Mock) GetSampledRequests(_ context.Context, in driver.GetSampledRequestsInput) (*driver.SampledRequests, error) {
	if err := validateSampledInput(&in); err != nil {
		return nil, err
	}

	wd, ok := m.webACLByARN(in.WebACLARN)
	if !ok {
		return nil, nonexistent("web ACL %q not found", in.WebACLARN)
	}

	wd.mu.RLock()
	acl := copyWebACL(&wd.acl)
	wd.mu.RUnlock()

	if acl.Scope != in.Scope {
		return nil, invalidParameter("web ACL scope %s does not match Scope %s", acl.Scope, in.Scope)
	}

	if !contains(sampledMetricNames(&acl), in.RuleMetricName) {
		return nil, nonexistent("no rule or rule group metric named %q in web ACL %q", in.RuleMetricName, acl.Name)
	}

	start := in.StartTime
	if floor := m.opts.Clock.Now().Add(-sampledWindowLimit); start.Before(floor) {
		start = floor
	}

	return &driver.SampledRequests{PopulationSize: 0, StartTime: start, EndTime: in.EndTime}, nil
}
