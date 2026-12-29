package ec2

import (
	"context"
	"encoding/xml"
	"net/http"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/ec2filter"
	"github.com/stackshy/cloudemu/v2/server/wire/awsquery"
	netdriver "github.com/stackshy/cloudemu/v2/services/networking/driver"
)

// defaultVPCEndpointType is what real EC2 assumes when CreateVpcEndpoint omits
// VpcEndpointType.
const defaultVPCEndpointType = "Gateway"

type vpcEndpointXML struct {
	VpcEndpointID       string      `xml:"vpcEndpointId"`
	VpcEndpointType     string      `xml:"vpcEndpointType"`
	VpcID               string      `xml:"vpcId"`
	ServiceName         string      `xml:"serviceName"`
	State               string      `xml:"state"`
	RouteTableIDs       []string    `xml:"routeTableIdSet>item,omitempty"`
	SubnetIDs           []string    `xml:"subnetIdSet>item,omitempty"`
	Groups              []groupItem `xml:"groupSet>item,omitempty"`
	NetworkInterfaceIDs []string    `xml:"networkInterfaceIdSet>item,omitempty"`
	CreationTime        string      `xml:"creationTimestamp,omitempty"`
	Tags                []tagItem   `xml:"tagSet>item,omitempty"`
}

func (h *Handler) routeVPCEndpoints(w http.ResponseWriter, r *http.Request, action string) bool {
	switch action {
	case "CreateVpcEndpoint":
		h.createVPCEndpoint(w, r)
	case "DeleteVpcEndpoints":
		h.deleteVPCEndpoints(w, r)
	case "DescribeVpcEndpoints":
		h.describeVPCEndpoints(w, r)
	case "ModifyVpcEndpoint":
		h.modifyVPCEndpoint(w, r)
	default:
		return false
	}

	return true
}

func (h *Handler) createVPCEndpoint(w http.ResponseWriter, r *http.Request) {
	endpointType := r.Form.Get("VpcEndpointType")
	if endpointType == "" {
		endpointType = defaultVPCEndpointType
	}

	ep, err := h.vpc.CreateVPCEndpoint(r.Context(), netdriver.VPCEndpointConfig{
		VPCID:            r.Form.Get("VpcId"),
		ServiceName:      r.Form.Get("ServiceName"),
		EndpointType:     endpointType,
		SubnetIDs:        awsquery.ListStrings(r.Form, "SubnetId"),
		SecurityGroupIDs: awsquery.ListStrings(r.Form, "SecurityGroupId"),
		RouteTableIDs:    awsquery.ListStrings(r.Form, "RouteTableId"),
		Tags:             mergeTagSpecs(awsquery.TagSpecs(r.Form), "vpc-endpoint"),
	})
	if err != nil {
		writeVPCEndpointErr(w, err)
		return
	}

	awsquery.WriteXMLResponse(w, struct {
		XMLName  xml.Name       `xml:"CreateVpcEndpointResponse"`
		Xmlns    string         `xml:"xmlns,attr"`
		Req      string         `xml:"requestId"`
		Endpoint vpcEndpointXML `xml:"vpcEndpoint"`
	}{Xmlns: awsquery.Namespace, Req: awsquery.RequestID, Endpoint: h.toVPCEndpointXML(r.Context(), ep)})
}

// deleteVPCEndpoints is idempotent: like real EC2 it always returns HTTP 200
// and reports ids it could not delete (including unknown vpce-... ids) as
// entries in the <unsuccessful> set rather than a top-level error.
func (h *Handler) deleteVPCEndpoints(w http.ResponseWriter, r *http.Request) {
	var unsuccessful []unsuccessfulItemXML

	for _, id := range awsquery.ListStrings(r.Form, "VpcEndpointId") {
		if err := h.vpc.DeleteVPCEndpoint(r.Context(), id); err != nil {
			item := unsuccessfulItemXML{ResourceID: id}
			item.Error.Code = codeInvalidVpcEndpointID
			item.Error.Message = cerrors.Message(err)
			unsuccessful = append(unsuccessful, item)
		}
	}

	awsquery.WriteXMLResponse(w, struct {
		XMLName xml.Name              `xml:"DeleteVpcEndpointsResponse"`
		Xmlns   string                `xml:"xmlns,attr"`
		Req     string                `xml:"requestId"`
		Unsucc  []unsuccessfulItemXML `xml:"unsuccessful>item,omitempty"`
	}{Xmlns: awsquery.Namespace, Req: awsquery.RequestID, Unsucc: unsuccessful})
}

