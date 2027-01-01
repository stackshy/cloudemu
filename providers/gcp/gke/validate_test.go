package gke

import (
	"strings"
	"testing"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/providers/kubernetes"
)

// TestValidateNamesClusterWithoutDataPlane: a restore of a cluster whose data
// plane is missing is refused, and one on a server without a data plane is not.
func TestValidateNamesClusterWithoutDataPlane(t *testing.T) {
	m := New(config.NewOptions(), nil)
	m.k8sUIDs["lost"] = "uid-of-lost"

	if err := m.ValidateRestored(t.Context()); err != nil {
		t.Fatalf("without a data plane: %v", err)
	}

	api := kubernetes.NewAPIServer()
	uid, _ := api.RegisterCluster()
	m.SetK8sAPI(api)
	m.k8sUIDs["kept"] = uid

	err := m.ValidateRestored(t.Context())
	if err == nil || !strings.Contains(err.Error(), "lost (data plane uid-of-lost)") || strings.Contains(err.Error(), "kept") {
		t.Fatalf("err = %v, want it to name the lost cluster and its data plane only", err)
	}

	delete(m.k8sUIDs, "lost")

	if err := m.ValidateRestored(t.Context()); err != nil {
		t.Errorf("with every data plane: %v", err)
	}
}
