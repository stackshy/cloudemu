package rds

import (
	"context"
	"encoding/xml"
	"net/http"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire/awsquery"
	rdsdriver "github.com/stackshy/cloudemu/v2/services/relationaldb/driver"
)

type subnetIdentifierXML struct {
	SubnetIdentifier string `xml:"SubnetIdentifier"`
	SubnetStatus     string `xml:"SubnetStatus"`
}

type dbSubnetGroupXML struct {
	DBSubnetGroupName        string                `xml:"DBSubnetGroupName"`
	DBSubnetGroupDescription string                `xml:"DBSubnetGroupDescription,omitempty"`
	VpcID                    string                `xml:"VpcId,omitempty"`
	SubnetGroupStatus        string                `xml:"SubnetGroupStatus"`
	DBSubnetGroupArn         string                `xml:"DBSubnetGroupArn,omitempty"`
	Subnets                  []subnetIdentifierXML `xml:"Subnets>Subnet,omitempty"`
}

type dbSubnetGroupResult struct {
	DBSubnetGroup dbSubnetGroupXML `xml:"DBSubnetGroup"`
}

type createDBSubnetGroupResponse struct {
	XMLName  xml.Name            `xml:"CreateDBSubnetGroupResponse"`
	Xmlns    string              `xml:"xmlns,attr"`
	Result   dbSubnetGroupResult `xml:"CreateDBSubnetGroupResult"`
	Metadata responseMetadata    `xml:"ResponseMetadata"`
}

type modifyDBSubnetGroupResponse struct {
	XMLName  xml.Name            `xml:"ModifyDBSubnetGroupResponse"`
	Xmlns    string              `xml:"xmlns,attr"`
	Result   dbSubnetGroupResult `xml:"ModifyDBSubnetGroupResult"`
	Metadata responseMetadata    `xml:"ResponseMetadata"`
}

type describeDBSubnetGroupsResponse struct {
	XMLName  xml.Name         `xml:"DescribeDBSubnetGroupsResponse"`
	Xmlns    string           `xml:"xmlns,attr"`
	Result   subnetGroupsList `xml:"DescribeDBSubnetGroupsResult"`
	Metadata responseMetadata `xml:"ResponseMetadata"`
}

type subnetGroupsList struct {
	Marker         string             `xml:"Marker,omitempty"`
	DBSubnetGroups []dbSubnetGroupXML `xml:"DBSubnetGroups>DBSubnetGroup"`
}

type deleteDBSubnetGroupResponse struct {
	XMLName  xml.Name         `xml:"DeleteDBSubnetGroupResponse"`
	Xmlns    string           `xml:"xmlns,attr"`
	Metadata responseMetadata `xml:"ResponseMetadata"`
}

// subnetGroups reports whether the configured driver models subnet groups.
// They are an AWS-only resource, so a driver for another cloud legitimately
// does not, and the honest answer there is InvalidAction rather than a
// fabricated empty group.
func (h *Handler) subnetGroups() (rdsdriver.SubnetGroups, bool) {
	sg, ok := h.db.(rdsdriver.SubnetGroups)

	return sg, ok
}

func (h *Handler) createDBSubnetGroup(w http.ResponseWriter, r *http.Request) {
	store, ok := h.subnetGroups()
	if !ok {
		writeUnsupported(w, "DB subnet groups")
		return
	}

	sg, err := store.CreateDBSubnetGroup(r.Context(), rdsdriver.SubnetGroupConfig{
		Name:        r.Form.Get("DBSubnetGroupName"),
		Description: r.Form.Get("DBSubnetGroupDescription"),
		SubnetIDs:   awsquery.ListStrings(r.Form, "SubnetIds.SubnetIdentifier"),
		Tags:        parseRDSTags(r.Form),
	})
	if err != nil {
		writeErr(w, err)
		return
	}

	awsquery.WriteXMLResponse(w, createDBSubnetGroupResponse{
		Xmlns:    Namespace,
		Result:   dbSubnetGroupResult{DBSubnetGroup: toSubnetGroupXML(sg)},
		Metadata: responseMetadata{RequestID: awsquery.RequestID},
	})
}

