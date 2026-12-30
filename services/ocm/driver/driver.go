// Package driver defines the interface for the Red Hat OpenShift Cluster
// Manager (OCM) cluster management API that the rosa CLI drives.
package driver

import (
	"context"
	"time"
)

// OCM is the cluster management surface.
//
//cloudemu:primary
type OCM interface {
	CreateCluster(ctx context.Context, input ClusterInput) (*Cluster, error)
	GetCluster(ctx context.Context, id string) (*Cluster, error)
	ListClusters(ctx context.Context) []Cluster
	DeleteCluster(ctx context.Context, id string) error
	Kubeconfig(ctx context.Context, id string) ([]byte, error)
	MintToken() AccessToken
	// VerifyToken reports whether id is the id of an access token that was
	// minted here and has not expired.
	VerifyToken(id string) bool
	// VerifyOfflineToken reports whether token is one `rosa login` can exchange
	// for an access token.
	VerifyOfflineToken(token string) bool

	IdentityProviders
}

// AccessToken is an SSO access token minted for `rosa login`.
type AccessToken struct {
	ID        string
	IssuedAt  time.Time
	ExpiresAt time.Time
}

// Cluster is a stored OCM/ROSA cluster.
type Cluster struct {
	ID            string
	Name          string
	State         string
	CloudProvider string
	Region        string
	Version       string
	APIURL        string
	ConsoleURL    string
	Product       string
	CreatedAt     time.Time
	// Properties are the free-form cluster properties the create body carries;
	// rosa stores the creator ARN here (rosa_creator_arn) and filters on it.
	Properties map[string]string `json:",omitempty"`
	// STSRoleARN and STSSupportRoleARN are aws.sts.role_arn and
	// aws.sts.support_role_arn from the create body (empty for a non-STS cluster).
	STSRoleARN        string `json:",omitempty"`
	STSSupportRoleARN string `json:",omitempty"`
}

// ClusterInput is the create payload decoded from the OCM cluster body.
type ClusterInput struct {
	Name          string
	CloudProvider string
	Region        string
	Version       string
	Product       string
	Properties    map[string]string
	// STSRoleARN and STSSupportRoleARN come from aws.sts in the create body.
	STSRoleARN        string
	STSSupportRoleARN string
}
