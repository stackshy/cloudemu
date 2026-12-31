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
func (m *Mock) globalSettings() *driver.GlobalSettings {
	stored := m.global.Load()
	if stored.Settings == nil {
		return defaultGlobalSettings()
	}

	return copyGlobalSettings(&stored)
}

func copyGlobalSettings(g *driver.GlobalSettings) *driver.GlobalSettings {
	return &driver.GlobalSettings{Settings: copyTags(g.Settings), LastUpdateTime: g.LastUpdateTime}
}

// storeGlobalSettings replaces this Region's copy of the global settings. The
// caller holds the account's lock.
func (m *Mock) storeGlobalSettings(g *driver.GlobalSettings) {
	_ = m.global.Mutate(func(v *driver.GlobalSettings) error {
		*v = *copyGlobalSettings(g)

		return nil
	})
}

// updateGlobalSettings merges settings into the account's global settings, as
// the Region from sees them.
func (a *accountRegions) updateGlobalSettings(from *Mock, settings map[string]string, at time.Time) {
	a.mu.Lock()
	defer a.mu.Unlock()

	next := from.globalSettings()
	for k, v := range settings {
		next.Settings[k] = v
	}

	next.LastUpdateTime = at
	a.storeInEveryRegion(next)
}

// setGlobalSettings replaces the account's global settings.
func (a *accountRegions) setGlobalSettings(g *driver.GlobalSettings) {
	a.mu.Lock()
	defer a.mu.Unlock()

	a.storeInEveryRegion(g)
}

// storeInEveryRegion gives every Region a copy of g. The caller holds a.mu.
func (a *accountRegions) storeInEveryRegion(g *driver.GlobalSettings) {
	for _, r := range a.regions {
		r.storeGlobalSettings(g)
	}
}

// DescribeGlobalSettings returns the account's global settings.
func (m *Mock) DescribeGlobalSettings(_ context.Context) (*driver.GlobalSettings, error) {
	return m.globalSettings(), nil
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

	m.account.updateGlobalSettings(m, settings, m.now())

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
	stored := m.region.Load()

	return copyRegionSettings(&stored), nil
}

func copyRegionSettings(s *driver.RegionSettings) *driver.RegionSettings {
	return &driver.RegionSettings{
		OptInPreference:      copyPreferences(s.OptInPreference),
		ManagementPreference: copyPreferences(s.ManagementPreference),
	}
}

func (m *Mock) setRegionSettings(s *driver.RegionSettings) {
	_ = m.region.Mutate(func(v *driver.RegionSettings) error {
		*v = *copyRegionSettings(s)

		return nil
	})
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
	update = orEmpty(update)

	if err := validatePreferences(update.OptInPreference); err != nil {
		return err
	}

	if err := validatePreferences(update.ManagementPreference); err != nil {
		return err
	}

	return m.region.Mutate(func(v *driver.RegionSettings) error {
		next := copyRegionSettings(v)

		for k, on := range update.OptInPreference {
			next.OptInPreference[k] = on
		}

		for k, on := range update.ManagementPreference {
			next.ManagementPreference[k] = on
		}

		*v = *next

		return nil
	})
}
