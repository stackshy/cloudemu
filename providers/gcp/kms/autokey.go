package kms

import (
	"context"
	"slices"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	driver "github.com/stackshy/cloudemu/v2/services/kms/driver"
	crmdriver "github.com/stackshy/cloudemu/v2/services/resourcemanager/driver"
)

const (
	autokeyStateActive        = "ACTIVE"
	autokeyStateUninitialized = "UNINITIALIZED"
	autokeyStateKeyGone       = "KEY_PROJECT_DELETED"
	autokeyResourceProject    = "RESOURCE_PROJECT"
)

// Ancestry returns a project and the resources above it, bottom up.
type Ancestry func(ctx context.Context, project string) ([]crmdriver.ResourceID, error)

// SetAncestry wires the lookup of the folder a project is in.
func (m *Mock) SetAncestry(fn Ancestry) {
	m.ancestry = fn
}

// SetProjects wires the check that a project, named by ID or number, exists.
func (m *Mock) SetProjects(exists func(idOrNumber string) bool) {
	m.projectExists = exists
}

// keyProjectExists reports whether the key project of a config is there.
func (m *Mock) keyProjectExists(keyProject string) bool {
	return m.projectExists == nil || m.projectExists(strings.TrimPrefix(keyProject, "projects/"))
}

func autokeyName(parent string) string { return parent + "/autokeyConfig" }

// GetAutokeyConfig returns the settings of parent, unset ones until written.
func (m *Mock) GetAutokeyConfig(_ context.Context, parent string) (driver.GCPAutokeyConfig, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	cfg, ok := m.autokeys.Get(autokeyName(parent))
	if !ok {
		cfg = driver.GCPAutokeyConfig{Parent: parent, State: autokeyStateUninitialized}
	}

	if cfg.KeyProject != "" && !m.keyProjectExists(cfg.KeyProject) {
		cfg.State = autokeyStateKeyGone
	}

	return cfg, nil
}

// UpdateAutokeyConfig writes the key project and resolution mode that mask
// names.
func (m *Mock) UpdateAutokeyConfig(
	_ context.Context, in *driver.GCPAutokeyConfig, mask []string,
) (driver.GCPAutokeyConfig, error) {
	if err := checkAutokeyUpdate(in, mask); err != nil {
		return driver.GCPAutokeyConfig{}, err
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	cfg, _ := m.autokeys.Get(autokeyName(in.Parent))
	cfg.Parent = in.Parent

	if err := applyAutokeyMask(&cfg, in, mask); err != nil {
		return driver.GCPAutokeyConfig{}, err
	}

	if cfg.ResolutionMode == autokeyResourceProject && cfg.KeyProject != "" {
		return driver.GCPAutokeyConfig{}, invalid("key_project must not be set with RESOURCE_PROJECT")
	}

	// Real Cloud KMS checks the caller's permission on the key project, which
	// no one has on a project that is not there.
	if cfg.KeyProject != "" && !m.keyProjectExists(cfg.KeyProject) {
		return driver.GCPAutokeyConfig{}, cerrors.Newf(cerrors.PermissionDenied,
			"Permission 'cloudkms.cryptoKeys.setIamPolicy' denied on %s (or it may not exist)", cfg.KeyProject)
	}

	cfg.State = autokeyStateUninitialized
	if cfg.KeyProject != "" || cfg.ResolutionMode != "" {
		cfg.State = autokeyStateActive
	}

	m.autokeys.Set(autokeyName(in.Parent), cfg)

	return cfg, nil
}

// checkAutokeyUpdate checks the request itself, before the stored config.
func checkAutokeyUpdate(in *driver.GCPAutokeyConfig, mask []string) error {
	if len(mask) == 0 {
		return invalid("update_mask is required")
	}

	if in.KeyProject != "" && !strings.HasPrefix(in.KeyProject, "projects/") {
		return invalid("key_project must be in the form projects/{project}")
	}

	modes := []string{"", "DEDICATED_KEY_PROJECT", autokeyResourceProject, "DISABLED"}
	if !slices.Contains(modes, in.ResolutionMode) {
		return invalid("invalid key_project_resolution_mode %q", in.ResolutionMode)
	}

	return nil
}

// applyAutokeyMask copies the fields mask names from in to cfg.
func applyAutokeyMask(cfg, in *driver.GCPAutokeyConfig, mask []string) error {
	for _, field := range mask {
		switch field {
		case "keyProject", "key_project":
			cfg.KeyProject = in.KeyProject
		case "keyProjectResolutionMode", "key_project_resolution_mode":
			cfg.ResolutionMode = in.ResolutionMode
		default:
			return invalid("invalid update_mask field %q", field)
		}
	}

	return nil
}

// EffectiveAutokeyConfig returns the settings of parent, else those of the
// folder a project is in.
func (m *Mock) EffectiveAutokeyConfig(ctx context.Context, parent string) (driver.GCPAutokeyConfig, error) {
	cfg, err := m.GetAutokeyConfig(ctx, parent)
	if err != nil || cfg.State != autokeyStateUninitialized {
		return cfg, err
	}

	project, isProject := strings.CutPrefix(parent, "projects/")
	if !isProject || m.ancestry == nil {
		return cfg, nil
	}

	above, err := m.ancestry(ctx, project)
	if err != nil {
		return driver.GCPAutokeyConfig{}, err
	}

	for _, r := range above {
		if r.Type != "folder" {
			continue
		}

		return m.GetAutokeyConfig(ctx, "folders/"+r.ID)
	}

	return cfg, nil
}
