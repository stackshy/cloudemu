package vcn

import (
	"context"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/ocierr"
	"github.com/stackshy/cloudemu/v2/services/networking/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

// CreateVPCEndpoint creates a service gateway. cfg.ServiceName carries the
// OCID of the service the gateway fronts, which is what OCI identifies it by.
//
//nolint:gocritic // hugeParam: interface method signature cannot be changed.
func (m *Mock) CreateVPCEndpoint(ctx context.Context, cfg driver.VPCEndpointConfig) (*driver.VPCEndpoint, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	if cfg.VPCID == "" {
		return nil, cerrors.New(cerrors.InvalidArgument, "VCN OCID is required")
	}

	if cfg.ServiceName == "" {
		return nil, cerrors.New(cerrors.InvalidArgument, "service is required")
	}

	if !m.vcns.Has(cfg.VPCID) {
		return nil, cerrors.Newf(cerrors.NotFound, "VCN %q not found", cfg.VPCID)
	}

	id := m.newOCID(typeServiceGateway)
	endpointType := cfg.EndpointType

	if endpointType == "" {
		endpointType = driver.OCIEndpointTypeGateway
	}

	sg := &serviceGatewayData{
		ID:            id,
		VCNID:         cfg.VPCID,
		ServiceName:   cfg.ServiceName,
		EndpointType:  endpointType,
		State:         driver.OCIStateAvailable,
		RouteTableIDs: copyStringSlice(cfg.RouteTableIDs),
		Tags:          copyTags(cfg.Tags),
		CreatedAt:     m.now(),
	}

	m.serviceGWs.Set(id, sg)
	m.record(ctx, id)

	info := toServiceGatewayInfo(sg)

	return &info, nil
}

type serviceGatewayData struct {
	ID            string
	VCNID         string
	ServiceName   string
	EndpointType  string
	State         string
	RouteTableIDs []string
	Tags          map[string]string
	CreatedAt     string
}

// CreateServiceGateway implements driver.OCINetwork.
//
//nolint:gocritic // hugeParam: interface method signature cannot be changed.
func (m *Mock) CreateServiceGateway(ctx context.Context, spec driver.OCIServiceGatewaySpec) (*driver.VPCEndpoint, error) {
	if err := ocierr.RequireCompartment(spec.CompartmentID); err != nil {
		return nil, err
	}

	if len(spec.ServiceIDs) == 0 {
		return nil, cerrors.New(cerrors.InvalidArgument, "at least one service is required")
	}

	cfg := driver.VPCEndpointConfig{VPCID: spec.VCNID, ServiceName: spec.ServiceIDs[0], Tags: spec.Tags}
	if spec.RouteTableID != "" {
		cfg.RouteTableIDs = []string{spec.RouteTableID}
	}

	return m.CreateVPCEndpoint(scope.WithCompartment(ctx, spec.CompartmentID), cfg)
}

// DeleteVPCEndpoint deletes a service gateway that no route rule targets.
func (m *Mock) DeleteVPCEndpoint(_ context.Context, id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	if !m.serviceGWs.Has(id) {
		return serviceGatewayNotFound(id)
	}

	if err := m.checkNotRouted("service gateway", id); err != nil {
		return err
	}

	m.serviceGWs.Delete(id)
	m.forget(id)

	return nil
}

// DescribeVPCEndpoints returns service gateways matching the given OCIDs, or
// all if empty.
func (m *Mock) DescribeVPCEndpoints(_ context.Context, ids []string) ([]driver.VPCEndpoint, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	return describeResources(m.serviceGWs, ids, toServiceGatewayInfo), nil
}

// ModifyVPCEndpoint updates a service gateway's services, route table and tags.
//
//nolint:gocritic // hugeParam: interface method signature cannot be changed.
func (m *Mock) ModifyVPCEndpoint(_ context.Context, id string, cfg driver.VPCEndpointConfig) (*driver.VPCEndpoint, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	var out driver.VPCEndpoint

	err := mutate(m.serviceGWs, id, serviceGatewayNotFound(id), func(sg *serviceGatewayData) error {
		if cfg.ServiceName != "" {
			sg.ServiceName = cfg.ServiceName
		}

		if len(cfg.RouteTableIDs) > 0 {
			sg.RouteTableIDs = copyStringSlice(cfg.RouteTableIDs)
		}

		if len(cfg.Tags) > 0 {
			sg.Tags = copyTags(cfg.Tags)
		}

		out = toServiceGatewayInfo(sg)

		return nil
	})
	if err != nil {
		return nil, err
	}

	return &out, nil
}

func serviceGatewayNotFound(id string) error {
	return cerrors.Newf(cerrors.NotFound, "service gateway %q not found", id)
}

func toServiceGatewayInfo(sg *serviceGatewayData) driver.VPCEndpoint {
	return driver.VPCEndpoint{
		ID:            sg.ID,
		VPCID:         sg.VCNID,
		ServiceName:   sg.ServiceName,
		EndpointType:  sg.EndpointType,
		State:         sg.State,
		RouteTableIDs: copyStringSlice(sg.RouteTableIDs),
		Tags:          copyTags(sg.Tags),
		CreatedAt:     sg.CreatedAt,
	}
}
