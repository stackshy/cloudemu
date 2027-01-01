package kms

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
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
	autokeyModeUnspecified    = "KEY_PROJECT_RESOLUTION_MODE_UNSPECIFIED"
	autokeyResourceProject    = "RESOURCE_PROJECT"
)

// Ancestry returns a project and the resources above it, bottom up.
type Ancestry func(ctx context.Context, project string) ([]crmdriver.ResourceID, error)

// SetAncestry wires the lookup of the folder a project is in.
func (m *Mock) SetAncestry(fn Ancestry) {
	m.ancestry = fn
}

// SetProjects wires the check that a project, named by ID or number, exists.
func (m *Mock) SetProjects(exists func(ctx context.Context, idOrNumber string) bool) {
	m.projectExists = exists
}

// keyProjectExists reports whether the key project of a config is there.
func (m *Mock) keyProjectExists(ctx context.Context, keyProject string) bool {
	return m.projectExists == nil || m.projectExists(ctx, strings.TrimPrefix(keyProject, "projects/"))
}

func autokeyName(parent string) string { return parent + "/autokeyConfig" }

// GetAutokeyConfig returns the settings of parent, unset ones until written.
func (m *Mock) GetAutokeyConfig(ctx context.Context, parent string) (driver.GCPAutokeyConfig, error) {
	m.mu.Lock()
	cfg := m.storedAutokey(parent)
	m.mu.Unlock()

	// The project check asks Resource Manager, so it runs outside the lock.
	if cfg.KeyProject != "" && !m.keyProjectExists(ctx, cfg.KeyProject) {
		cfg.State = autokeyStateKeyGone
	}

	return cfg, nil
}

// storedAutokey is the config of parent with its etag. The caller holds m.mu.
func (m *Mock) storedAutokey(parent string) driver.GCPAutokeyConfig {
	cfg, ok := m.autokeys.Get(autokeyName(parent))
	if !ok {
		cfg = driver.GCPAutokeyConfig{Parent: parent, State: autokeyStateUninitialized}
	}

	cfg.Etag = autokeyEtag(&cfg)

	return cfg
}

// autokeyEtag is a checksum of what a caller can set.
func autokeyEtag(cfg *driver.GCPAutokeyConfig) string {
	sum := sha256.Sum256([]byte(cfg.Parent + "\n" + cfg.KeyProject + "\n" + cfg.ResolutionMode))

	return base64.StdEncoding.EncodeToString(sum[:12])
}

// UpdateAutokeyConfig writes the key project and resolution mode that mask
// names. An etag in in must be the one of the stored config.
func (m *Mock) UpdateAutokeyConfig(
	ctx context.Context, in *driver.GCPAutokeyConfig, mask []string,
) (driver.GCPAutokeyConfig, error) {
	if err := checkAutokeyUpdate(in, mask); err != nil {
		return driver.GCPAutokeyConfig{}, err
	}

	// The project check asks Resource Manager, so it runs outside the lock and
	// again when the stored config changed meanwhile.
	for {
		m.mu.Lock()
		before := m.storedAutokey(in.Parent)
		m.mu.Unlock()

		next, err := nextAutokey(&before, in, mask)
		if err != nil {
			return driver.GCPAutokeyConfig{}, err
		}

		// Real Cloud KMS checks the caller's permission on the key project,
		// which no one has on a project that is not there.
		gone := next.KeyProject != "" && !m.keyProjectExists(ctx, next.KeyProject)
		if gone && namesKeyProject(mask) {
			return driver.GCPAutokeyConfig{}, cerrors.Newf(cerrors.PermissionDenied,
				"Permission 'cloudkms.cryptoKeys.setIamPolicy' denied on %s (or it may not exist)", next.KeyProject)
		}

		if !m.swapAutokey(before.Etag, &next) {
			continue
		}

		if gone {
			next.State = autokeyStateKeyGone
		}

		return next, nil
	}
}

// namesKeyProject reports whether an update writes the key project.
func namesKeyProject(mask []string) bool {
	return slices.Contains(mask, "keyProject") || slices.Contains(mask, "key_project")
}

// nextAutokey is stored with the fields mask names taken from in.
func nextAutokey(stored, in *driver.GCPAutokeyConfig, mask []string) (driver.GCPAutokeyConfig, error) {
	cfg := *stored

	if in.Etag != "" && in.Etag != cfg.Etag {
		return cfg, cerrors.Newf(cerrors.Aborted, "etag mismatch on %s", autokeyName(in.Parent))
	}

	if err := applyAutokeyMask(&cfg, in, mask); err != nil {
		return cfg, err
	}

	if cfg.ResolutionMode == autokeyResourceProject && cfg.KeyProject != "" {
		return cfg, invalid("key_project must not be set with RESOURCE_PROJECT")
	}

	cfg.State = autokeyStateUninitialized
	if cfg.KeyProject != "" || cfg.ResolutionMode != "" {
		cfg.State = autokeyStateActive
	}

	cfg.Etag = autokeyEtag(&cfg)

	return cfg, nil
}

// swapAutokey stores next unless the config changed since it had etag.
func (m *Mock) swapAutokey(etag string, next *driver.GCPAutokeyConfig) bool {
	m.mu.Lock()
	defer m.mu.Unlock()

	if m.storedAutokey(next.Parent).Etag != etag {
		return false
	}

	m.autokeys.Set(autokeyName(next.Parent), *next)

	return true
}

// checkAutokeyUpdate checks the request itself, before the stored config.
func checkAutokeyUpdate(in *driver.GCPAutokeyConfig, mask []string) error {
	if len(mask) == 0 {
		return invalid("update_mask is required")
	}

	project, ok := strings.CutPrefix(in.KeyProject, "projects/")
	if in.KeyProject != "" && (!ok || project == "" || strings.Contains(project, "/")) {
		return invalid("key_project must be in the form projects/{project}")
	}

	modes := []string{"", autokeyModeUnspecified, "DEDICATED_KEY_PROJECT", autokeyResourceProject, "DISABLED"}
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
			if cfg.ResolutionMode == autokeyModeUnspecified {
				cfg.ResolutionMode = ""
			}
		default:
			return invalid("invalid update_mask field %q", field)
		}
	}

	return nil
}

// EffectiveAutokeyConfig returns the settings of parent, else those of the
// nearest folder above a project that has settings.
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

		inherited, err := m.GetAutokeyConfig(ctx, "folders/"+r.ID)
		if err != nil || inherited.State != autokeyStateUninitialized {
			return inherited, err
		}
	}

	return cfg, nil
}
