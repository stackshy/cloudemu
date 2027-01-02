package driver

import (
	"context"
	"time"
)

// AzureAuthorizationScope is what an authorization rule belongs to: the
// namespace, or one of its queues or topics when that name is set.
type AzureAuthorizationScope struct {
	Namespace AzureNamespaceRef
	Queue     string
	Topic     string
}

// AzureAuthorizationRule is a shared access policy with its two keys. Location
// is that of its namespace. Queue or Topic names the entity of a rule scoped to
// one, as it was created, whatever casing the caller used.
type AzureAuthorizationRule struct {
	Name         string
	Queue        string
	Topic        string
	Location     string
	Rights       []string
	PrimaryKey   string
	SecondaryKey string
	CreatedAt    time.Time
	UpdatedAt    time.Time
}

// AzureAuthorizationRules is the optional Service Bus shared access policy
// surface.
type AzureAuthorizationRules interface {
	// PutAuthorizationRule creates a rule with generated keys, or replaces the
	// rights of an existing one and keeps its keys.
	PutAuthorizationRule(ctx context.Context, scope *AzureAuthorizationScope, name string, rights []string) (*AzureAuthorizationRule, error)
	GetAuthorizationRule(ctx context.Context, scope *AzureAuthorizationScope, name string) (*AzureAuthorizationRule, error)
	ListAuthorizationRules(ctx context.Context, scope *AzureAuthorizationScope) ([]AzureAuthorizationRule, error)
	// DeleteAuthorizationRule reports whether the rule existed.
	DeleteAuthorizationRule(ctx context.Context, scope *AzureAuthorizationScope, name string) (existed bool, err error)
	// RegenerateAuthorizationKey replaces the PrimaryKey or SecondaryKey with
	// key, or with a new random key when key is empty.
	RegenerateAuthorizationKey(ctx context.Context, scope *AzureAuthorizationScope, name, keyType, key string) (*AzureAuthorizationRule, error)
}
