// Package apigateway provides an in-memory mock of the Google API Gateway
// control plane (apigateway.googleapis.com). It models apis, their api configs,
// and gateways and the long-running operations their mutating RPCs return. It is
// control-plane only: IAM verbs and any real request routing (the data plane)
// are out of scope.
package apigateway

import (
	"context"
	"encoding/json"
	"strings"
	"sync"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/gcperr"
	"github.com/stackshy/cloudemu/v2/internal/memstore"
	"github.com/stackshy/cloudemu/v2/providers/operations"
	agdriver "github.com/stackshy/cloudemu/v2/services/apigatewaygcp/driver"
	opdriver "github.com/stackshy/cloudemu/v2/services/operations/driver"
)

var _ agdriver.APIGateway = (*Mock)(nil)

const (
	apisColl     = "apis"
	configsColl  = "configs"
	gatewaysColl = "gateways"

	// apiConfigField is the gateway body key that references the api config the
	// gateway serves, as a full resource name.
	apiConfigField = "apiConfig"
)

// Mock is the in-memory API Gateway control-plane implementation. Each resource
// collection is a separate store keyed by its full GCP resource name, so a
// trailing-slash-bounded prefix scan cascades an api delete to its configs.
type Mock struct {
	mu sync.RWMutex

	apis     *memstore.Store[agdriver.Resource]
	configs  *memstore.Store[agdriver.Resource]
	gateways *memstore.Store[agdriver.Resource]

	opts *config.Options
	// ops holds the operations the mutating calls return.
	ops opdriver.Store

	writes *memstore.Counter // of the whole state, for Generation
}

// New creates a new API Gateway mock.
// The operations it returns are recorded in ops and read back from it.
func New(opts *config.Options, ops opdriver.Store) *Mock {
	writes := memstore.NewCounter()
	counted := memstore.WithCounter(writes)

	return &Mock{
		writes:   writes,
		apis:     memstore.New[agdriver.Resource](counted),
		configs:  memstore.New[agdriver.Resource](counted),
		gateways: memstore.New[agdriver.Resource](counted),
		opts:     opts,
		ops:      ops,
	}
}

// apiName builds the full resource name of an api (or an api collection prefix
// when id is empty).
func apiName(project, location, id string) string {
	base := "projects/" + project + "/locations/" + location + "/" + apisColl + "/"
	if id == "" {
		return base
	}

	return base + id
}

// configName builds the full resource name of an api config under its parent
// api.
func configName(project, location, api, id string) string {
	return apiName(project, location, api) + "/" + configsColl + "/" + id
}

// gatewayName builds the full resource name of a gateway.
func gatewayName(project, location, id string) string {
	return "projects/" + project + "/locations/" + location + "/" + gatewaysColl + "/" + id
}

func notFoundErr(kind, name string) error {
	return cerrors.Newf(cerrors.NotFound, "%s %q not found", kind, name)
}

// newOp records the completed operation that did opType on target and returns
// it. res is the resource as the call left it, nil after a delete. The caller
// holds the write lock.
func (m *Mock) newOp(
	ctx context.Context, project, location, opType, target string, res *agdriver.Resource,
) (*agdriver.Operation, error) {
	start := operations.LocationStart(m.opts.Clock, agdriver.OperationService, project, location, opType, target)

	if version := agdriver.APIVersionFrom(ctx); version != "" {
		raw, err := json.Marshal(version)
		if err != nil {
			return nil, err
		}

		start.Detail = raw
	}

	rec, err := operations.RecordResult(m.ops, start, res)
	if err != nil {
		return nil, err
	}

	return toOperation(&rec)
}

// toOperation is a record in the driver's shape.
func toOperation(rec *opdriver.Operation) (*agdriver.Operation, error) {
	op := &agdriver.Operation{
		Name: rec.Name, Done: rec.Done, TargetName: rec.Target, Type: rec.Type, CreateTime: rec.Created,
	}
	if rec.Detail != nil {
		if err := json.Unmarshal(rec.Detail, &op.APIVersion); err != nil {
			return nil, err
		}
	}

	if rec.Result == nil {
		return op, nil
	}

	op.Resource = &agdriver.Resource{}
	if err := json.Unmarshal(rec.Result, op.Resource); err != nil {
		return nil, err
	}

	return op, nil
}

