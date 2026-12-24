package redshift

import (
	"context"
	"encoding/xml"
	"net/http"
	"net/url"

	redshiftprovider "github.com/stackshy/cloudemu/v2/providers/aws/redshift"
	"github.com/stackshy/cloudemu/v2/server/wire/awsquery"
)

// securityGroupManager is the AWS-only cluster security group surface.
type securityGroupManager interface {
	CreateClusterSecurityGroup(
		ctx context.Context, name, description string, tags map[string]string,
	) (*redshiftprovider.ClusterSecurityGroup, error)
	DescribeClusterSecurityGroups(ctx context.Context, name string) ([]redshiftprovider.ClusterSecurityGroup, error)
	DeleteClusterSecurityGroup(ctx context.Context, name string) error
	AuthorizeClusterSecurityGroupIngress(
		ctx context.Context, name string, rule redshiftprovider.IngressRule,
	) (*redshiftprovider.ClusterSecurityGroup, error)
	RevokeClusterSecurityGroupIngress(
		ctx context.Context, name string, rule redshiftprovider.IngressRule,
	) (*redshiftprovider.ClusterSecurityGroup, error)
}

type ipRangeXML struct {
	CIDRIP string `xml:"CIDRIP"`
	Status string `xml:"Status"`
}

type ec2SecurityGroupXML struct {
	Name    string `xml:"EC2SecurityGroupName"`
	OwnerID string `xml:"EC2SecurityGroupOwnerId"`
	Status  string `xml:"Status"`
}

type securityGroupXML struct {
	Name              string                `xml:"ClusterSecurityGroupName"`
	Description       string                `xml:"Description"`
	EC2SecurityGroups []ec2SecurityGroupXML `xml:"EC2SecurityGroups>EC2SecurityGroup"`
	IPRanges          []ipRangeXML          `xml:"IPRanges>IPRange"`
	Tags              *tagsXML              `xml:"Tags,omitempty"`
}

type createSecurityGroupResponse struct {
	XMLName  xml.Name         `xml:"CreateClusterSecurityGroupResponse"`
	Xmlns    string           `xml:"xmlns,attr"`
	Group    securityGroupXML `xml:"CreateClusterSecurityGroupResult>ClusterSecurityGroup"`
	Metadata responseMetadata `xml:"ResponseMetadata"`
}

type authorizeIngressResponse struct {
	XMLName  xml.Name         `xml:"AuthorizeClusterSecurityGroupIngressResponse"`
	Xmlns    string           `xml:"xmlns,attr"`
	Group    securityGroupXML `xml:"AuthorizeClusterSecurityGroupIngressResult>ClusterSecurityGroup"`
	Metadata responseMetadata `xml:"ResponseMetadata"`
}

type revokeIngressResponse struct {
	XMLName  xml.Name         `xml:"RevokeClusterSecurityGroupIngressResponse"`
	Xmlns    string           `xml:"xmlns,attr"`
	Group    securityGroupXML `xml:"RevokeClusterSecurityGroupIngressResult>ClusterSecurityGroup"`
	Metadata responseMetadata `xml:"ResponseMetadata"`
}

type describeSecurityGroupsResponse struct {
	XMLName  xml.Name           `xml:"DescribeClusterSecurityGroupsResponse"`
	Xmlns    string             `xml:"xmlns,attr"`
	Groups   []securityGroupXML `xml:"DescribeClusterSecurityGroupsResult>ClusterSecurityGroups>ClusterSecurityGroup"`
	Marker   string             `xml:"DescribeClusterSecurityGroupsResult>Marker,omitempty"`
	Metadata responseMetadata   `xml:"ResponseMetadata"`
}

type deleteSecurityGroupResponse struct {
	XMLName  xml.Name         `xml:"DeleteClusterSecurityGroupResponse"`
	Xmlns    string           `xml:"xmlns,attr"`
	Metadata responseMetadata `xml:"ResponseMetadata"`
}

func toSecurityGroupXML(sg *redshiftprovider.ClusterSecurityGroup) securityGroupXML {
	out := securityGroupXML{Name: sg.Name, Description: sg.Description, Tags: toTagsXML(sg.Tags)}

	for _, g := range sg.EC2SecurityGroups {
		out.EC2SecurityGroups = append(out.EC2SecurityGroups, ec2SecurityGroupXML(g))
	}

	for _, r := range sg.IPRanges {
		out.IPRanges = append(out.IPRanges, ipRangeXML(r))
	}

	return out
}

