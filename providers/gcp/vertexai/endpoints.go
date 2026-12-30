package vertexai

import (
	"context"
	"maps"
	"slices"
	"strings"

	"github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/vertexai/driver"
)

//nolint:gocritic // cfg is passed by value to match the by-value Create* convention across the driver.
func (m *Mock) CreateEndpoint(ctx context.Context, cfg driver.EndpointConfig) (*driver.Operation, *driver.Endpoint, error) {
	now := m.now()
	// Endpoints carry a client-chosen numeric id (endpointId query param); the
	// server assigns one only when the caller omits it. Terraform reads the
	// resource back at the id it supplied, so honoring endpointId is required.
	name := m.projectResName(cfg.Project, cfg.Location, "endpoints", orID(cfg.EndpointID, m.newID()))
	ep := &driver.Endpoint{
		Name:         name,
		DisplayName:  cfg.DisplayName,
		Description:  cfg.Description,
		Network:      cfg.Network,
		TrafficSplit: map[string]int{},
		Labels:       maps.Clone(cfg.Labels),
		CreateTime:   now,
		UpdateTime:   now,
		Etag:         m.newEtag(),
	}
	m.endpoints.Set(name, ep)
	m.emitMetric(ctx, "endpoint/count", 1, map[string]string{dimLocation: orLocation(cfg.Location)})

	return m.doneOp(cfg.Location, name, "CreateEndpoint", ep), ep.Clone(), nil
}

func (m *Mock) PatchEndpoint(_ context.Context, name string, upd driver.EndpointUpdate) (*driver.Endpoint, error) {
	// Only fields the update mask named are touched.
	return m.editEndpoint(name, func(ep *driver.Endpoint) {
		if upd.DisplayName != nil {
			ep.DisplayName = *upd.DisplayName
		}

		if upd.Description != nil {
			ep.Description = *upd.Description
		}

		if upd.Network != nil {
			ep.Network = *upd.Network
		}

		if upd.SetLabels {
			ep.Labels = maps.Clone(upd.Labels)
		}

		ep.Etag = m.newEtag()
	})
}

func (m *Mock) GetEndpoint(_ context.Context, name string) (*driver.Endpoint, error) {
	ep, ok := m.endpoints.Get(name)
	if !ok {
		return nil, errors.Newf(errors.NotFound, "endpoint %q not found", name)
	}

	return ep.Clone(), nil
}

func (m *Mock) ListEndpoints(_ context.Context, location string) ([]driver.Endpoint, error) {
	out := make([]driver.Endpoint, 0)

	for _, ep := range m.endpoints.All() {
		if location == "" || locationOf(ep.Name) == location {
			out = append(out, *ep.Clone())
		}
	}

	return out, nil
}

func (m *Mock) DeleteEndpoint(_ context.Context, name string) (*driver.Operation, error) {
	if !m.endpoints.Has(name) {
		return nil, errors.Newf(errors.NotFound, "endpoint %q not found", name)
	}

	m.endpoints.Delete(name)

	return m.doneOp(locationOf(name), name, "DeleteEndpoint", nil), nil
}

//nolint:gocritic // dm matches the driver signature; copied on entry.
func (m *Mock) DeployModel(_ context.Context, endpoint string, dm driver.DeployedModel) (*driver.Operation, *driver.Endpoint, error) {
	if !m.endpoints.Has(endpoint) {
		return nil, nil, errors.Newf(errors.NotFound, "endpoint %q not found", endpoint)
	}

	// The model being deployed must exist. Real Vertex AI rejects an unknown
	// model resource with NOT_FOUND rather than deploying a dangling reference.
	if dm.Model != "" {
		base, _, _ := strings.Cut(dm.Model, "@")
		if !m.models.Has(base) {
			return nil, nil, errors.Newf(errors.NotFound, "model %q not found", dm.Model)
		}
	}

	if dm.ID == "" {
		dm.ID = m.newID()
	}

	if dm.CreateTime == "" {
		dm.CreateTime = m.now()
	}

	out, err := m.editEndpoint(endpoint, func(ep *driver.Endpoint) {
		ep.DeployedModels = append(ep.DeployedModels, dm)
		// Rebalance traffic evenly across every deployed model so each keeps a
		// split entry and the total stays at 100 (real multi-model endpoints
		// never drop a deployed model from the split).
		ep.TrafficSplit = evenTrafficSplit(ep.DeployedModels)
	})
	if err != nil {
		return nil, nil, err
	}

	return m.doneOp(locationOf(endpoint), endpoint, "DeployModel", dm), out, nil
}

