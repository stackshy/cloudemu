package driver

import (
	"context"
	"time"
)

// GlobalSettings is the account-wide AWS Backup configuration, shared by every
// Region. LastUpdateTime is zero until the first update.
type GlobalSettings struct {
	Settings       map[string]string `json:"settings,omitempty"`
	LastUpdateTime time.Time         `json:"lastUpdateTime"`
}

// RegionSettings holds the per-Region service opt-in and full-management
// preferences, keyed by resource type.
type RegionSettings struct {
	OptInPreference      map[string]bool `json:"optInPreference,omitempty"`
	ManagementPreference map[string]bool `json:"managementPreference,omitempty"`
}

// Settings is the account and Region settings surface. Updates merge into the
// stored settings.
type Settings interface {
	DescribeGlobalSettings(ctx context.Context) (*GlobalSettings, error)
	UpdateGlobalSettings(ctx context.Context, settings map[string]string) error
	DescribeRegionSettings(ctx context.Context) (*RegionSettings, error)
	UpdateRegionSettings(ctx context.Context, update *RegionSettings) error
}
