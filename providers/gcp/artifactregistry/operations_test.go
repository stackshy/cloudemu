package artifactregistry

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/stackshy/cloudemu/v2/services/containerregistry/driver"
	opdriver "github.com/stackshy/cloudemu/v2/services/operations/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

func checkStart(t *testing.T, start *opdriver.Start, ok bool, parent, verb, target string) {
	t.Helper()

	if !ok || start.Service != driver.ArtifactRegistryOperationService || start.Parent != parent || start.Type != verb ||
		start.Target != parent+target || !strings.HasPrefix(start.Name, parent+"/operations/") {
		t.Errorf("start = %+v, %v; want verb %s on %s%s", start, ok, verb, parent, target)
	}
}

func TestRepositoryOperations(t *testing.T) {
	m, _ := newTestMock()
	ctx := scope.WithRegion(scope.WithProject(t.Context(), "other"), "europe-west4")

	const parent = "projects/other/locations/europe-west4"

	cfg := driver.RepositoryConfig{Name: "r1"}

	repo, err := m.CreateRepository(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}

	start, ok := m.createRepositoryOperation(ctx, cfg, repo)
	checkStart(t, &start, ok, parent, "create", "/repositories/r1")

	var got driver.Repository
	if err := json.Unmarshal(start.Result, &got); err != nil || got.Name != repo.Name {
		t.Errorf("result = %s, %v; want the repository", start.Result, err)
	}

	start, ok = m.deleteRepositoryOperation(ctx, "r1", false)
	checkStart(t, &start, ok, parent, "delete", "/repositories/r1")

	start, ok = m.deleteImageOperation(ctx, "r1", "app")
	checkStart(t, &start, ok, parent, "delete", "/repositories/r1/packages/app")

	// A library call addresses no location, so the default one is used.
	start, ok = m.deleteRepositoryOperation(t.Context(), "r1", false)
	checkStart(t, &start, ok, "projects/test-project/locations/us-central1", "delete", "/repositories/r1")
}
