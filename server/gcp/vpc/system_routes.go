package vpc

import (
	"context"
	"encoding/json"
	"net/http"

	"github.com/stackshy/cloudemu/v2/server/wire/gcprest"
	netdriver "github.com/stackshy/cloudemu/v2/services/networking/driver"
)

const (
	defaultInternetGateway = "default-internet-gateway"
	defaultRoutePriority   = 1000
	subnetRoutePriority    = 0
)

// systemRouteDoc is the wire body of a system route.
type systemRouteDoc struct {
	Kind              string `json:"kind"`
	ID                string `json:"id"`
	CreationTimestamp string `json:"creationTimestamp,omitempty"`
	Name              string `json:"name"`
	Description       string `json:"description"`
	Network           string `json:"network"`
	DestRange         string `json:"destRange"`
	Priority          int    `json:"priority"`
	NextHopGateway    string `json:"nextHopGateway,omitempty"`
	NextHopNetwork    string `json:"nextHopNetwork,omitempty"`
	SelfLink          string `json:"selfLink"`
	RouteType         string `json:"routeType"`
}

// newSystemRouteDoc fills the fields every system route shares.
//
//nolint:gocritic // rp is a request-scoped value
func newSystemRouteDoc(name, created, netName string, rp gcprest.ResourcePath, host string) systemRouteDoc {
	return systemRouteDoc{
		Kind:              routeKind,
		ID:                numericID(rp.Project + "/routes/" + name),
		CreationTimestamp: created,
		Name:              name,
		Network:           gcprest.SelfLink(host, rp.Project, gcprest.ScopeGlobal, "", resourceNetworks, netName),
		SelfLink:          gcprest.SelfLink(host, rp.Project, gcprest.ScopeGlobal, "", resourceRoutes, name),
	}
}

// systemRouteBody renders a route Google Cloud made.
//
//nolint:gocritic // rp is a request-scoped value
func systemRouteBody(sr *netdriver.GCPSystemRoute, rp gcprest.ResourcePath, host string) json.RawMessage {
	doc := newSystemRouteDoc(sr.Name, createdStamp(sr.CreatedAt), sr.Network, rp, host)
	doc.DestRange = sr.DestRange

	if sr.Internet {
		doc.Description = "Default route to the Internet."
		doc.Priority = defaultRoutePriority
		doc.NextHopGateway = gcprest.SelfLink(host, rp.Project, gcprest.ScopeGlobal, "", "gateways", defaultInternetGateway)
		doc.RouteType = "STATIC"
	} else {
		doc.Description = "Default local route to the subnetwork " + sr.DestRange + "."
		doc.Priority = subnetRoutePriority
		doc.NextHopNetwork = doc.Network
		doc.RouteType = "SUBNET"
	}

	return mustJSON(doc)
}

func mustJSON(v any) json.RawMessage {
	b, _ := json.Marshal(v)

	return b
}

// findSystemRoute returns the body of the named system route, if any.
//
//nolint:gocritic // rp is a request-scoped value
func (h *Handler) findSystemRoute(ctx context.Context, rp gcprest.ResourcePath, host string) (json.RawMessage, bool) {
	routes, err := h.gce.SystemRoutesGCP(ctx, rp.Project)
	if err != nil {
		return nil, false
	}

	for i := range routes {
		if routes[i].Name == rp.ResourceName {
			return systemRouteBody(&routes[i], rp, host), true
		}
	}

	return nil, false
}

// deleteSystemRoute handles routes.delete on a system route.
//
//nolint:gocritic // rp is a request-scoped value
func (h *Handler) deleteSystemRoute(w http.ResponseWriter, r *http.Request, rp gcprest.ResourcePath) {
	if err := h.gce.DeleteSystemRouteGCP(r.Context(), rp.Project, rp.ResourceName); err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	gcprest.WriteComputeOperation(w, r, hostOf(r))
}

// allRoutes merges the stored routes with the system routes.
//
//nolint:gocritic // rp is a request-scoped value
func (h *Handler) allRoutes(ctx context.Context, rp gcprest.ResourcePath, host string) ([]json.RawMessage, error) {
	out, err := h.routes.list(ctx, rp.Project, gcprest.ScopeGlobal)
	if err != nil {
		return nil, err
	}

	system, err := h.gce.SystemRoutesGCP(ctx, rp.Project)
	if err != nil {
		return nil, err
	}

	for i := range system {
		out = append(out, systemRouteBody(&system[i], rp, host))
	}

	return out, nil
}
