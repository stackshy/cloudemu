package ec2

import (
	"encoding/xml"
	"net/http"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/idgen"
	"github.com/stackshy/cloudemu/v2/server/wire/awsquery"
	netdriver "github.com/stackshy/cloudemu/v2/services/networking/driver"
)

type subnetXML struct {
	SubnetID            string    `xml:"subnetId"`
	State               string    `xml:"state"`
	VpcID               string    `xml:"vpcId"`
	CidrBlock           string    `xml:"cidrBlock"`
	AvailableIPCount    int       `xml:"availableIpAddressCount"`
	AvailabilityZone    string    `xml:"availabilityZone"`
	AvailabilityZoneID  string    `xml:"availabilityZoneId,omitempty"`
	DefaultForAz        bool      `xml:"defaultForAz"`
	MapPublicIPOnLaunch bool      `xml:"mapPublicIpOnLaunch"`
	SubnetArn           string    `xml:"subnetArn,omitempty"`
	OwnerID             string    `xml:"ownerId"`
	Tags                []tagItem `xml:"tagSet>item,omitempty"`
}

type createSubnetResponseXML struct {
	XMLName   xml.Name  `xml:"CreateSubnetResponse"`
	Xmlns     string    `xml:"xmlns,attr"`
	RequestID string    `xml:"requestId"`
	Subnet    subnetXML `xml:"subnet"`
}

type describeSubnetsResponseXML struct {
	XMLName   xml.Name    `xml:"DescribeSubnetsResponse"`
	Xmlns     string      `xml:"xmlns,attr"`
	RequestID string      `xml:"requestId"`
	SubnetSet []subnetXML `xml:"subnetSet>item"`
	NextToken string      `xml:"nextToken,omitempty"`
}

type deleteSubnetResponseXML struct {
	XMLName   xml.Name `xml:"DeleteSubnetResponse"`
	Xmlns     string   `xml:"xmlns,attr"`
	RequestID string   `xml:"requestId"`
	Return    bool     `xml:"return"`
}

type modifySubnetAttributeResponseXML struct {
	XMLName   xml.Name `xml:"ModifySubnetAttributeResponse"`
	Xmlns     string   `xml:"xmlns,attr"`
	RequestID string   `xml:"requestId"`
	Return    bool     `xml:"return"`
}

func (h *Handler) createSubnet(w http.ResponseWriter, r *http.Request) {
	cfg := netdriver.SubnetConfig{
		VPCID:            r.Form.Get("VpcId"),
		CIDRBlock:        r.Form.Get("CidrBlock"),
		AvailabilityZone: r.Form.Get("AvailabilityZone"),
		Tags:             mergeTagSpecs(awsquery.TagSpecs(r.Form), "subnet"),
	}

	info, err := h.vpc.CreateSubnet(r.Context(), cfg)
	if err != nil {
		writeCreateSubnetErr(w, err)
		return
	}

	awsquery.WriteXMLResponse(w, createSubnetResponseXML{
		Xmlns:     awsquery.Namespace,
		RequestID: awsquery.RequestID,
		Subnet:    h.toSubnetXML(info, regionFromRequest(r)),
	})
}

func (h *Handler) deleteSubnet(w http.ResponseWriter, r *http.Request) {
	if err := h.vpc.DeleteSubnet(r.Context(), r.Form.Get("SubnetId")); err != nil {
		writeSubnetErr(w, err)
		return
	}

	awsquery.WriteXMLResponse(w, deleteSubnetResponseXML{
		Xmlns:     awsquery.Namespace,
		RequestID: awsquery.RequestID,
		Return:    true,
	})
}

