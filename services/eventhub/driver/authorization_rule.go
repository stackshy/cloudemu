package driver

import "context"

// AuthorizationRules manages the authorization rules of a namespace or of an
// event hub, and the SAS keys of each rule.
type AuthorizationRules interface {
	// CreateOrUpdateAuthorizationRule creates a rule with new keys, or replaces the rights of an existing one.
	CreateOrUpdateAuthorizationRule(ctx context.Context, owner RuleOwner, name string, rights []string) (*AuthorizationRule, error)
	// GetAuthorizationRule returns one rule.
	GetAuthorizationRule(ctx context.Context, owner RuleOwner, name string) (*AuthorizationRule, error)
	// DeleteAuthorizationRule deletes a rule.
	DeleteAuthorizationRule(ctx context.Context, owner RuleOwner, name string) (existed bool, err error)
	// ListAuthorizationRules returns the rules of a namespace or event hub, ordered by name.
	ListAuthorizationRules(ctx context.Context, owner RuleOwner) ([]AuthorizationRule, error)
	// ListKeys returns the keys and connection strings of a rule.
	ListKeys(ctx context.Context, owner RuleOwner, name string) (*AccessKeys, error)
	// RegenerateKeys replaces one key of a rule, with key or with a random one when key is empty.
	RegenerateKeys(ctx context.Context, owner RuleOwner, name, keyType, key string) (*AccessKeys, error)
}

// KeyTypeSecondary selects the secondary key in RegenerateKeys. Any other
// value selects the primary key.
const KeyTypeSecondary = "SecondaryKey"

// RuleOwner names what a rule belongs to: the namespace, or one of its event
// hubs when Hub is set.
type RuleOwner struct {
	Namespace NamespaceRef
	Hub       string
}

// AuthorizationRule is a shared access policy.
type AuthorizationRule struct {
	Name   string   `json:"name"`
	Rights []string `json:"rights"`
}

// AccessKeys holds the SAS keys of a rule and the connection strings built
// from them.
type AccessKeys struct {
	KeyName                   string
	PrimaryKey                string
	SecondaryKey              string
	PrimaryConnectionString   string
	SecondaryConnectionString string
}
