package ec2

import (
	"encoding/xml"
	"net/http"
	"strconv"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire/awsquery"
	computedriver "github.com/stackshy/cloudemu/v2/services/compute/driver"
)

// commonRegions is the representative region set DescribeRegions reports. Tools
// call DescribeRegions to validate a region exists before provisioning; a fixed
// common set satisfies that without pretending to enumerate every AWS region.
var commonRegions = []string{ //nolint:gochecknoglobals // static lookup table
	defaultRegion, "us-east-2", "us-west-1", "us-west-2",
	"eu-west-1", "eu-west-2", "eu-central-1",
	"ap-south-1", "ap-southeast-1", "ap-southeast-2", "ap-northeast-1",
}

type regionXML struct {
	RegionName  string `xml:"regionName"`
	Endpoint    string `xml:"regionEndpoint"`
	OptInStatus string `xml:"optInStatus"`
}

type describeRegionsResponseXML struct {
	XMLName   xml.Name    `xml:"DescribeRegionsResponse"`
	Xmlns     string      `xml:"xmlns,attr"`
	RequestID string      `xml:"requestId"`
	Regions   []regionXML `xml:"regionInfo>item"`
}

func (h *Handler) routeMetadata(w http.ResponseWriter, r *http.Request, action string) bool {
	switch action {
	case "DescribeRegions":
		h.describeRegions(w, r)
	case "DescribeInstanceTypes":
		h.describeInstanceTypes(w, r)
	case "ModifyInstanceMetadataOptions":
		h.modifyInstanceMetadataOptions(w, r)
	default:
		return false
	}

	return true
}

type modifyInstanceMetadataOptionsResponseXML struct {
	XMLName    xml.Name            `xml:"ModifyInstanceMetadataOptionsResponse"`
	Xmlns      string              `xml:"xmlns,attr"`
	RequestID  string              `xml:"requestId"`
	InstanceID string              `xml:"instanceId"`
	Options    *metadataOptionsXML `xml:"instanceMetadataOptions"`
}

// modifyInstanceMetadataOptions updates an instance's IMDS settings (e.g.
// HttpTokens=required to enforce IMDSv2). Served by the AWS-only
// InstanceMetadataModifier capability; a driver without it reports Unimplemented.
func (h *Handler) modifyInstanceMetadataOptions(w http.ResponseWriter, r *http.Request) {
	modifier, ok := h.compute.(computedriver.InstanceMetadataModifier)
	if !ok {
		writeErr(w, cerrors.New(cerrors.Unimplemented, "ModifyInstanceMetadataOptions is not supported"))
		return
	}

	instanceID := r.Form.Get("InstanceId")
	hopLimit, _ := strconv.Atoi(r.Form.Get("HttpPutResponseHopLimit"))

	opts, err := modifier.ModifyInstanceMetadataOptions(r.Context(), instanceID, computedriver.MetadataOptions{
		HTTPTokens:              r.Form.Get("HttpTokens"),
		HTTPPutResponseHopLimit: hopLimit,
		HTTPEndpoint:            r.Form.Get("HttpEndpoint"),
		HTTPProtocolIPv6:        r.Form.Get("HttpProtocolIpv6"),
		InstanceMetadataTags:    r.Form.Get("InstanceMetadataTags"),
	})
	if err != nil {
		writeErr(w, err)
		return
	}

	awsquery.WriteXMLResponse(w, modifyInstanceMetadataOptionsResponseXML{
		Xmlns:      awsquery.Namespace,
		RequestID:  awsquery.RequestID,
		InstanceID: instanceID,
		Options:    metadataOptionsXMLFor(opts),
	})
}

// describeRegions answers ec2:DescribeRegions. If explicit RegionName.N filters
// are supplied, only those are returned; otherwise the common set is reported.
func (*Handler) describeRegions(w http.ResponseWriter, r *http.Request) {
	requested := awsquery.ListStrings(r.Form, "RegionName")

	names := commonRegions
	if len(requested) > 0 {
		names = requested
	}

	out := make([]regionXML, 0, len(names))
	for _, name := range names {
		out = append(out, regionXML{
			RegionName:  name,
			Endpoint:    "ec2." + name + ".amazonaws.com",
			OptInStatus: "opt-in-not-required",
		})
	}

	awsquery.WriteXMLResponse(w, describeRegionsResponseXML{
		Xmlns: awsquery.Namespace, RequestID: awsquery.RequestID, Regions: out,
	})
}

type vCPUInfoXML struct {
	DefaultVCpus int `xml:"defaultVCpus"`
}

type memoryInfoXML struct {
	SizeInMiB int `xml:"sizeInMiB"`
}

type processorInfoXML struct {
	SupportedArchitectures   []string `xml:"supportedArchitectures>item"`
	SustainedClockSpeedInGhz float64  `xml:"sustainedClockSpeedInGhz"`
}

type networkInfoXML struct {
	NetworkPerformance        string `xml:"networkPerformance"`
	MaximumNetworkInterfaces  int    `xml:"maximumNetworkInterfaces"`
	Ipv4AddressesPerInterface int    `xml:"ipv4AddressesPerInterface"`
}

type instanceTypeInfoXML struct {
	InstanceType      string           `xml:"instanceType"`
	CurrentGeneration bool             `xml:"currentGeneration"`
	VCPUInfo          vCPUInfoXML      `xml:"vCpuInfo"`
	MemoryInfo        memoryInfoXML    `xml:"memoryInfo"`
	ProcessorInfo     processorInfoXML `xml:"processorInfo"`
	NetworkInfo       networkInfoXML   `xml:"networkInfo"`
}

type describeInstanceTypesResponseXML struct {
	XMLName       xml.Name              `xml:"DescribeInstanceTypesResponse"`
	Xmlns         string                `xml:"xmlns,attr"`
	RequestID     string                `xml:"requestId"`
	InstanceTypes []instanceTypeInfoXML `xml:"instanceTypeSet>item"`
}

// describeInstanceTypes answers ec2:DescribeInstanceTypes for the InstanceType.N
// values, or for every type the provider knows.
func (h *Handler) describeInstanceTypes(w http.ResponseWriter, r *http.Request) {
	d, ok := h.compute.(computedriver.InstanceTypeDescriber)
	if !ok {
		writeErr(w, cerrors.New(cerrors.Unimplemented, "this driver does not model instance types"))
		return
	}

	specs, err := d.DescribeInstanceTypes(r.Context(), awsquery.ListStrings(r.Form, "InstanceType"))
	if err != nil {
		writeErr(w, err)
		return
	}

	out := make([]instanceTypeInfoXML, 0, len(specs))

	for i := range specs {
		spec := &specs[i]
		out = append(out, instanceTypeInfoXML{
			InstanceType:      spec.Name,
			CurrentGeneration: true,
			VCPUInfo:          vCPUInfoXML{DefaultVCpus: spec.VCPUs},
			MemoryInfo:        memoryInfoXML{SizeInMiB: spec.MemoryMiB},
			ProcessorInfo: processorInfoXML{
				SupportedArchitectures:   []string{archX86},
				SustainedClockSpeedInGhz: spec.ClockGHz,
			},
			NetworkInfo: networkInfoXML{
				NetworkPerformance:        spec.NetworkPerf,
				MaximumNetworkInterfaces:  spec.MaxENIs,
				Ipv4AddressesPerInterface: spec.IPsPerENI,
			},
		})
	}

	awsquery.WriteXMLResponse(w, describeInstanceTypesResponseXML{
		Xmlns: awsquery.Namespace, RequestID: awsquery.RequestID, InstanceTypes: out,
	})
}
