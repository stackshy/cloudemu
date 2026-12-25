package loadbalancer

// Network endpoint groups (compute.networkEndpointGroups), zonal, regional and
// global: the endpoint types each scope allows and the attached endpoints.

import (
	"context"
	"fmt"
	"regexp"
	"slices"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/loadbalancer/driver"
)

// GCPEndpointsKey is the reserved body member holding a group's endpoints.
const GCPEndpointsKey = reservedPrefix + "endpoints"

const (
	negVMIPPort      = "GCE_VM_IP_PORT"
	negServerless    = "SERVERLESS"
	negVMIP          = "GCE_VM_IP"
	negPSC           = "PRIVATE_SERVICE_CONNECT"
	negPortmap       = "GCE_VM_IP_PORTMAP"
	negInternetFQDN  = "INTERNET_FQDN_PORT"
	negInternetIP    = "INTERNET_IP_PORT"
	fieldNEGType     = "networkEndpointType"
	fieldDefaultPort = "defaultPort"
	scopeGlobal      = "global"
	maxPort          = 65535
)

// zoneName matches a zone, such as us-central1-a or the AI zone us-central1-ai1a.
var zoneName = regexp.MustCompile(`-(?:[a-z]|ai[0-9]+[a-z])$`)

// negTypes lists the endpoint types a group may have in the given scope.
func negTypes(scope string) []string {
	switch {
	case scope == scopeGlobal:
		return []string{negInternetFQDN, negInternetIP}
	case zoneName.MatchString(scope):
		return []string{negVMIP, negVMIPPort, "NON_GCP_PRIVATE_IP_PORT", negPortmap}
	}

	return []string{negServerless, negPSC, negInternetFQDN, negInternetIP, negPortmap}
}

func prepareNetworkEndpointGroup(res *driver.GCPResource) error {
	if res.Scope != scopeGlobal && zoneName.MatchString(res.Scope) {
		setDefault(res.Body, fieldNEGType, negVMIPPort)
	}

	typ := str(res.Body, fieldNEGType)
	if typ == "" {
		return requiredField(fieldNEGType)
	}

	if !slices.Contains(negTypes(res.Scope), typ) {
		return invalidField(fieldNEGType, typ)
	}

	if port, ok := res.Body[fieldDefaultPort]; ok {
		if n, valid := intOf(port); !valid || n < 1 || n > maxPort {
			return invalidField(fieldDefaultPort, port)
		}
	}

	if typ != negServerless {
		return nil
	}

	return checkServerlessTarget(res.Body)
}

func checkServerlessTarget(body map[string]any) error {
	targets := 0

	for _, k := range []string{"cloudRun", "appEngine", "cloudFunction"} {
		if body[k] != nil {
			targets++
		}
	}

	if targets != 1 {
		return cerrors.New(cerrors.InvalidArgument,
			"A serverless network endpoint group needs exactly one of cloudRun, appEngine or cloudFunction.")
	}

	return nil
}

func negEndpointsOf(body map[string]any) []map[string]any {
	raw, _ := body[GCPEndpointsKey].([]any)
	out := make([]map[string]any, 0, len(raw))

	for _, r := range raw {
		if e, ok := r.(map[string]any); ok {
			out = append(out, e)
		}
	}

	return out
}

// endpointID is what makes two endpoints of a group the same one.
func endpointID(e map[string]any) string {
	port, _ := intOf(e["port"])
	return fmt.Sprintf("%v|%v|%v|%d", e["instance"], e["ipAddress"], e["fqdn"], port)
}

func (m *Mock) editEndpoints(ctx context.Context, scope, group string, in []map[string]any, attach bool) error {
	return m.editResource(ctx, collNEGs, scope, group, func(res *driver.GCPResource) error {
		typ := str(res.Body, fieldNEGType)
		if typ == negServerless || typ == negPSC {
			return cerrors.Newf(cerrors.InvalidArgument, "Network endpoint groups of type %s do not take endpoints.", typ)
		}

		have := negEndpointsOf(res.Body)

		for _, raw := range in {
			e := cloneBody(raw)
			if _, ok := e["port"]; !ok && res.Body[fieldDefaultPort] != nil && typ != negVMIP {
				e["port"] = res.Body[fieldDefaultPort]
			}

			var err error

			if have, err = editEndpoint(have, e, attach); err != nil {
				return err
			}
		}

		out := make([]any, len(have))
		for i := range have {
			out[i] = have[i]
		}

		res.Body[GCPEndpointsKey] = out

		return nil
	})
}

func editEndpoint(have []map[string]any, e map[string]any, attach bool) ([]map[string]any, error) {
	if e["instance"] == nil && e["ipAddress"] == nil && e["fqdn"] == nil {
		return nil, requiredField("networkEndpoints.ipAddress")
	}

	i := slices.IndexFunc(have, func(h map[string]any) bool { return endpointID(h) == endpointID(e) })

	switch {
	case attach && i >= 0:
		return nil, cerrors.New(cerrors.InvalidArgument, "The network endpoint already exists in the group.")
	case attach:
		return append(have, e), nil
	case i < 0:
		return nil, cerrors.New(cerrors.InvalidArgument, "The network endpoint is not in the group.")
	}

	return slices.Delete(have, i, i+1), nil
}

// AttachGCPNetworkEndpoints adds endpoints to a group, all or none.
func (m *Mock) AttachGCPNetworkEndpoints(ctx context.Context, scope, group string, endpoints []map[string]any) error {
	return m.editEndpoints(ctx, scope, group, endpoints, true)
}

// DetachGCPNetworkEndpoints removes endpoints from a group, all or none.
func (m *Mock) DetachGCPNetworkEndpoints(ctx context.Context, scope, group string, endpoints []map[string]any) error {
	return m.editEndpoints(ctx, scope, group, endpoints, false)
}

// ListGCPNetworkEndpoints returns the endpoints attached to a group.
func (m *Mock) ListGCPNetworkEndpoints(ctx context.Context, scope, group string) ([]map[string]any, error) {
	res, err := m.GetGCPResource(ctx, collNEGs, scope, group)
	if err != nil {
		return nil, err
	}

	return negEndpointsOf(res.Body), nil
}
