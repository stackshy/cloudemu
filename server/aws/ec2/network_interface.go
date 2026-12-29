package ec2

import (
	"context"
	"encoding/xml"
	"net/http"
	"slices"
	"strconv"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire/awsquery"
	computedriver "github.com/stackshy/cloudemu/v2/services/compute/driver"
	netdriver "github.com/stackshy/cloudemu/v2/services/networking/driver"
)

type eniAttachmentXML struct {
	AttachmentID string `xml:"attachmentId"`
	InstanceID   string `xml:"instanceId,omitempty"`
	DeviceIndex  int    `xml:"deviceIndex"`
	Status       string `xml:"status"`
}

type networkInterfaceXML struct {
	NetworkInterfaceID string            `xml:"networkInterfaceId"`
	VpcID              string            `xml:"vpcId,omitempty"`
	SubnetID           string            `xml:"subnetId,omitempty"`
	Status             string            `xml:"status"`
	Description        string            `xml:"description,omitempty"`
	PrivateIPAddress   string            `xml:"privateIpAddress,omitempty"`
	MacAddress         string            `xml:"macAddress,omitempty"`
	SourceDestCheck    bool              `xml:"sourceDestCheck"`
	Groups             []groupItem       `xml:"groupSet>item,omitempty"`
	Attachment         *eniAttachmentXML `xml:"attachment,omitempty"`
	Tags               []tagItem         `xml:"tagSet>item,omitempty"`
}

type modifyNetworkInterfaceAttributeResponseXML struct {
	XMLName   xml.Name `xml:"ModifyNetworkInterfaceAttributeResponse"`
	Xmlns     string   `xml:"xmlns,attr"`
	RequestID string   `xml:"requestId"`
	Return    bool     `xml:"return"`
}

type describeNetworkInterfacesResponseXML struct {
	XMLName             xml.Name              `xml:"DescribeNetworkInterfacesResponse"`
	Xmlns               string                `xml:"xmlns,attr"`
	RequestID           string                `xml:"requestId"`
	NetworkInterfaceSet []networkInterfaceXML `xml:"networkInterfaceSet>item"`
	NextToken           string                `xml:"nextToken,omitempty"`
}

type createNetworkInterfaceResponseXML struct {
	XMLName          xml.Name            `xml:"CreateNetworkInterfaceResponse"`
	Xmlns            string              `xml:"xmlns,attr"`
	RequestID        string              `xml:"requestId"`
	NetworkInterface networkInterfaceXML `xml:"networkInterface"`
}

type attachNetworkInterfaceResponseXML struct {
	XMLName          xml.Name `xml:"AttachNetworkInterfaceResponse"`
	Xmlns            string   `xml:"xmlns,attr"`
	RequestID        string   `xml:"requestId"`
	AttachmentID     string   `xml:"attachmentId"`
	NetworkCardIndex int      `xml:"networkCardIndex"`
}

type detachNetworkInterfaceResponseXML struct {
	XMLName   xml.Name `xml:"DetachNetworkInterfaceResponse"`
	Xmlns     string   `xml:"xmlns,attr"`
	RequestID string   `xml:"requestId"`
	Return    bool     `xml:"return"`
}

type deleteNetworkInterfaceResponseXML struct {
	XMLName   xml.Name `xml:"DeleteNetworkInterfaceResponse"`
	Xmlns     string   `xml:"xmlns,attr"`
	RequestID string   `xml:"requestId"`
	Return    bool     `xml:"return"`
}

// describeNetworkInterfaces answers by id and by filters.
func (h *Handler) describeNetworkInterfaces(w http.ResponseWriter, r *http.Request) {
	ids := awsquery.ListStrings(r.Form, "NetworkInterfaceId")

	keep, err := h.networkFilter(r, &netdriver.NetworkInterface{})
	if err != nil {
		writeENIErr(w, err)
		return
	}

	store, ok := h.networkInterfaces()
	if !ok {
		writeUnsupportedENI(w)
		return
	}

	enis, err := store.DescribeNetworkInterfaces(r.Context(), ids)
	if err != nil {
		writeENIErr(w, err)
		return
	}

	enis = slices.DeleteFunc(enis, func(e netdriver.NetworkInterface) bool { return !keep(&e) })

	var groups []string
	for i := range enis {
		groups = append(groups, enis[i].SecurityGroups...)
	}

	slices.Sort(groups)
	names := h.securityGroupNames(r.Context(), slices.Compact(groups))

	out := make([]networkInterfaceXML, 0, len(enis))
	for i := range enis {
		out = append(out, toNetworkInterfaceXML(&enis[i], names))
	}

	page, next := pageNetworkingXML(out, r, func(e networkInterfaceXML) string { return e.NetworkInterfaceID })

	awsquery.WriteXMLResponse(w, describeNetworkInterfacesResponseXML{
		Xmlns:               awsquery.Namespace,
		RequestID:           awsquery.RequestID,
		NetworkInterfaceSet: page,
		NextToken:           next,
	})
}