func (h *Handler) describeVPCEndpoints(w http.ResponseWriter, r *http.Request) {
	items, err := h.vpc.DescribeVPCEndpoints(r.Context(), awsquery.ListStrings(r.Form, "VpcEndpointId"))
	if err != nil {
		writeVPCEndpointErr(w, err)
		return
	}

	filters := awsquery.Filters(r.Form)

	out := make([]vpcEndpointXML, 0, len(items))

	for i := range items {
		if vpcEndpointMatchesFilters(&items[i], filters) {
			out = append(out, h.toVPCEndpointXML(r.Context(), &items[i]))
		}
	}

	page, next := pageNetworkingXML(out, r, func(e vpcEndpointXML) string { return e.VpcEndpointID })

	awsquery.WriteXMLResponse(w, struct {
		XMLName xml.Name         `xml:"DescribeVpcEndpointsResponse"`
		Xmlns   string           `xml:"xmlns,attr"`
		Req     string           `xml:"requestId"`
		Set     []vpcEndpointXML `xml:"vpcEndpointSet>item"`
		Next    string           `xml:"nextToken,omitempty"`
	}{Xmlns: awsquery.Namespace, Req: awsquery.RequestID, Set: page, Next: next})
}

// modifyVPCEndpoint applies the Add*/Remove* set mutations real EC2 uses to
// change an endpoint's subnets, route tables, and security groups.
func (h *Handler) modifyVPCEndpoint(w http.ResponseWriter, r *http.Request) {
	id := r.Form.Get("VpcEndpointId")

	// A backend that applies the change as a delta does the read-modify-write
	// under its own lock, so parallel modifies of one endpoint do not race.
	if sets, ok := h.vpc.(netdriver.VPCEndpointSetModifier); ok {
		if _, err := sets.ModifyVPCEndpointSets(r.Context(), id, &netdriver.VPCEndpointSetChange{
			AddRouteTableIDs:       awsquery.ListStrings(r.Form, "AddRouteTableId"),
			RemoveRouteTableIDs:    awsquery.ListStrings(r.Form, "RemoveRouteTableId"),
			AddSubnetIDs:           awsquery.ListStrings(r.Form, "AddSubnetId"),
			RemoveSubnetIDs:        awsquery.ListStrings(r.Form, "RemoveSubnetId"),
			AddSecurityGroupIDs:    awsquery.ListStrings(r.Form, "AddSecurityGroupId"),
			RemoveSecurityGroupIDs: awsquery.ListStrings(r.Form, "RemoveSecurityGroupId"),
		}); err != nil {
			writeVPCEndpointErr(w, err)
			return
		}

		writeReturnTrue(w, "ModifyVpcEndpointResponse")

		return
	}

	current, err := h.vpc.DescribeVPCEndpoints(r.Context(), []string{id})
	if err != nil {
		writeVPCEndpointErr(w, err)
		return
	}

	cur := current[0]
	cfg := netdriver.VPCEndpointConfig{
		SubnetIDs:        applySetMutation(cur.SubnetIDs, r, "AddSubnetId", "RemoveSubnetId"),
		RouteTableIDs:    applySetMutation(cur.RouteTableIDs, r, "AddRouteTableId", "RemoveRouteTableId"),
		SecurityGroupIDs: applySetMutation(cur.SecurityGroupIDs, r, "AddSecurityGroupId", "RemoveSecurityGroupId"),
	}

	if _, err := h.vpc.ModifyVPCEndpoint(r.Context(), id, cfg); err != nil {
		writeVPCEndpointErr(w, err)
		return
	}

	writeReturnTrue(w, "ModifyVpcEndpointResponse")
}

