package aks

import (
	"context"

	"github.com/stackshy/cloudemu/v2/internal/snapshot"
)

var _ snapshot.Validator = (*Mock)(nil)

// ValidateRestored reports the clusters whose Kubernetes data plane is missing.
//
//cloudemu:nointercept restore validation
func (m *Mock) ValidateRestored(context.Context) error {
	m.mu.RLock()
	defer m.mu.RUnlock()

	return m.k8sAPI.CheckClusters("AKS", m.k8sUIDs)
}
