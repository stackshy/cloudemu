package driver

import "context"

// GCPLocationSettings is the Artifact Registry settings of a project's
// location: the VPC SC policy and the platform logs.
type GCPLocationSettings struct {
	Project     string
	Location    string
	VPCSCPolicy string
	// LoggingState and SeverityLevel are the platform logs settings.
	LoggingState  string
	SeverityLevel string
}

// GCPSettings reads and writes the settings of a location.
type GCPSettings interface {
	// LocationSettings returns the settings, empty until they are set.
	LocationSettings(ctx context.Context, project, location string) (*GCPLocationSettings, error)
	// UpdateVPCSCConfig writes the policy of in that mask names.
	UpdateVPCSCConfig(ctx context.Context, in *GCPLocationSettings, mask []string) (*GCPLocationSettings, error)
	// UpdateProjectConfig writes the platform logs fields of in that mask
	// names, all when empty.
	UpdateProjectConfig(ctx context.Context, in *GCPLocationSettings, mask []string) (*GCPLocationSettings, error)
}