func (h *Handler) describeSubnets(w http.ResponseWriter, r *http.Request) {
	ids := awsquery.ListStrings(r.Form, "SubnetId")

	subnets, err := h.vpc.DescribeSubnets(r.Context(), ids)
	if err != nil {
		writeSubnetErr(w, err)
		return
	}

	keep, err := h.networkFilter(r, &netdriver.SubnetInfo{})
	if err != nil {
		writeSubnetErr(w, err)
		return
	}

	region := regionFromRequest(r)
	toXML := func(s *netdriver.SubnetInfo) subnetXML { return h.toSubnetXML(s, region) }

	page, next := pageNetworkingXML(
		filterXML(subnets, keep, toXML), r,
		func(s subnetXML) string { return s.SubnetID })

	awsquery.WriteXMLResponse(w, describeSubnetsResponseXML{
		Xmlns:     awsquery.Namespace,
		RequestID: awsquery.RequestID,
		SubnetSet: page,
		NextToken: next,
	})
}

// modifySubnetAttribute flips a subnet launch attribute. MapPublicIpOnLaunch is
// the only way to make a subnet hand out public IPv4 addresses, so IaC tools
// building a public subnet depend on it.
func (h *Handler) modifySubnetAttribute(w http.ResponseWriter, r *http.Request) {
	attrs, ok := h.vpc.(netdriver.SubnetAttributes)
	if !ok {
		writeErr(w, cerrors.New(cerrors.Unimplemented, "this driver does not model subnet attributes"))

		return
	}

	err := attrs.ModifySubnetAttribute(r.Context(), r.Form.Get("SubnetId"),
		netdriver.SubnetAttributeUpdate{
			MapPublicIPOnLaunch: boolAttributeValue(r, "MapPublicIpOnLaunch"),
		})
	if err != nil {
		writeSubnetErr(w, err)
		return
	}

	awsquery.WriteXMLResponse(w, modifySubnetAttributeResponseXML{
		Xmlns:     awsquery.Namespace,
		RequestID: awsquery.RequestID,
		Return:    true,
	})
}

func (h *Handler) toSubnetXML(s *netdriver.SubnetInfo, region string) subnetXML {
	x := subnetXML{
		SubnetID:            s.ID,
		State:               s.State,
		VpcID:               s.VPCID,
		CidrBlock:           s.CIDRBlock,
		AvailableIPCount:    s.AvailableIPAddressCount,
		AvailabilityZone:    s.AvailabilityZone,
		AvailabilityZoneID:  idgen.AWSZoneID(s.AvailabilityZone),
		DefaultForAz:        s.IsDefault,
		MapPublicIPOnLaunch: s.MapPublicIPOnLaunch,
		OwnerID:             h.accountID,
		Tags:                toTagItems(s.Tags),
	}

	if s.ID != "" {
		x.SubnetArn = idgen.AWSARN("ec2", region, h.accountID, "subnet/"+s.ID)
	}

	return x
}

func writeSubnetErr(w http.ResponseWriter, err error) {
	writeErrWithNotFound(w, err, codeSubnetNotFound, "DependencyViolation")
}

// writeCreateSubnetErr adds the CreateSubnet-only codes: InvalidSubnet.Conflict
// for an overlapping CIDR (surfaced as AlreadyExists by the driver) and
// InvalidSubnet.Range for a CIDR outside the VPC block, falling back to the
// shared subnet error mapping otherwise.
func writeCreateSubnetErr(w http.ResponseWriter, err error) {
	// A CreateSubnet naming a VpcId that doesn't exist is a missing-VPC error,
	// not a missing-subnet one (the subnet isn't created yet).
	if writeInvalidVPCIfMissing(w, err) {
		return
	}

	if cerrors.IsAlreadyExists(err) {
		writeErr(w, cerrors.NewReason(cerrors.FailedPrecondition, "InvalidSubnet.Conflict",
			stripCodePrefix(cerrors.Message(err), "InvalidSubnet.Conflict: ")))
		return
	}

	// A subnet CIDR outside the VPC's CIDR block is InvalidSubnet.Range, not the
	// generic InvalidParameterValue the shared mapper would emit.
	if cerrors.IsInvalidArgument(err) && strings.Contains(err.Error(), "InvalidSubnet.Range:") {
		writeErr(w, cerrors.NewReason(cerrors.InvalidArgument, "InvalidSubnet.Range",
			stripCodePrefix(cerrors.Message(err), "InvalidSubnet.Range: ")))
		return
	}

	writeSubnetErr(w, err)
}
