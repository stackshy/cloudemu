package aro

import (
	"context"

	"github.com/stackshy/cloudemu/v2/providers/kubernetes"
	"github.com/stackshy/cloudemu/v2/services/aro/driver"
)

// kubeadminPassword is the password of kubeadmin on every cluster. Real ARO
// makes one per cluster; a fixed one lets a script log in without asking for it.
const kubeadminPassword = "cloudemu-kubeadmin" //nolint:gosec // G101 false positive: the documented password of an emulated cluster

// Credentials returns the kubeadmin login of a cluster (the ARM listCredentials
// response). It is the one the cluster's OAuth server takes until a user
// removes the Secret kubeadmin from it.
func (m *Mock) Credentials(ctx context.Context, subscription, rg, name string) (*driver.Credentials, error) {
	if _, err := m.GetCluster(ctx, subscription, rg, name); err != nil {
		return nil, err
	}

	return &driver.Credentials{Username: kubernetes.OAuthDefaultUser, Password: kubeadminPassword}, nil
}
