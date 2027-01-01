package databricks

import (
	"context"
	"slices"
	"strings"

	"github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/idgen"
	"github.com/stackshy/cloudemu/v2/services/databricks/driver"
)

var _ driver.ServingEndpoints = (*Mock)(nil)

// CreateServingEndpoint creates an endpoint, ready at once.
//
//nolint:gocritic // cfg matches the driver interface; copied once on entry.
func (m *Mock) CreateServingEndpoint(
	ctx context.Context, workspaceID string, cfg driver.ServingEndpointConfig,
) (*driver.ServingEndpoint, error) {
	ws, done, err := m.openWorkspace(workspaceID)
	if err != nil {
		return nil, err
	}
	defer done()

	if strings.TrimSpace(cfg.Name) == "" || strings.Contains(cfg.Name, "/") {
		return nil, errors.Newf(errors.InvalidArgument, "invalid serving endpoint name %q", cfg.Name)
	}

	now := m.opts.Clock.Now().UTC()
	ep := cloneServing(&driver.ServingEndpoint{
		ServingEndpointConfig: cfg, ID: strings.ReplaceAll(idgen.UUID(), "-", ""), Creator: callerName(ctx),
		ConfigVersion: 1, CreatedAt: now, UpdatedAt: now,
	})
	ep.Tags = mergeTags(nil, cfg.Tags)
	nameEntities(&ep.Config)

	if !m.serving.SetIfAbsent(ws.key(cfg.Name), ep) {
		return nil, errors.Newf(errors.AlreadyExists, "Endpoint with name '%s' already exists.", cfg.Name)
	}

	return cloneServing(ep), nil
}

// GetServingEndpoint returns an endpoint by name.
func (m *Mock) GetServingEndpoint(_ context.Context, workspaceID, name string) (*driver.ServingEndpoint, error) {
	ws, done, err := m.openWorkspace(workspaceID)
	if err != nil {
		return nil, err
	}
	defer done()

	ep, ok := m.serving.Get(ws.key(name))
	if !ok {
		return nil, noServing(name)
	}

	return cloneServing(ep), nil
}

// ListServingEndpoints returns the endpoints of a workspace, by name.
func (m *Mock) ListServingEndpoints(_ context.Context, workspaceID string) ([]driver.ServingEndpoint, error) {
	ws, done, err := m.openWorkspace(workspaceID)
	if err != nil {
		return nil, err
	}
	defer done()

	out := []driver.ServingEndpoint{}

	rangeWorkspace(m.serving, ws, func(_ string, ep *driver.ServingEndpoint) { out = append(out, *cloneServing(ep)) })

	return out, nil
}

// UpdateServingConfig replaces the models of an endpoint.
func (m *Mock) UpdateServingConfig(
	_ context.Context, workspaceID, name string, cfg driver.ServingConfig,
) (*driver.ServingEndpoint, error) {
	return m.changeServing(workspaceID, name, func(ep *driver.ServingEndpoint) {
		ep.Config = cloneServingConfig(&cfg)
		ep.ConfigVersion++
		nameEntities(&ep.Config)
	})
}

// PatchServingTags changes the tags of an endpoint.
func (m *Mock) PatchServingTags(
	_ context.Context, workspaceID, name string, add []driver.ServingTag, remove []string,
) ([]driver.ServingTag, error) {
	ep, err := m.changeServing(workspaceID, name, func(ep *driver.ServingEndpoint) {
		ep.Tags = slices.DeleteFunc(ep.Tags, func(t driver.ServingTag) bool { return slices.Contains(remove, t.Key) })
		ep.Tags = mergeTags(ep.Tags, add)
	})
	if err != nil {
		return nil, err
	}

	return ep.Tags, nil
}

// DeleteServingEndpoint deletes an endpoint.
func (m *Mock) DeleteServingEndpoint(_ context.Context, workspaceID, name string) error {
	ws, done, err := m.openWorkspace(workspaceID)
	if err != nil {
		return err
	}
	defer done()

	if !m.serving.Delete(ws.key(name)) {
		return noServing(name)
	}

	return nil
}

func (m *Mock) changeServing(workspaceID, name string, change func(*driver.ServingEndpoint)) (*driver.ServingEndpoint, error) {
	ws, done, err := m.openWorkspace(workspaceID)
	if err != nil {
		return nil, err
	}
	defer done()

	var out *driver.ServingEndpoint

	if !m.serving.Update(ws.key(name), func(ep *driver.ServingEndpoint) *driver.ServingEndpoint {
		ep = cloneServing(ep)
		change(ep)
		ep.UpdatedAt = m.opts.Clock.Now().UTC()
		out = cloneServing(ep)

		return ep
	}) {
		return nil, noServing(name)
	}

	return out, nil
}

// nameEntities gives an entity without a name the one Databricks makes of its
// model and version.
func nameEntities(cfg *driver.ServingConfig) {
	for _, list := range [][]driver.ServedEntity{cfg.Entities, cfg.Models} {
		for i := range list {
			if list[i].Name != "" {
				continue
			}

			list[i].Name = strings.ReplaceAll(list[i].Entity, ".", "_")
			if list[i].Version != "" {
				list[i].Name += "-" + list[i].Version
			}
		}
	}
}

// mergeTags returns tags with the values of more, one per key.
func mergeTags(tags, more []driver.ServingTag) []driver.ServingTag {
	tags = slices.Clone(tags)

	for _, t := range more {
		if i := slices.IndexFunc(tags, func(have driver.ServingTag) bool { return have.Key == t.Key }); i >= 0 {
			tags[i] = t
		} else {
			tags = append(tags, t)
		}
	}

	return tags
}

func noServing(name string) error {
	return errors.Newf(errors.NotFound, "Endpoint with name '%s' does not exist.", name)
}

func cloneServing(ep *driver.ServingEndpoint) *driver.ServingEndpoint {
	out := *ep
	out.Config = cloneServingConfig(&ep.Config)
	out.Tags = slices.Clone(ep.Tags)

	return &out
}

func cloneServingConfig(cfg *driver.ServingConfig) driver.ServingConfig {
	return driver.ServingConfig{
		Entities: cloneEntities(cfg.Entities), Models: cloneEntities(cfg.Models), Traffic: slices.Clone(cfg.Traffic),
	}
}

func cloneEntities(in []driver.ServedEntity) []driver.ServedEntity {
	out := slices.Clone(in)
	for i := range out {
		out[i].Settings = slices.Clone(out[i].Settings)
	}

	return out
}
