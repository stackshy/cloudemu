package kubernetes

import (
	"context"

	k8s "github.com/stackshy/cloudemu/v2/providers/kubernetes"
)

// DataPlane is what Handler needs of the shared Kubernetes engine. The cloud
// servers hold the engine as a DataPlane, so they do not depend on
// providers/kubernetes, whose APIServer implements it.
type DataPlane interface {
	Credentials(uid string) (k8s.ClusterCredentials, bool)
	Lookup(uid string) *k8s.ClusterState
	Do(ctx context.Context, cluster string, req k8s.Request) (*k8s.Result, error)
	Watch(ctx context.Context, cluster string, req k8s.Request) (k8s.Watch, error)
	Exec(ctx context.Context, cluster string, req k8s.ExecRequest, open func() (k8s.Streams, error)) error
	Discovery(ctx context.Context, cluster string) (k8s.Discovery, error)
	OAuthTokenUser(uid, token string) string
	MintOAuthToken(uid, user string) string
}

var _ DataPlane = (*k8s.APIServer)(nil)
