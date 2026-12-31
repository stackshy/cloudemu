package aks

import (
	"context"

	"github.com/stackshy/cloudemu/v2/services/aks/driver"
)

// ListKubernetesVersions returns the versions a cluster can run in a location,
// the same in every location. It is a fixed sample, not Azure's live list. The
// default is the version a cluster gets when it names none.
func (*Mock) ListKubernetesVersions(_ context.Context, _ string) ([]driver.KubernetesVersion, error) {
	return []driver.KubernetesVersion{
		{Version: "1.29", IsDefault: true, Patches: []driver.KubernetesPatchVersion{
			{Version: defaultK8sVersion, Upgrades: []string{"1.29.4", "1.30.0"}},
			{Version: "1.29.4", Upgrades: []string{"1.30.0", "1.30.3"}},
		}},
		{Version: "1.30", Patches: []driver.KubernetesPatchVersion{
			{Version: "1.30.0", Upgrades: []string{"1.30.3", "1.31.1"}},
			{Version: "1.30.3", Upgrades: []string{"1.31.1"}},
		}},
		{Version: "1.31", Patches: []driver.KubernetesPatchVersion{{Version: "1.31.1"}}},
	}, nil
}
