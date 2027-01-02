package driver

import (
	"context"
	"time"
)

// Directions of a GCP firewall rule.
const (
	GCPFirewallIngress = "INGRESS"
	GCPFirewallEgress  = "EGRESS"
)

// GCPFirewallRule is one protocol, with its ports, that a firewall rule allows
// or denies. No ports means all of them.
type GCPFirewallRule struct {
	Protocol string   `json:"protocol"`
	Ports    []string `json:"ports,omitempty"`
}

// GCPFirewallLogConfig is the logging setting of a firewall rule.
type GCPFirewallLogConfig struct {
	Enable   bool   `json:"enable"`
	Metadata string `json:"metadata,omitempty"`
}

// GCPFirewallConfig is what a caller sends for a firewall rule. In a patch a nil
// field, or an empty Network or Direction, keeps the stored value; in an insert
// or update it takes the documented default.
type GCPFirewallConfig struct {
	Name        string
	Description *string
	// Network is a URL, a relative path or a bare name.
	Network               string
	Priority              *int
	Direction             string
	Allowed               []GCPFirewallRule
	Denied                []GCPFirewallRule
	SourceRanges          []string
	DestinationRanges     []string
	SourceTags            []string
	TargetTags            []string
	SourceServiceAccounts []string
	TargetServiceAccounts []string
	Disabled              *bool
	LogConfig             *GCPFirewallLogConfig
	// ClearFields names, as the REST body does, the fields a patch sets to null.
	// They go back to their defaults.
	ClearFields []string
}

// GCPFirewall is a VPC firewall rule. The lower its Priority, the earlier it
// applies.
type GCPFirewall struct {
	ID          string
	Project     string
	Name        string
	Description string
	// NetworkID is the driver id of the network, Network its name.
	NetworkID             string
	Network               string
	Priority              int
	Direction             string
	Allowed               []GCPFirewallRule
	Denied                []GCPFirewallRule
	SourceRanges          []string
	DestinationRanges     []string
	SourceTags            []string
	TargetTags            []string
	SourceServiceAccounts []string
	TargetServiceAccounts []string
	Disabled              *bool // nil when the caller never set it
	LogConfig             *GCPFirewallLogConfig
	CreatedAt             time.Time
}

// GCPFirewalls is implemented by the GCP networking provider. A rule belongs to
// the project of the request, and its name is unique there.
type GCPFirewalls interface {
	InsertGCPFirewall(ctx context.Context, cfg *GCPFirewallConfig) (*GCPFirewall, error)
	GetGCPFirewall(ctx context.Context, name string) (*GCPFirewall, error)
	ListGCPFirewalls(ctx context.Context) ([]GCPFirewall, error)
	// PatchGCPFirewall changes the fields cfg carries.
	PatchGCPFirewall(ctx context.Context, name string, cfg *GCPFirewallConfig) (*GCPFirewall, error)
	// UpdateGCPFirewall replaces the rule; it keeps its network when cfg has none.
	UpdateGCPFirewall(ctx context.Context, name string, cfg *GCPFirewallConfig) (*GCPFirewall, error)
	DeleteGCPFirewall(ctx context.Context, name string) error
}