// store returns a stored resource clone for a create response, minting the
// timestamps from the clock. The caller holds the write lock.
func (m *Mock) store(s *memstore.Store[agdriver.Resource], key string, res *agdriver.Resource) agdriver.Resource {
	now := m.opts.Clock.Now().UTC()
	res.CreateTime = now
	res.UpdateTime = now
	s.Set(key, res.Clone())

	return res.Clone()
}

// getFrom returns a resource by key, cloned.
func (m *Mock) getFrom(s *memstore.Store[agdriver.Resource], kind, key string) (*agdriver.Resource, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	r, ok := s.Get(key)
	if !ok {
		return nil, notFoundErr(kind, key)
	}

	out := r.Clone()

	return &out, nil
}

// listPrefixed returns every resource whose key starts with prefix, ordered by
// resource name.
func (m *Mock) listPrefixed(s *memstore.Store[agdriver.Resource], prefix string) []agdriver.Resource {
	m.mu.RLock()
	defer m.mu.RUnlock()

	all := s.SortedValues()
	out := make([]agdriver.Resource, 0, len(all))

	for i := range all {
		key := m.keyOf(s, &all[i])
		if strings.HasPrefix(key, prefix) {
			out = append(out, all[i].Clone())
		}
	}

	return out
}

// keyOf reconstructs the store key for a resource from its identity components.
func (m *Mock) keyOf(s *memstore.Store[agdriver.Resource], r *agdriver.Resource) string {
	switch s {
	case m.configs:
		return configName(r.Project, r.Location, r.API, r.ID)
	case m.gateways:
		return gatewayName(r.Project, r.Location, r.ID)
	default:
		return apiName(r.Project, r.Location, r.ID)
	}
}

// patchIn applies a masked update to a stored resource and returns the completed
// LRO. Only the masked top-level body fields are written; a field outside the
// mask is left untouched. An empty mask replaces every field present in the
// request body.
func (m *Mock) patchIn(
	ctx context.Context, s *memstore.Store[agdriver.Resource], kind, key string, cfg *agdriver.Config, mask []string,
) (*agdriver.Resource, *agdriver.Operation, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	r, ok := s.Get(key)
	if !ok {
		return nil, nil, notFoundErr(kind, key)
	}

	r = r.Clone()
	applyMask(&r, cfg.Fields, mask)
	r.UpdateTime = m.opts.Clock.Now().UTC()
	s.Set(key, r)

	out := r.Clone()

	op, err := m.newOp(ctx, cfg.Project, cfg.Location, "update", key, &out)
	if err != nil {
		return nil, nil, err
	}

	return &out, op, nil
}

// delFrom removes a resource by key and returns the completed LRO.
func (m *Mock) delFrom(
	ctx context.Context, s *memstore.Store[agdriver.Resource], kind, project, location, key string,
) (*agdriver.Operation, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	if !s.Has(key) {
		return nil, notFoundErr(kind, key)
	}

	s.Delete(key)

	return m.newOp(ctx, project, location, "delete", key, nil)
}