func (h *Handler) createNetworkInterface(w http.ResponseWriter, r *http.Request) {
	creator, ok := h.vpc.(netdriver.NetworkInterfaceCreator)
	if !ok {
		writeUnsupportedENI(w)
		return
	}

	eni, err := creator.CreateNetworkInterface(r.Context(), r.Form.Get("SubnetId"), r.Form.Get("Description"),
		awsquery.ListStrings(r.Form, "SecurityGroupId"),
		mergeTagSpecs(awsquery.TagSpecs(r.Form), "network-interface"))
	if err != nil {
		writeENIErr(w, err)
		return
	}

	awsquery.WriteXMLResponse(w, createNetworkInterfaceResponseXML{
		Xmlns:            awsquery.Namespace,
		RequestID:        awsquery.RequestID,
		NetworkInterface: toNetworkInterfaceXML(eni, h.securityGroupNames(r.Context(), eni.SecurityGroups)),
	})
}

// attachNetworkInterface attaches an existing ENI to an instance
// (ec2:AttachNetworkInterface). The instance's existence is verified against
// the compute driver here, because the networking provider does not model
// instances. An unknown instance answers InvalidInstanceID.NotFound.
func (h *Handler) attachNetworkInterface(w http.ResponseWriter, r *http.Request) {
	attacher, ok := h.vpc.(netdriver.NetworkInterfaceAttacher)
	if !ok {
		writeUnsupportedENI(w)
		return
	}

	instanceID := r.Form.Get("InstanceId")
	if err := h.checkInstanceExists(r.Context(), instanceID); err != nil {
		writeErr(w, err)
		return
	}

	deviceIndex, _ := strconv.Atoi(r.Form.Get("DeviceIndex"))

	attachmentID, err := attacher.AttachNetworkInterface(r.Context(),
		r.Form.Get("NetworkInterfaceId"), instanceID, deviceIndex)
	if err != nil {
		writeENIAttachErr(w, err)
		return
	}

	awsquery.WriteXMLResponse(w, attachNetworkInterfaceResponseXML{
		Xmlns:        awsquery.Namespace,
		RequestID:    awsquery.RequestID,
		AttachmentID: attachmentID,
	})
}

// checkInstanceExists refuses an unknown instance. Without a provider that
// models instances every id is taken.
func (h *Handler) checkInstanceExists(ctx context.Context, instanceID string) error {
	c, ok := h.compute.(computedriver.InstanceChecker)
	if !ok {
		return nil
	}

	return c.CheckInstanceExists(ctx, instanceID)
}

// writeENIAttachErr maps an already-attached interface to InvalidNetworkInterface.InUse
// (real EC2's code), falling back to the shared ENI error mapping otherwise.
// Matched on the driver's clean message text: "is already attached to
// instance" appears only in this case.
func writeENIAttachErr(w http.ResponseWriter, err error) {
	if cerrors.IsFailedPrecondition(err) && strings.Contains(err.Error(), "is already attached to instance") {
		writeErr(w, cerrors.NewReason(cerrors.FailedPrecondition, "InvalidNetworkInterface.InUse", cerrors.Message(err)))
		return
	}

	writeENIErr(w, err)
}

func (h *Handler) detachNetworkInterface(w http.ResponseWriter, r *http.Request) {
	force := r.Form.Get("Force") == formTrue

	store, ok := h.networkInterfaces()
	if !ok {
		writeUnsupportedENI(w)
		return
	}

	if err := store.DetachNetworkInterface(r.Context(), r.Form.Get("AttachmentId"), force); err != nil {
		writeENIErr(w, err)
		return
	}

	awsquery.WriteXMLResponse(w, detachNetworkInterfaceResponseXML{
		Xmlns:     awsquery.Namespace,
		RequestID: awsquery.RequestID,
		Return:    true,
	})
}

