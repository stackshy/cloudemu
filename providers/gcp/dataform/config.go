package dataform

import (
	"context"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	dfdriver "github.com/stackshy/cloudemu/v2/services/dataform/driver"
)

func configName(project, location string) string {
	return "projects/" + project + "/locations/" + location + "/config"
}

// GetConfig returns the settings of a location, empty until they are set.
func (m *Mock) GetConfig(_ context.Context, project, location string) (*dfdriver.Config, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	cfg, ok := m.configs.Get(configName(project, location))
	if !ok {
		cfg = dfdriver.Config{Project: project, Location: location}
	}

	return &cfg, nil
}

// UpdateConfig writes the fields of in that mask names, all when empty. The
// default KMS key is the one field that can be written.
func (m *Mock) UpdateConfig(_ context.Context, in *dfdriver.Config, mask []string) (*dfdriver.Config, error) {
	for _, field := range mask {
		if field != "defaultKmsKeyName" && field != "default_kms_key_name" && field != "*" {
			return nil, cerrors.Newf(cerrors.InvalidArgument, "Invalid update_mask field %q", field)
		}
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	cfg := *in
	m.configs.Set(configName(cfg.Project, cfg.Location), cfg)

	return &cfg, nil
}
