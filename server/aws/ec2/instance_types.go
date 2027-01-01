package ec2

import (
	"encoding/xml"
	"net/http"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire/awsquery"
	computedriver "github.com/stackshy/cloudemu/v2/services/compute/driver"
)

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