func (h *Handler) deleteNetworkInterface(w http.ResponseWriter, r *http.Request) {
	store, ok := h.networkInterfaces()
	if !ok {
		writeUnsupportedENI(w)
		return
	}

	if err := store.DeleteNetworkInterface(r.Context(), r.Form.Get("NetworkInterfaceId")); err != nil {
		writeENIDeleteErr(w, err)
		return
	}

	awsquery.WriteXMLResponse(w, deleteNetworkInterfaceResponseXML{
		Xmlns:     awsquery.Namespace,
		RequestID: awsquery.RequestID,
		Return:    true,
	})
}

// modifyNetworkInterfaceAttribute changes an ENI's SourceDestCheck, Description,
// or security groups (ec2:ModifyNetworkInterfaceAttribute). Disabling
// SourceDestCheck is the required step for a NAT-instance / firewall / router VM.
func (h *Handler) modifyNetworkInterfaceAttribute(w http.ResponseWriter, r *http.Request) {
	modifier, ok := h.vpc.(netdriver.NetworkInterfaceModifier)
	if !ok {
		writeUnsupportedENI(w)
		return
	}

	var update netdriver.NetworkInterfaceAttributeUpdate

	if v := r.Form.Get("SourceDestCheck.Value"); v != "" {
		b := v == formTrue
		update.SourceDestCheck = &b
	}

	if _, present := r.Form["Description.Value"]; present {
		d := r.Form.Get("Description.Value")
		update.Description = &d
	}

	if groups := awsquery.ListStrings(r.Form, "SecurityGroupId"); len(groups) > 0 {
		update.Groups = groups
	}

	if err := modifier.ModifyNetworkInterfaceAttribute(r.Context(), r.Form.Get("NetworkInterfaceId"), update); err != nil {
		writeENIErr(w, err)
		return
	}

	awsquery.WriteXMLResponse(w, modifyNetworkInterfaceAttributeResponseXML{
		Xmlns:     awsquery.Namespace,
		RequestID: awsquery.RequestID,
		Return:    true,
	})
}

// writeENIDeleteErr maps a delete-while-attached interface to
// InvalidNetworkInterface.InUse (real EC2's code), falling back to the shared ENI
// error mapping otherwise. Matched on the driver's clean message text:
// "is currently in use and cannot be deleted" appears only in this case.
func writeENIDeleteErr(w http.ResponseWriter, err error) {
	if cerrors.IsFailedPrecondition(err) && strings.Contains(err.Error(), "is currently in use and cannot be deleted") {
		writeErr(w, cerrors.NewReason(cerrors.FailedPrecondition, "InvalidNetworkInterface.InUse", cerrors.Message(err)))
		return
	}

	writeENIErr(w, err)
}

// toNetworkInterfaceXML renders e. groupNames maps the ids of its security
// groups to their names.
func toNetworkInterfaceXML(e *netdriver.NetworkInterface, groupNames map[string]string) networkInterfaceXML {
	x := networkInterfaceXML{
		NetworkInterfaceID: e.ID,
		VpcID:              e.VPCID,
		SubnetID:           e.SubnetID,
		Status:             nonEmpty(e.Status, "available"),
		Description:        e.Description,
		PrivateIPAddress:   e.PrivateIP,
		MacAddress:         e.MacAddress,
		SourceDestCheck:    e.SourceDestCheck,
		Tags:               toTagItems(e.Tags),
	}

	if e.AttachmentID != "" {
		x.Attachment = &eniAttachmentXML{
			AttachmentID: e.AttachmentID,
			InstanceID:   e.InstanceID,
			DeviceIndex:  e.DeviceIndex,
			Status:       stateAttached,
		}
	}

	for _, id := range e.SecurityGroups {
		x.Groups = append(x.Groups, groupItem{GroupID: id, GroupName: groupNames[id]})
	}

	return x
}

func writeENIErr(w http.ResponseWriter, err error) {
	writeErrWithNotFound(w, err, codeInvalidNetworkInterfaceID, "DependencyViolation")
}

// networkInterfaces reports whether the configured driver models interfaces.
// They are an optional capability, so a driver for a cloud that does not model
// them answers InvalidAction rather than being forced to carry an empty
// implementation.
func (h *Handler) networkInterfaces() (netdriver.NetworkInterfaces, bool) {
	enis, ok := h.vpc.(netdriver.NetworkInterfaces)

	return enis, ok
}

func writeUnsupportedENI(w http.ResponseWriter) {
	writeErr(w, cerrors.New(cerrors.Unimplemented, "this driver does not model network interfaces"))
}