//nolint:dupl // structurally mirrors the other describe-list wire handlers by design.
func (h *Handler) describeDBSubnetGroups(w http.ResponseWriter, r *http.Request) {
	store, ok := h.subnetGroups()
	if !ok {
		writeUnsupported(w, "DB subnet groups")
		return
	}

	var names []string
	if n := r.Form.Get("DBSubnetGroupName"); n != "" {
		names = []string{n}
	}

	groups, err := store.DescribeDBSubnetGroups(r.Context(), names)
	if err != nil {
		writeErr(w, err)
		return
	}

	page, ok := paginateRDS(w, r, groups, func(g *rdsdriver.SubnetGroup) string { return g.Name })
	if !ok {
		return
	}

	out := make([]dbSubnetGroupXML, 0, len(page.Items))
	for i := range page.Items {
		out = append(out, toSubnetGroupXML(&page.Items[i]))
	}

	awsquery.WriteXMLResponse(w, describeDBSubnetGroupsResponse{
		Xmlns:    Namespace,
		Result:   subnetGroupsList{Marker: page.NextPageToken, DBSubnetGroups: out},
		Metadata: responseMetadata{RequestID: awsquery.RequestID},
	})
}

func (h *Handler) modifyDBSubnetGroup(w http.ResponseWriter, r *http.Request) {
	store, ok := h.subnetGroups()
	if !ok {
		writeUnsupported(w, "DB subnet groups")
		return
	}

	sg, err := store.ModifyDBSubnetGroup(r.Context(),
		r.Form.Get("DBSubnetGroupName"),
		awsquery.ListStrings(r.Form, "SubnetIds.SubnetIdentifier"),
		r.Form.Get("DBSubnetGroupDescription"))
	if err != nil {
		writeErr(w, err)
		return
	}

	awsquery.WriteXMLResponse(w, modifyDBSubnetGroupResponse{
		Xmlns:    Namespace,
		Result:   dbSubnetGroupResult{DBSubnetGroup: toSubnetGroupXML(sg)},
		Metadata: responseMetadata{RequestID: awsquery.RequestID},
	})
}

func (h *Handler) deleteDBSubnetGroup(w http.ResponseWriter, r *http.Request) {
	store, ok := h.subnetGroups()
	if !ok {
		writeUnsupported(w, "DB subnet groups")
		return
	}

	if err := store.DeleteDBSubnetGroup(r.Context(), r.Form.Get("DBSubnetGroupName")); err != nil {
		writeErr(w, err)
		return
	}

	awsquery.WriteXMLResponse(w, deleteDBSubnetGroupResponse{
		Xmlns:    Namespace,
		Metadata: responseMetadata{RequestID: awsquery.RequestID},
	})
}

// resolveInstanceSubnetGroupXML resolves the DB subnet group an instance is
// placed in to the full nested <DBSubnetGroup> wire shape RDS embeds on a
// DBInstance. It returns nil when the instance has no subnet group, the driver
// does not model subnet groups, or the named group no longer exists.
func (h *Handler) resolveInstanceSubnetGroupXML(ctx context.Context, inst *rdsdriver.Instance) *dbSubnetGroupXML {
	if inst.SubnetGroupName == "" {
		return nil
	}

	store, ok := h.subnetGroups()
	if !ok {
		return nil
	}

	groups, err := store.DescribeDBSubnetGroups(ctx, []string{inst.SubnetGroupName})
	if err != nil || len(groups) == 0 {
		return nil
	}

	x := toSubnetGroupXML(&groups[0])

	return &x
}

func toSubnetGroupXML(sg *rdsdriver.SubnetGroup) dbSubnetGroupXML {
	x := dbSubnetGroupXML{
		DBSubnetGroupName:        sg.Name,
		DBSubnetGroupDescription: sg.Description,
		VpcID:                    sg.VPCID,
		SubnetGroupStatus:        sg.Status,
		DBSubnetGroupArn:         sg.ARN,
	}

	for _, id := range sg.SubnetIDs {
		x.Subnets = append(x.Subnets, subnetIdentifierXML{
			SubnetIdentifier: id,
			SubnetStatus:     "Active",
		})
	}

	return x
}

// writeUnsupported reports a capability this driver does not implement.
//
// The code is InvalidAction because that is what the service answers for an
// operation it does not serve, and because a caller matching on the code sees
// this, not the message. Routing it through the generic error mapping would
// have produced InvalidParameterValue while the message claimed otherwise.
func writeUnsupported(w http.ResponseWriter, what string) {
	writeErr(w, cerrors.New(cerrors.Unimplemented, "this driver does not model "+what))
}