func ingressRule(form url.Values) redshiftprovider.IngressRule {
	return redshiftprovider.IngressRule{
		CIDRIP:                  form.Get("CIDRIP"),
		EC2SecurityGroupName:    form.Get("EC2SecurityGroupName"),
		EC2SecurityGroupOwnerID: form.Get("EC2SecurityGroupOwnerId"),
	}
}

func (h *Handler) createClusterSecurityGroup(w http.ResponseWriter, r *http.Request) {
	mgr, ok := h.db.(securityGroupManager)
	if !ok {
		writeUnsupported(w, r)
		return
	}

	sg, err := mgr.CreateClusterSecurityGroup(r.Context(),
		r.Form.Get("ClusterSecurityGroupName"), r.Form.Get("Description"), parseRedshiftTags(r.Form))
	if err != nil {
		writeErr(w, err)
		return
	}

	awsquery.WriteXMLResponse(w, createSecurityGroupResponse{
		Xmlns: Namespace, Group: toSecurityGroupXML(sg), Metadata: responseMetadata{RequestID: awsquery.RequestID},
	})
}

func (h *Handler) authorizeClusterSecurityGroupIngress(w http.ResponseWriter, r *http.Request) {
	mgr, ok := h.db.(securityGroupManager)
	if !ok {
		writeUnsupported(w, r)
		return
	}

	sg, err := mgr.AuthorizeClusterSecurityGroupIngress(r.Context(), r.Form.Get("ClusterSecurityGroupName"), ingressRule(r.Form))
	if err != nil {
		writeErr(w, err)
		return
	}

	awsquery.WriteXMLResponse(w, authorizeIngressResponse{
		Xmlns: Namespace, Group: toSecurityGroupXML(sg), Metadata: responseMetadata{RequestID: awsquery.RequestID},
	})
}

func (h *Handler) revokeClusterSecurityGroupIngress(w http.ResponseWriter, r *http.Request) {
	mgr, ok := h.db.(securityGroupManager)
	if !ok {
		writeUnsupported(w, r)
		return
	}

	sg, err := mgr.RevokeClusterSecurityGroupIngress(r.Context(), r.Form.Get("ClusterSecurityGroupName"), ingressRule(r.Form))
	if err != nil {
		writeErr(w, err)
		return
	}

	awsquery.WriteXMLResponse(w, revokeIngressResponse{
		Xmlns: Namespace, Group: toSecurityGroupXML(sg), Metadata: responseMetadata{RequestID: awsquery.RequestID},
	})
}

func (h *Handler) describeClusterSecurityGroups(w http.ResponseWriter, r *http.Request) {
	mgr, ok := h.db.(securityGroupManager)
	if !ok {
		writeUnsupported(w, r)
		return
	}

	groups, err := mgr.DescribeClusterSecurityGroups(r.Context(), r.Form.Get("ClusterSecurityGroupName"))
	if err != nil {
		writeErr(w, err)
		return
	}

	keys := awsquery.ListStrings(r.Form, "TagKeys.TagKey")
	values := awsquery.ListStrings(r.Form, "TagValues.TagValue")

	matched := make([]securityGroupXML, 0, len(groups))

	for i := range groups {
		x := toSecurityGroupXML(&groups[i])
		if x.Tags == nil {
			x.Tags = &tagsXML{}
		}

		if tagsMatch(x.Tags.Tag, keys, values) {
			matched = append(matched, x)
		}
	}

	page, err := paginateRedshift(matched, func(g securityGroupXML) string { return g.Name },
		r.Form.Get("Marker"), r.Form.Get("MaxRecords"))
	if err != nil {
		writeInvalidMarker(w)
		return
	}

	awsquery.WriteXMLResponse(w, describeSecurityGroupsResponse{
		Xmlns: Namespace, Groups: page.Items, Marker: page.NextPageToken, Metadata: responseMetadata{RequestID: awsquery.RequestID},
	})
}

func (h *Handler) deleteClusterSecurityGroup(w http.ResponseWriter, r *http.Request) {
	mgr, ok := h.db.(securityGroupManager)
	if !ok {
		writeUnsupported(w, r)
		return
	}

	if err := mgr.DeleteClusterSecurityGroup(r.Context(), r.Form.Get("ClusterSecurityGroupName")); err != nil {
		writeErr(w, err)
		return
	}

	awsquery.WriteXMLResponse(w, deleteSecurityGroupResponse{
		Xmlns: Namespace, Metadata: responseMetadata{RequestID: awsquery.RequestID},
	})
}