// CreateAPI provisions a new api.
func (m *Mock) CreateAPI(ctx context.Context, cfg *agdriver.Config) (*agdriver.Resource, *agdriver.Operation, error) {
	if err := requireIDLocation(cfg, "apiId"); err != nil {
		return nil, nil, err
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	key := apiName(cfg.Project, cfg.Location, cfg.ID)
	if m.apis.Has(key) {
		return nil, nil, cerrors.Newf(cerrors.AlreadyExists, "api %q already exists", key)
	}

	out := m.store(m.apis, key, &agdriver.Resource{
		Project: cfg.Project, Location: cfg.Location, ID: cfg.ID, Fields: cfg.Fields,
	})

	op, err := m.newOp(ctx, cfg.Project, cfg.Location, "create", key, &out)
	if err != nil {
		return nil, nil, err
	}

	return &out, op, nil
}

// GetAPI returns an api by identity.
func (m *Mock) GetAPI(_ context.Context, project, location, id string) (*agdriver.Resource, error) {
	return m.getFrom(m.apis, "api", apiName(project, location, id))
}

// ListAPIs returns every api in a project+location.
func (m *Mock) ListAPIs(_ context.Context, project, location string) ([]agdriver.Resource, error) {
	return m.listPrefixed(m.apis, apiName(project, location, "")), nil
}

// PatchAPI applies a masked update to an api.
func (m *Mock) PatchAPI(ctx context.Context, cfg *agdriver.Config, mask []string) (
	*agdriver.Resource, *agdriver.Operation, error,
) {
	return m.patchIn(ctx, m.apis, "api", apiName(cfg.Project, cfg.Location, cfg.ID), cfg, mask)
}

// DeleteAPI removes an api and cascades to its api configs. The cascade prefix
// is trailing-slash-bounded so deleting api "a1" never touches "a10"'s configs.
func (m *Mock) DeleteAPI(ctx context.Context, project, location, id string) (*agdriver.Operation, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	key := apiName(project, location, id)
	if !m.apis.Has(key) {
		return nil, notFoundErr("api", key)
	}

	m.apis.Delete(key)
	deletePrefixed(m.configs, key+"/"+configsColl+"/")

	return m.newOp(ctx, project, location, "delete", key, nil)
}

// CreateAPIConfig provisions a new api config under an existing api.
func (m *Mock) CreateAPIConfig(ctx context.Context, cfg *agdriver.Config) (
	*agdriver.Resource, *agdriver.Operation, error,
) {
	if err := requireIDLocation(cfg, "apiConfigId"); err != nil {
		return nil, nil, err
	}

	if cfg.API == "" {
		return nil, nil, cerrors.New(cerrors.InvalidArgument, "api is required")
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	parent := apiName(cfg.Project, cfg.Location, cfg.API)
	if !m.apis.Has(parent) {
		return nil, nil, notFoundErr("api", parent)
	}

	key := configName(cfg.Project, cfg.Location, cfg.API, cfg.ID)
	if m.configs.Has(key) {
		return nil, nil, cerrors.Newf(cerrors.AlreadyExists, "apiConfig %q already exists", key)
	}

	out := m.store(m.configs, key, &agdriver.Resource{
		Project: cfg.Project, Location: cfg.Location, API: cfg.API, ID: cfg.ID, Fields: cfg.Fields,
	})

	op, err := m.newOp(ctx, cfg.Project, cfg.Location, "create", key, &out)
	if err != nil {
		return nil, nil, err
	}

	return &out, op, nil
}

// GetAPIConfig returns an api config by identity.
func (m *Mock) GetAPIConfig(_ context.Context, project, location, api, id string) (*agdriver.Resource, error) {
	return m.getFrom(m.configs, "apiConfig", configName(project, location, api, id))
}

// ListAPIConfigs returns every api config under an api.
func (m *Mock) ListAPIConfigs(_ context.Context, project, location, api string) ([]agdriver.Resource, error) {
	return m.listPrefixed(m.configs, apiName(project, location, api)+"/"+configsColl+"/"), nil
}

// PatchAPIConfig applies a masked update to an api config.
func (m *Mock) PatchAPIConfig(ctx context.Context, cfg *agdriver.Config, mask []string) (
	*agdriver.Resource, *agdriver.Operation, error,
) {
	return m.patchIn(ctx, m.configs, "apiConfig", configName(cfg.Project, cfg.Location, cfg.API, cfg.ID), cfg, mask)
}

// DeleteAPIConfig removes a single api config.
func (m *Mock) DeleteAPIConfig(ctx context.Context, project, location, api, id string) (*agdriver.Operation, error) {
	return m.delFrom(ctx, m.configs, "apiConfig", project, location, configName(project, location, api, id))
}

// CreateGateway provisions a new gateway. When the body references an apiConfig,
// the referenced config must exist, matching real API Gateway (a NOT_FOUND
// otherwise).
func (m *Mock) CreateGateway(ctx context.Context, cfg *agdriver.Config) (
	*agdriver.Resource, *agdriver.Operation, error,
) {
	if err := requireIDLocation(cfg, "gatewayId"); err != nil {
		return nil, nil, err
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	if err := m.checkAPIConfigRef(cfg.Fields); err != nil {
		return nil, nil, err
	}

	key := gatewayName(cfg.Project, cfg.Location, cfg.ID)
	if m.gateways.Has(key) {
		return nil, nil, cerrors.Newf(cerrors.AlreadyExists, "gateway %q already exists", key)
	}

	out := m.store(m.gateways, key, &agdriver.Resource{
		Project: cfg.Project, Location: cfg.Location, ID: cfg.ID, Fields: cfg.Fields,
	})

	op, err := m.newOp(ctx, cfg.Project, cfg.Location, "create", key, &out)
	if err != nil {
		return nil, nil, err
	}

	return &out, op, nil
}

// GetGateway returns a gateway by identity.
func (m *Mock) GetGateway(_ context.Context, project, location, id string) (*agdriver.Resource, error) {
	return m.getFrom(m.gateways, "gateway", gatewayName(project, location, id))
}

// ListGateways returns every gateway in a project+location.
func (m *Mock) ListGateways(_ context.Context, project, location string) ([]agdriver.Resource, error) {
	return m.listPrefixed(m.gateways, "projects/"+project+"/locations/"+location+"/"+gatewaysColl+"/"), nil
}

// PatchGateway applies a masked update to a gateway. A masked apiConfig change
// is validated against the configs store.
func (m *Mock) PatchGateway(ctx context.Context, cfg *agdriver.Config, mask []string) (
	*agdriver.Resource, *agdriver.Operation, error,
) {
	m.mu.Lock()
	defer m.mu.Unlock()

	if masked(mask, apiConfigField) {
		if err := m.checkAPIConfigRef(cfg.Fields); err != nil {
			return nil, nil, err
		}
	}

	key := gatewayName(cfg.Project, cfg.Location, cfg.ID)

	r, ok := m.gateways.Get(key)
	if !ok {
		return nil, nil, notFoundErr("gateway", key)
	}

	r = r.Clone()
	applyMask(&r, cfg.Fields, mask)
	r.UpdateTime = m.opts.Clock.Now().UTC()
	m.gateways.Set(key, r)

	out := r.Clone()

	op, err := m.newOp(ctx, cfg.Project, cfg.Location, "update", key, &out)
	if err != nil {
		return nil, nil, err
	}

	return &out, op, nil
}

// DeleteGateway removes a single gateway.
func (m *Mock) DeleteGateway(ctx context.Context, project, location, id string) (*agdriver.Operation, error) {
	return m.delFrom(ctx, m.gateways, "gateway", project, location, gatewayName(project, location, id))
}

// checkAPIConfigRef rejects a gateway body whose apiConfig references a config
// that does not exist. An absent/empty reference is left to the wire layer's
// required-field handling. The caller holds the lock.
func (m *Mock) checkAPIConfigRef(fields map[string]json.RawMessage) error {
	raw, ok := fields[apiConfigField]
	if !ok || len(raw) == 0 || string(raw) == "null" {
		return nil
	}

	var ref string
	if json.Unmarshal(raw, &ref) != nil || ref == "" {
		return nil
	}

	if !m.configs.Has(ref) {
		return notFoundErr("apiConfig", ref)
	}

	return nil
}

// GetOperation returns an operation of this service by name, or a NotFound
// error.
func (m *Mock) GetOperation(ctx context.Context, name string) (*agdriver.Operation, error) {
	rec, err := operations.Owned(ctx, m.ops, agdriver.OperationService, name)
	if err != nil {
		return nil, err
	}

	return toOperation(rec)
}

// requireIDLocation validates the id and location present on every create.
func requireIDLocation(cfg *agdriver.Config, idParam string) error {
	if cfg.ID == "" {
		return gcperr.Invalid(idParam + " is required")
	}

	if cfg.Location == "" {
		return cerrors.New(cerrors.InvalidArgument, "location is required")
	}

	return nil
}

// applyMask folds the masked top-level body fields from desired into the stored
// resource. A mask path's first segment names the top-level field to replace; a
// masked field absent from desired is deleted. An empty mask replaces every
// field present in desired (lenient full-body update).
func applyMask(r *agdriver.Resource, desired map[string]json.RawMessage, mask []string) {
	if r.Fields == nil {
		r.Fields = map[string]json.RawMessage{}
	}

	if len(mask) == 0 {
		for k, v := range desired {
			r.Fields[k] = append(json.RawMessage(nil), v...)
		}

		return
	}

	for _, path := range mask {
		field := path
		if i := strings.IndexByte(path, '.'); i >= 0 {
			field = path[:i]
		}

		if v, ok := desired[field]; ok {
			r.Fields[field] = append(json.RawMessage(nil), v...)
			continue
		}

		delete(r.Fields, field)
	}
}

// masked reports whether field is targeted by the updateMask: an empty mask is a
// lenient full update, otherwise the field's leading path segment must be listed.
func masked(mask []string, field string) bool {
	if len(mask) == 0 {
		return true
	}

	for _, p := range mask {
		seg := p
		if i := strings.IndexByte(p, '.'); i >= 0 {
			seg = p[:i]
		}

		if seg == field {
			return true
		}
	}

	return false
}

// deletePrefixed removes every entry in s whose key starts with prefix.
func deletePrefixed(s *memstore.Store[agdriver.Resource], prefix string) {
	for _, k := range s.Keys() {
		if strings.HasPrefix(k, prefix) {
			s.Delete(k)
		}
	}
}
