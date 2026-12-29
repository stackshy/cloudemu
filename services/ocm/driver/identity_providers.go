package driver

import (
	"context"
	"encoding/json"
)

// TypeHTPasswd is the type of an identity provider that keeps its users and
// their passwords itself. The others sign users in elsewhere.
const TypeHTPasswd = "HTPasswdIdentityProvider"

// IdentityProviderTypes are the types OCM knows, its IdentityProviderType enum.
func IdentityProviderTypes() []string {
	return []string{
		TypeHTPasswd, "GithubIdentityProvider", "GitlabIdentityProvider", "GoogleIdentityProvider",
		"LDAPIdentityProvider", "OpenIDIdentityProvider",
	}
}

// MappingMethods are the ways an identity maps to a user, OCM's
// IdentityProviderMappingMethod enum.
func MappingMethods() []string { return []string{"add", "claim", "generate", "lookup"} }

// IdentityProviders is where the users of a cluster come from.
type IdentityProviders interface {
	CreateIdentityProvider(ctx context.Context, clusterID string, input *IdentityProviderInput) (*IdentityProvider, error)
	GetIdentityProvider(ctx context.Context, clusterID, id string) (*IdentityProvider, error)
	ListIdentityProviders(ctx context.Context, clusterID string) ([]IdentityProvider, error)
	DeleteIdentityProvider(ctx context.Context, clusterID, id string) error

	CreateHTPasswdUser(ctx context.Context, clusterID, providerID string, input HTPasswdUserInput) (*HTPasswdUser, error)
	GetHTPasswdUser(ctx context.Context, clusterID, providerID, userID string) (*HTPasswdUser, error)
	ListHTPasswdUsers(ctx context.Context, clusterID, providerID string) ([]HTPasswdUser, error)
	UpdateHTPasswdUser(ctx context.Context, clusterID, providerID, userID string, input HTPasswdUserInput) (*HTPasswdUser, error)
	DeleteHTPasswdUser(ctx context.Context, clusterID, providerID, userID string) error
}

// IdentityProvider is an identity provider of a cluster.
type IdentityProvider struct {
	ID            string
	ClusterID     string
	Name          string
	Type          string
	MappingMethod string
	// Settings is the block of a provider of another type than htpasswd, as the
	// create call sent it: {"github": {...}}.
	Settings map[string]json.RawMessage `json:",omitempty"`
	// Users are the users of an htpasswd provider, in the order they were added.
	Users []HTPasswdUser `json:",omitempty"`
}

// HTPasswdUser is a user of an htpasswd provider. Hash is the bcrypt hash of the
// password, which no call returns.
type HTPasswdUser struct {
	ID       string
	Username string
	Hash     string
}

// IdentityProviderInput is the create payload of an identity provider.
type IdentityProviderInput struct {
	Name          string
	Type          string
	MappingMethod string
	Settings      map[string]json.RawMessage
	Users         []HTPasswdUserInput
}

// HTPasswdUserInput names a user and the password, plain or as a bcrypt hash.
type HTPasswdUserInput struct {
	Username       string
	Password       string
	HashedPassword string
}
