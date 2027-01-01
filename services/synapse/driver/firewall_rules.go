package driver

import "context"

// FirewallRules manages the IP firewall rules of a workspace: the public
// address ranges that may reach it.
type FirewallRules interface {
	// CreateOrUpdateFirewallRule creates or replaces a rule and reports
	// whether it created it.
	CreateOrUpdateFirewallRule(ctx context.Context, ws WorkspaceRef, name string, in FirewallRuleRange) (*FirewallRule, bool, error)
	// GetFirewallRule returns one rule.
	GetFirewallRule(ctx context.Context, ws WorkspaceRef, name string) (*FirewallRule, error)
	// DeleteFirewallRule deletes a rule.
	DeleteFirewallRule(ctx context.Context, ws WorkspaceRef, name string) (existed bool, err error)
	// ListFirewallRules returns the rules of a workspace, ordered by name.
	ListFirewallRules(ctx context.Context, ws WorkspaceRef) ([]FirewallRule, error)
	// ReplaceAllFirewallRules replaces every rule of a workspace by rules,
	// which are keyed by name. It changes nothing when one of them is invalid.
	ReplaceAllFirewallRules(ctx context.Context, ws WorkspaceRef, rules map[string]FirewallRuleRange) error
}

// FirewallRuleRange is the settable part of a rule: a range of IPv4 addresses,
// both ends included.
type FirewallRuleRange struct {
	StartIPAddress string `json:"startIpAddress"`
	EndIPAddress   string `json:"endIpAddress"`
}

// FirewallRule is an IP firewall rule of a workspace.
type FirewallRule struct {
	ID                string            `json:"id"`
	Name              string            `json:"name"`
	ProvisioningState string            `json:"provisioningState"`
	Range             FirewallRuleRange `json:"range"`
}
