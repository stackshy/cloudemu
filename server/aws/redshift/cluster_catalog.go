package redshift

import (
	"encoding/xml"
	"net/http"

	"github.com/stackshy/cloudemu/v2/server/wire/awsquery"
	rdbdriver "github.com/stackshy/cloudemu/v2/services/relationaldb/driver"
)

// platformVPC is the only platform clusters can be launched into.
const platformVPC = "VPC"

type clusterVersionXML struct {
	ClusterVersion              string `xml:"ClusterVersion"`
	ClusterParameterGroupFamily string `xml:"ClusterParameterGroupFamily"`
	Description                 string `xml:"Description"`
}

type describeClusterVersionsResponse struct {
	XMLName  xml.Name            `xml:"DescribeClusterVersionsResponse"`
	Xmlns    string              `xml:"xmlns,attr"`
	Versions []clusterVersionXML `xml:"DescribeClusterVersionsResult>ClusterVersions>ClusterVersion"`
	Marker   string              `xml:"DescribeClusterVersionsResult>Marker,omitempty"`
	Metadata responseMetadata    `xml:"ResponseMetadata"`
}

type orderableZoneXML struct {
	Name      string   `xml:"Name"`
	Platforms []string `xml:"SupportedPlatforms>SupportedPlatform>Name"`
}

type orderableOptionXML struct {
	ClusterVersion    string             `xml:"ClusterVersion"`
	ClusterType       string             `xml:"ClusterType"`
	NodeType          string             `xml:"NodeType"`
	AvailabilityZones []orderableZoneXML `xml:"AvailabilityZones>AvailabilityZone"`
}

type describeOrderableOptionsResponse struct {
	XMLName  xml.Name             `xml:"DescribeOrderableClusterOptionsResponse"`
	Xmlns    string               `xml:"xmlns,attr"`
	Options  []orderableOptionXML `xml:"DescribeOrderableClusterOptionsResult>OrderableClusterOptions>OrderableClusterOption"`
	Marker   string               `xml:"DescribeOrderableClusterOptionsResult>Marker,omitempty"`
	Metadata responseMetadata     `xml:"ResponseMetadata"`
}

func (h *Handler) describeClusterVersions(w http.ResponseWriter, r *http.Request) {
	catalog, ok := h.db.(rdbdriver.RedshiftCatalog)
	if !ok {
		writeUnsupported(w, r)
		return
	}

	versions, err := catalog.DescribeClusterVersions(r.Context(),
		r.Form.Get("ClusterVersion"), r.Form.Get("ClusterParameterGroupFamily"))
	if err != nil {
		writeErr(w, err)
		return
	}

	out, marker, ok := renderPage(w, r, versions,
		func(v rdbdriver.RedshiftClusterVersion) string { return v.Version },
		func(v *rdbdriver.RedshiftClusterVersion) clusterVersionXML {
			return clusterVersionXML{
				ClusterVersion: v.Version, ClusterParameterGroupFamily: v.ParameterGroupFamily, Description: v.Description,
			}
		})
	if !ok {
		return
	}

	awsquery.WriteXMLResponse(w, describeClusterVersionsResponse{
		Xmlns: Namespace, Versions: out, Marker: marker, Metadata: responseMetadata{RequestID: awsquery.RequestID},
	})
}

func (h *Handler) describeOrderableClusterOptions(w http.ResponseWriter, r *http.Request) {
	catalog, ok := h.db.(rdbdriver.RedshiftCatalog)
	if !ok {
		writeUnsupported(w, r)
		return
	}

	options, err := catalog.DescribeOrderableClusterOptions(r.Context(), r.Form.Get("ClusterVersion"), r.Form.Get("NodeType"))
	if err != nil {
		writeErr(w, err)
		return
	}

	out, marker, ok := renderPage(w, r, options,
		func(o rdbdriver.RedshiftOrderableOption) string { return o.NodeType + "/" + o.ClusterType }, toOrderableOptionXML)
	if !ok {
		return
	}

	awsquery.WriteXMLResponse(w, describeOrderableOptionsResponse{
		Xmlns: Namespace, Options: out, Marker: marker, Metadata: responseMetadata{RequestID: awsquery.RequestID},
	})
}

func toOrderableOptionXML(o *rdbdriver.RedshiftOrderableOption) orderableOptionXML {
	zones := make([]orderableZoneXML, 0, len(o.AvailabilityZones))
	for _, z := range o.AvailabilityZones {
		zones = append(zones, orderableZoneXML{Name: z, Platforms: []string{platformVPC}})
	}

	return orderableOptionXML{
		ClusterVersion: o.ClusterVersion, ClusterType: o.ClusterType, NodeType: o.NodeType, AvailabilityZones: zones,
	}
}