// applySetMutation returns cur with the Add* ids appended and the Remove* ids
// dropped, matching how ModifyVpcEndpoint edits an endpoint's id sets.
func applySetMutation(cur []string, r *http.Request, addParam, removeParam string) []string {
	remove := map[string]bool{}
	for _, id := range awsquery.ListStrings(r.Form, removeParam) {
		remove[id] = true
	}

	seen := map[string]bool{}
	out := make([]string, 0, len(cur))

	for _, id := range cur {
		if remove[id] || seen[id] {
			continue
		}

		seen[id] = true

		out = append(out, id)
	}

	for _, id := range awsquery.ListStrings(r.Form, addParam) {
		if remove[id] || seen[id] {
			continue
		}

		seen[id] = true

		out = append(out, id)
	}

	return out
}

func vpcEndpointMatchesFilters(ep *netdriver.VPCEndpoint, filters []awsquery.Filter) bool {
	for _, f := range filters {
		if !vpcEndpointMatchesFilter(ep, f) {
			return false
		}
	}

	return true
}

func vpcEndpointMatchesFilter(ep *netdriver.VPCEndpoint, f awsquery.Filter) bool {
	if matched, isTag := matchStorageTagFilter(ep.Tags, f); isTag {
		return matched
	}

	switch f.Name {
	case filterVPCID:
		return ec2filter.Match(f.Values, ep.VPCID)
	case "service-name":
		return ec2filter.Match(f.Values, ep.ServiceName)
	case "vpc-endpoint-id":
		return ec2filter.Match(f.Values, ep.ID)
	case "vpc-endpoint-type":
		return ec2filter.Match(f.Values, ep.EndpointType)
	case "vpc-endpoint-state":
		return ec2filter.Match(f.Values, ep.State)
	default:
		return false
	}
}

// toVPCEndpointXML renders ep. Real EC2 types VpcEndpoint.Groups as
// SecurityGroupIdentifier, so each <groupSet><item> carries <groupId> and,
// when the group exists, its resolved <groupName>.
func (h *Handler) toVPCEndpointXML(ctx context.Context, ep *netdriver.VPCEndpoint) vpcEndpointXML {
	names := h.securityGroupNames(ctx, ep.SecurityGroupIDs)

	groups := make([]groupItem, 0, len(ep.SecurityGroupIDs))
	for _, sg := range ep.SecurityGroupIDs {
		groups = append(groups, groupItem{GroupID: sg, GroupName: names[sg]})
	}

	return vpcEndpointXML{
		VpcEndpointID:       ep.ID,
		VpcEndpointType:     nonEmpty(ep.EndpointType, defaultVPCEndpointType),
		VpcID:               ep.VPCID,
		ServiceName:         ep.ServiceName,
		State:               nonEmpty(ep.State, stateAvailable),
		RouteTableIDs:       ep.RouteTableIDs,
		SubnetIDs:           ep.SubnetIDs,
		Groups:              groups,
		NetworkInterfaceIDs: ep.NetworkInterfaceIDs,
		CreationTime:        ep.CreatedAt,
		Tags:                toTagItems(ep.Tags),
	}
}

func writeVPCEndpointErr(w http.ResponseWriter, err error) {
	// The only AlreadyExists an endpoint call raises is a second endpoint route
	// for the same service in one route table.
	if cerrors.IsAlreadyExists(err) {
		writeErr(w, cerrors.NewReason(cerrors.AlreadyExists, "RouteAlreadyExists", cerrors.Message(err)))
		return
	}

	writeErrWithNotFound(w, err, codeInvalidVpcEndpointID, "DependencyViolation")
}
