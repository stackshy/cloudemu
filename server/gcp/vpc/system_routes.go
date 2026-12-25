package vpc

import (
	"context"
	"encoding/json"
	"fmt"
	"hash/fnv"
	"net/http"

	"github.com/stackshy/cloudemu/v2/server/wire/gcprest"
	netdriver "github.com/stackshy/cloudemu/v2/services/networking/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

const (
	netNoDefaultRouteTag = "cloudemu:gcpNetNoDefaultRoute"

	systemRoutePrefix      = "default-route-"
	defaultInternetGateway = "default-internet-gateway"
	defaultInternetRange   = "0.0.0.0/0"
	defaultRoutePriority   = 1000
	subnetRoutePriority    = 0
)

// systemRoute is a route GCP creates itself: the default internet route of a
// network and one local route per subnetwork range. They are derived from the
// networks and subnetworks, so they appear and vanish with them and need no
// storage of their own.
type systemRoute struct {
	name  string
	body  json.RawMessage
	vpcID string
	inet  bool
}

// systemRouteName is the real default-route-<hash> naming, hashed from the
// route's identity so it is stable across reads.
func systemRouteName(key string) string {
	h := fnv.New64a()
	_, _ = h.Write([]byte(key))

	return fmt.Sprintf("%s%016x", systemRoutePrefix, h.Sum64())
}

// systemRoutes derives the project's system routes for the caller's project.
//
//nolint:gocritic // rp is a request-scoped value
func (h *Handler) systemRoutes(ctx context.Context, rp gcprest.ResourcePath, host string) []systemRoute {
	vpcs, err := h.net.DescribeVPCs(ctx, nil)
	if err != nil {
		return nil
	}

	nets := make(map[string]*netdriver.VPCInfo, len(vpcs))

	var out []systemRoute

	for i := range vpcs {
		v := &vpcs[i]
		if v.Tags[legacyNetTag] == trueValue {
			continue
		}

		nets[v.ID] = v

		if v.Tags[netNoDefaultRouteTag] != trueValue {
			out = append(out, internetRoute(v, rp, host))
		}
	}

	subnets, err := h.net.DescribeSubnets(ctx, nil)
	if err != nil {
		return out
	}

	for i := range subnets {
		if v := nets[subnets[i].VPCID]; v != nil {
			out = append(out, subnetRoutes(&subnets[i], v, rp, host)...)
		}
	}

	return out
}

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

//nolint:gocritic // rp is a request-scoped value
func internetRoute(v *netdriver.VPCInfo, rp gcprest.ResourcePath, host string) systemRoute {
	netName := tagOr(v.Tags, netNameTag, v.ID)
	name := systemRouteName(rp.Project + "/" + netName + "/internet")

	doc := newSystemRouteDoc(name, createdStamp(v.CreatedAt, v.Tags), netName, rp, host)
	doc.Description = "Default route to the Internet."
	doc.DestRange = defaultInternetRange
	doc.Priority = defaultRoutePriority
	doc.NextHopGateway = gcprest.SelfLink(host, rp.Project, gcprest.ScopeGlobal, "", "gateways", defaultInternetGateway)
	doc.RouteType = "STATIC"

	return systemRoute{name: name, vpcID: v.ID, inet: true, body: mustJSON(doc)}
}

// subnetRoutes returns the local routes of a subnetwork: its primary range and
// each secondary range.
//
//nolint:gocritic // rp is a request-scoped value
func subnetRoutes(s *netdriver.SubnetInfo, v *netdriver.VPCInfo, rp gcprest.ResourcePath, host string) []systemRoute {
	netName := tagOr(v.Tags, netNameTag, v.ID)
	subName := tagOr(s.Tags, subnetNameTag, s.ID)
	ranges := []string{s.CIDRBlock}

	var secondary []secondaryRange

	if raw := s.Tags[subnetSecondaryTag]; raw != "" && json.Unmarshal([]byte(raw), &secondary) == nil {
		for _, r := range secondary {
			ranges = append(ranges, r.IPCIDRRange)
		}
	}

	out := make([]systemRoute, 0, len(ranges))

	for _, cidr := range ranges {
		name := systemRouteName(rp.Project + "/" + s.AvailabilityZone + "/" + subName + "/" + cidr)

		doc := newSystemRouteDoc(name, createdStamp(s.CreatedAt, s.Tags), netName, rp, host)
		doc.Description = "Default local route to the subnetwork " + cidr + "."
		doc.DestRange = cidr
		doc.Priority = subnetRoutePriority
		doc.NextHopNetwork = doc.Network
		doc.RouteType = "SUBNET"

		out = append(out, systemRoute{name: name, vpcID: v.ID, body: mustJSON(doc)})
	}

	return out
}

func mustJSON(v any) json.RawMessage {
	b, _ := json.Marshal(v)

	return b
}

// findSystemRoute returns the named system route, if any.
//
//nolint:gocritic // rp is a request-scoped value
func (h *Handler) findSystemRoute(ctx context.Context, rp gcprest.ResourcePath, host string) (systemRoute, bool) {
	if len(rp.ResourceName) < len(systemRoutePrefix) || rp.ResourceName[:len(systemRoutePrefix)] != systemRoutePrefix {
		return systemRoute{}, false
	}

	for _, sr := range h.systemRoutes(ctx, rp, host) {
		if sr.name == rp.ResourceName {
			return sr, true
		}
	}

	return systemRoute{}, false
}

// deleteSystemRoute handles routes.delete on a system route. The default
// internet route can be deleted (Terraform's delete_default_routes_on_create
// does); the per-subnetwork local routes cannot.
//
//nolint:gocritic // rp is a request-scoped value
func (h *Handler) deleteSystemRoute(w http.ResponseWriter, r *http.Request, rp gcprest.ResourcePath, sr systemRoute) {
	if !sr.inet {
		gcprest.WriteError(w, http.StatusBadRequest, "invalid",
			"Invalid value for field 'route': '"+sr.name+"'. The local route cannot be deleted.")

		return
	}

	if err := h.net.UpdateVPCTags(r.Context(), sr.vpcID, map[string]string{netNoDefaultRouteTag: trueValue}); err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	gcprest.WriteJSON(w, http.StatusOK, h.ops.RecordDone(hostOf(r), rp.Project,
		gcprest.ScopeGlobal, "", resourceRoutes, rp.ResourceName, "delete"))
}

// allRoutes merges the stored routes with the derived system routes.
//
//nolint:gocritic // rp is a request-scoped value
func (h *Handler) allRoutes(ctx context.Context, rp gcprest.ResourcePath, host string) []json.RawMessage {
	out := h.routes.list(rp.Project, gcprest.ScopeGlobal)

	for _, sr := range h.systemRoutes(scope.WithProject(ctx, rp.Project), rp, host) {
		out = append(out, sr.body)
	}

	return out
}