// editEndpoint applies edit to an endpoint, stamps its update time and returns
// a copy of the result.
func (m *Mock) editEndpoint(name string, edit func(ep *driver.Endpoint)) (*driver.Endpoint, error) {
	var out *driver.Endpoint

	found, _ := m.endpoints.Mutate(name, func(p **driver.Endpoint) error {
		edit(*p)
		(*p).UpdateTime = m.now()
		out = (*p).Clone()

		return nil
	})
	if !found {
		return nil, errors.Newf(errors.NotFound, "endpoint %q not found", name)
	}

	return out, nil
}

// evenTrafficSplit distributes 100% as evenly as possible across the deployed
// models, assigning any rounding remainder to the first model so the split
// always totals exactly 100. Returns an empty (non-nil) map when none remain.
func evenTrafficSplit(models []driver.DeployedModel) map[string]int {
	split := make(map[string]int, len(models))
	if len(models) == 0 {
		return split
	}

	base := 100 / len(models)
	remainder := 100 % len(models)

	for i, dm := range models {
		share := base
		if i < remainder {
			share++
		}

		split[dm.ID] = share
	}

	return split
}

func (m *Mock) UndeployModel(_ context.Context, endpoint, deployedModelID string) (*driver.Operation, *driver.Endpoint, error) {
	out, err := m.editEndpoint(endpoint, func(ep *driver.Endpoint) {
		ep.DeployedModels = slices.DeleteFunc(ep.DeployedModels, func(d driver.DeployedModel) bool { return d.ID == deployedModelID })
		ep.TrafficSplit = evenTrafficSplit(ep.DeployedModels)
	})
	if err != nil {
		return nil, nil, err
	}

	return m.doneOp(locationOf(endpoint), endpoint, "UndeployModel", nil), out, nil
}

// Predict echoes the request instances back as predictions, which is
// deterministic and adequate for exercising client serialization.
//

func (m *Mock) Predict(ctx context.Context, req driver.PredictRequest) (*driver.PredictResponse, error) {
	ep, ok := m.endpoints.Get(req.Endpoint)
	if !ok {
		return nil, errors.Newf(errors.NotFound, "endpoint %q not found", req.Endpoint)
	}

	// Prediction requires at least one deployed model. Real Vertex AI returns
	// FAILED_PRECONDITION when the endpoint has none.
	if len(ep.DeployedModels) == 0 {
		return nil, errors.Newf(errors.FailedPrecondition,
			"Endpoint %q does not have any deployed models", req.Endpoint)
	}

	m.emitMetric(ctx, "prediction/count", float64(len(req.Instances)), map[string]string{dimEndpoint: req.Endpoint})

	resp := &driver.PredictResponse{
		Predictions:      append([]any{}, req.Instances...),
		DeployedModelID:  ep.DeployedModels[0].ID,
		Model:            ep.DeployedModels[0].Model,
		ModelDisplayName: ep.DeployedModels[0].DisplayName,
	}

	return resp, nil
}

func (m *Mock) RawPredict(ctx context.Context, endpoint string, body []byte) ([]byte, error) {
	if !m.endpoints.Has(endpoint) {
		return nil, errors.Newf(errors.NotFound, "endpoint %q not found", endpoint)
	}

	m.emitMetric(ctx, "prediction/count", 1, map[string]string{dimEndpoint: endpoint})

	out := make([]byte, len(body))
	copy(out, body)

	return out, nil
}
