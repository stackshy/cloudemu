package backup

import (
	"context"
	"slices"
	"time"

	"github.com/stackshy/cloudemu/v2/services/backup/driver"
)

// Global setting names. Only settingCrossAccount is reported before the first
// update.
const (
	settingCrossAccount   = "isCrossAccountBackupEnabled"
	settingMpa            = "isMpaEnabled"
	settingDelegatedAdmin = "isDelegatedAdministratorEnabled"

	valueTrue  = "true"
	valueFalse = "false"
)

func defaultGlobalSettings() *driver.GlobalSettings {
	return &driver.GlobalSettings{Settings: map[string]string{settingCrossAccount: valueFalse}}
}

// defaultRegionSettings opts every resource type in and lets AWS Backup fully
// manage DynamoDB and EFS backups.
func defaultRegionSettings() driver.RegionSettings {
	optIn := map[string]bool{}
	for _, t := range supportedTypes() {
		optIn[t] = true
	}

	return driver.RegionSettings{
		OptInPreference:      optIn,
		ManagementPreference: map[string]bool{TypeDynamoDB: true, TypeEFS: true},
	}
}

// globalSettings returns a copy of the account's global settings.
func (a *Account) globalSettings() *driver.GlobalSettings {
	a.mu.RLock()
	defer a.mu.RUnlock()

	if a.global == nil {
		return defaultGlobalSettings()
	}

	return &driver.GlobalSettings{Settings: copyTags(a.global.Settings), LastUpdateTime: a.global.LastUpdateTime}
}

// updateGlobalSettings merges settings into the account's global settings.
func (a *Account) updateGlobalSettings(settings map[string]string, at time.Time) {
	a.mu.Lock()
	defer a.mu.Unlock()

	next := defaultGlobalSettings()
	if a.global != nil {
		next.Settings = copyTags(a.global.Settings)
	}

	for k, v := range settings {
		next.Settings[k] = v
	}

	next.LastUpdateTime = at
	a.global = next
}

// storedGlobalSettings returns the settings to snapshot, or nil when they were
// never updated.
func (a *Account) storedGlobalSettings() *driver.GlobalSettings {
	a.mu.RLock()
	stored := a.global != nil
	a.mu.RUnlock()

	if !stored {
		return nil
	}

	return a.globalSettings()
}

func (a *Account) restoreGlobalSettings(g *driver.GlobalSettings) {
	if g == nil {
		return
	}

	a.mu.Lock()
	defer a.mu.Unlock()

	a.global = &driver.GlobalSettings{Settings: copyTags(g.Settings), LastUpdateTime: g.LastUpdateTime}
}

// DescribeGlobalSettings returns the account's global settings.
func (m *Mock) DescribeGlobalSettings(_ context.Context) (*driver.GlobalSettings, error) {
	return m.account.globalSettings(), nil
}

// UpdateGlobalSettings merges settings into the account's global settings.
func (m *Mock) UpdateGlobalSettings(_ context.Context, settings map[string]string) error {
	for k, v := range settings {
		if k != settingCrossAccount && k != settingMpa && k != settingDelegatedAdmin {
			return invalidParam("Invalid global setting: %s", k)
		}

		if v != valueTrue && v != valueFalse {
			return invalidParam("Invalid value for global setting %s: %s", k, v)
		}
	}

	m.account.updateGlobalSettings(settings, m.now())

	return nil
}

func copyPreferences(in map[string]bool) map[string]bool {
	out := make(map[string]bool, len(in))
	for k, v := range in {
		out[k] = v
	}

	return out
}

// DescribeRegionSettings returns the Region's opt-in and management preferences.
func (m *Mock) DescribeRegionSettings(_ context.Context) (*driver.RegionSettings, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	return &driver.RegionSettings{
		OptInPreference:      copyPreferences(m.region.OptInPreference),
		ManagementPreference: copyPreferences(m.region.ManagementPreference),
	}, nil
}

func validatePreferences(in map[string]bool) error {
	for k := range in {
		if !slices.Contains(supportedTypes(), k) {
			return invalidParam("Invalid resource type: %s", k)
		}
	}

	return nil
}

// UpdateRegionSettings merges preferences into the Region's settings.
func (m *Mock) UpdateRegionSettings(_ context.Context, update *driver.RegionSettings) error {
	if err := validatePreferences(update.OptInPreference); err != nil {
		return err
	}

	if err := validatePreferences(update.ManagementPreference); err != nil {
		return err
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	next := driver.RegionSettings{
		OptInPreference:      copyPreferences(m.region.OptInPreference),
		ManagementPreference: copyPreferences(m.region.ManagementPreference),
	}

	for k, v := range update.OptInPreference {
		next.OptInPreference[k] = v
	}

	for k, v := range update.ManagementPreference {
		next.ManagementPreference[k] = v
	}

	m.region = next

	return nil
}
