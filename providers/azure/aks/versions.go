package aks

import (
	"context"

	"github.com/stackshy/cloudemu/v2/services/aks/driver"
)

const (
	patch1294 = "1.29.4"
	patch1300 = "1.30.0"
	patch1303 = "1.30.3"
	patch1311 = "1.31.1"
)

// ListKubernetesVersions returns the versions a cluster can run in a location,
// the same in every location. It is a fixed sample, not Azure's live list. The
// default is the version a cluster gets when it names none.
func (*Mock) ListKubernetesVersions(_ context.Context, _ string) ([]driver.KubernetesVersion, error) {
	return []driver.KubernetesVersion{
		{Version: "1.29", IsDefault: true, Patches: []driver.KubernetesPatchVersion{
			{Version: defaultK8sVersion, Upgrades: []string{patch1294, patch1300}},
			{Version: patch1294, Upgrades: []string{patch1300, patch1303}},
		}},
		{Version: "1.30", Patches: []driver.KubernetesPatchVersion{
			{Version: patch1300, Upgrades: []string{patch1303, patch1311}},
			{Version: patch1303, Upgrades: []string{patch1311}},
		}},
		{Version: "1.31", Patches: []driver.KubernetesPatchVersion{{Version: patch1311}}},
	}, nil
}
