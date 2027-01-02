package artifactregistry

import (
	"context"
	"slices"

	"github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/containerregistry/driver"
)

var _ driver.GCPSettings = (*Mock)(nil)

// severityCritical is the platform log level of the same name.
const severityCritical = "CRITICAL"

func settingsName(project, location string) string {
	return "projects/" + project + "/locations/" + location
}

// LocationSettings returns the settings of a location, empty until set.
func (m *Mock) LocationSettings(_ context.Context, project, location string) (*driver.GCPLocationSettings, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	s := m.settingsOf(project, location)

	return &s, nil
}

func (m *Mock) settingsOf(project, location string) driver.GCPLocationSettings {
	s, ok := m.settings.Get(settingsName(project, location))
	if !ok {
		s = driver.GCPLocationSettings{Project: project, Location: location}
	}

	return s
}

// UpdateVPCSCConfig writes the VPC SC policy of a location.
func (m *Mock) UpdateVPCSCConfig(
	_ context.Context, in *driver.GCPLocationSettings, mask []string,
) (*driver.GCPLocationSettings, error) {
	for _, field := range mask {
		if !slices.Contains([]string{"vpcscPolicy", "vpcsc_policy", "*"}, field) {
			return nil, errors.Newf(errors.InvalidArgument, "Invalid update_mask field %q", field)
		}
	}

	if !slices.Contains([]string{"", "VPCSC_POLICY_UNSPECIFIED", "DENY", "ALLOW"}, in.VPCSCPolicy) {
		return nil, errors.Newf(errors.InvalidArgument, "Invalid vpcsc_policy %q", in.VPCSCPolicy)
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	s := m.settingsOf(in.Project, in.Location)
	s.VPCSCPolicy = in.VPCSCPolicy
	m.settings.Set(settingsName(in.Project, in.Location), s)

	return &s, nil
}

// UpdateProjectConfig writes the platform logs settings that mask names.
func (m *Mock) UpdateProjectConfig(
	_ context.Context, in *driver.GCPLocationSettings, mask []string,
) (*driver.GCPLocationSettings, error) {
	state, severity, err := platformLogsMask(mask)
	if err != nil {
		return nil, err
	}

	if !slices.Contains([]string{"", "LOGGING_STATE_UNSPECIFIED", "ENABLED", "DISABLED"}, in.LoggingState) {
		return nil, errors.Newf(errors.InvalidArgument, "Invalid logging_state %q", in.LoggingState)
	}

	levels := []string{
		"", "SEVERITY_LEVEL_UNSPECIFIED", "DEBUG", "INFO", "NOTICE",
		"WARNING", "ERROR", severityCritical, "ALERT", "EMERGENCY",
	}
	if !slices.Contains(levels, in.SeverityLevel) {
		return nil, errors.Newf(errors.InvalidArgument, "Invalid severity_level %q", in.SeverityLevel)
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	s := m.settingsOf(in.Project, in.Location)
	if state {
		s.LoggingState = in.LoggingState
	}

	if severity {
		s.SeverityLevel = in.SeverityLevel
	}

	m.settings.Set(settingsName(in.Project, in.Location), s)

	return &s, nil
}

// platformLogsMask reports which platform logs fields mask names.
func platformLogsMask(mask []string) (state, severity bool, err error) {
	if len(mask) == 0 {
		return true, true, nil
	}

	for _, field := range mask {
		switch field {
		case "*", "platformLogsConfig", "platform_logs_config":
			state, severity = true, true
		case "platformLogsConfig.loggingState", "platform_logs_config.logging_state":
			state = true
		case "platformLogsConfig.severityLevel", "platform_logs_config.severity_level":
			severity = true
		default:
			return false, false, errors.Newf(errors.InvalidArgument, "Invalid update_mask field %q", field)
		}
	}

	return state, severity, nil
}
