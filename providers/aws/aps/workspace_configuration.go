package aps

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/stackshy/cloudemu/v2/services/aps/driver"
)

// Workspace configuration defaults and limits, from the APS user guide.
const (
	defaultRetentionDays   = 150
	maxRetentionDays       = 1095
	defaultOutOfOrderSecs  = 60
	maxOutOfOrderSecs      = 600
	defaultQueryOffsetSecs = 60
	maxQueryOffsetSecs     = 86400
	maxLabelSets           = 100
)

// newWorkspaceConfiguration returns the configuration a new workspace starts
// with.
func newWorkspaceConfiguration(now time.Time) *driver.WorkspaceConfiguration {
	return &driver.WorkspaceConfiguration{
		Status:                        driver.StatusActive,
		RetentionPeriodInDays:         defaultRetentionDays,
		OutOfOrderTimeWindowInSeconds: defaultOutOfOrderSecs,
		RuleQueryOffsetInSeconds:      defaultQueryOffsetSecs,
		ModifiedAt:                    now,
	}
}

// configurationOf returns the workspace's configuration. A workspace restored
// from a snapshot taken before configurations existed has none stored, and gets
// what AWS gives workspaces that predate the settings: no rule query offset.
func configurationOf(w *driver.Workspace) *driver.WorkspaceConfiguration {
	if w.Configuration != nil {
		return copyConfiguration(w.Configuration)
	}

	cfg := newWorkspaceConfiguration(w.CreatedAt)
	cfg.RuleQueryOffsetInSeconds = 0

	return cfg
}

// viewConfiguration overlays the settle status. A configuration comes with its
// workspace, so it is never CREATING.
func (m *Mock) viewConfiguration(w *driver.Workspace, cfg *driver.WorkspaceConfiguration) *driver.WorkspaceConfiguration {
	out := copyConfiguration(cfg)
	if cfg.ModifiedAt.After(w.CreatedAt) {
		out.Status = m.observe(cfg.Status, w.CreatedAt, cfg.ModifiedAt)
	}

	return out
}

// DescribeWorkspaceConfiguration returns a copy of the workspace's
// configuration.
func (m *Mock) DescribeWorkspaceConfiguration(_ context.Context, workspaceID string) (*driver.WorkspaceConfiguration, error) {
	w, err := m.getWorkspace(workspaceID)
	if err != nil {
		return nil, err
	}

	return m.viewConfiguration(&w, configurationOf(&w)), nil
}

// UpdateWorkspaceConfiguration changes the settings that are present in the
// input and leaves the others.
func (m *Mock) UpdateWorkspaceConfiguration(
	_ context.Context, in *driver.UpdateWorkspaceConfigurationInput,
) (*driver.WorkspaceConfiguration, error) {
	if err := checkConfigurationInput(in); err != nil {
		return nil, err
	}

	var result *driver.WorkspaceConfiguration

	err := m.changeWorkspace(in.WorkspaceID, func(w *driver.Workspace) error {
		cfg := configurationOf(w)

		setIfPresent(&cfg.RetentionPeriodInDays, in.RetentionPeriodInDays)
		setIfPresent(&cfg.OutOfOrderTimeWindowInSeconds, in.OutOfOrderTimeWindowInSeconds)
		setIfPresent(&cfg.RuleQueryOffsetInSeconds, in.RuleQueryOffsetInSeconds)

		if in.LimitsPerLabelSet != nil {
			cfg.LimitsPerLabelSet = copyLimits(in.LimitsPerLabelSet)
		}

		cfg.ModifiedAt = m.now()
		w.Configuration = cfg
		result = m.viewConfiguration(w, cfg)

		return nil
	})

	return result, err
}

func setIfPresent(dst, src *int32) {
	if src != nil {
		*dst = *src
	}
}

func checkConfigurationInput(in *driver.UpdateWorkspaceConfigurationInput) error {
	if in.RetentionPeriodInDays == nil && in.OutOfOrderTimeWindowInSeconds == nil &&
		in.RuleQueryOffsetInSeconds == nil && in.LimitsPerLabelSet == nil {
		return validation("", "at least one workspace configuration setting must be specified")
	}

	if err := checkRange("retentionPeriodInDays", in.RetentionPeriodInDays, 1, maxRetentionDays); err != nil {
		return err
	}

	if err := checkRange("ruleQueryOffsetInSeconds", in.RuleQueryOffsetInSeconds, 0, maxQueryOffsetSecs); err != nil {
		return err
	}

	if window := in.OutOfOrderTimeWindowInSeconds; window != nil {
		if *window < 0 {
			return validation("outOfOrderTimeWindowInSeconds", "outOfOrderTimeWindowInSeconds must not be negative")
		}

		if *window > maxOutOfOrderSecs {
			return quotaExceeded(kindWorkspace, in.WorkspaceID, quotaOutOfOrder,
				"Limit exceeded. Maximum out of order time window of %d seconds per workspace.", maxOutOfOrderSecs)
		}
	}

	return checkLabelSets(in.WorkspaceID, in.LimitsPerLabelSet)
}

// checkRange checks an optional integer against inclusive bounds.
func checkRange(field string, v *int32, low, high int32) error {
	if v != nil && (*v < low || *v > high) {
		return validation(field, "%s must be between %d and %d", field, low, high)
	}

	return nil
}

func checkLabelSets(workspaceID string, limits []driver.LabelSetLimit) error {
	if len(limits) > maxLabelSets {
		return quotaExceeded(kindWorkspace, workspaceID, quotaLabelSets,
			"Limit exceeded. Maximum of %d label set limits per workspace.", maxLabelSets)
	}

	seen := make(map[string]bool, len(limits))

	for i := range limits {
		if limits[i].MaxSeries != nil && *limits[i].MaxSeries < 0 {
			return validation("maxSeries", "maxSeries must not be negative")
		}

		key, err := checkLabelSet(limits[i].LabelSet)
		if err != nil {
			return err
		}

		if seen[key] {
			return validation("limitsPerLabelSet", "limitsPerLabelSet must not repeat a label set")
		}

		seen[key] = true
	}

	return nil
}

// checkLabelSet validates one label set and returns its canonical form.
func checkLabelSet(set map[string]string) (string, error) {
	var key strings.Builder

	for _, name := range slices.Sorted(maps.Keys(set)) {
		value := set[name]

		switch {
		case !isLabelName(name):
			return "", validation("labelSet", "invalid label name %q", name)
		case strings.TrimSpace(value) == "" || strings.ContainsFunc(value, notPrintableASCII):
			return "", validation("labelSet", "the value of label %q must be printable ASCII and not blank", name)
		case name == metricNameLabel && !metricNamePattern.MatchString(value):
			return "", validation("labelSet", "invalid metric name %q", value)
		}

		fmt.Fprintf(&key, "%s=%q,", name, value)
	}

	return key.String(), nil
}

func notPrintableASCII(r rune) bool {
	return r < ' ' || r > '~'
}
